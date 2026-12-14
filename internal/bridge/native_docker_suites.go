package bridge

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// dockerTest runs the test suites of the target, listed in TARGET/
// test-suites, with its test.sh or test executable on the host. Locally it
// runs them in the running container of the target. Against a remote
// environment it runs them in the tester image, through the Compose test
// file when that defines the test container. The arguments filter the
// suites and the tests.
func (step nativeStep) dockerTest() error {
	if err := step.require(
		"taito_project", "taito_env", "taito_target_env", "taito_vc_repository", "taito_target",
	); err != nil {
		return err
	}

	// TODO: should be in taito-cli core only?
	if step.ci() && step.getenv("ci_exec_test") != "true" {
		return nil
	}

	dir, env, project := step.getenv(
		"taito_target",
	), step.getenv(
		"taito_env",
	), step.getenv(
		"taito_project",
	)
	executable := ""

	switch {
	case isFile(dir + "/test.sh"):
		executable = "./test.sh"
	case isFile(dir + "/test"):
		executable = "./test"
	default:
		return nil
	}

	suiteFilter, testFilter := step.first(), []string{}

	if len(step.args) > 1 && step.args[1] != "" {
		testFilter = step.args[1:2]
	}

	step.println("Running tests for "+dir+" in "+env+" environment", "")

	initCommand := "echo 'Not running init (ci_exec_test_init=false)'"

	if step.getenv("ci_exec_test_init") == "true" {
		// taito_options are options, so their words stay separate.
		initCommand = strings.Join(
			slices.Concat(
				[]string{"taito_skip_override=false", process.Quote(commandName())},
				strings.Fields(step.getenv("taito_options")),
				[]string{process.Quote("init:" + env), "--clean"},
			),
			" ",
		)
	}

	variables := slices.Concat(step.testVariables("test_all_"), step.testVariables("test_"+dir+"_"))
	options := process.QuoteArgs([]string{
		"-e",
		"taito_running_tests=true",
		"-e",
		"taito_target_env=" + step.getenv("taito_target_env"),
		"-e",
		"taito_env=" + env,
		"-e",
		"taito_mode=" + step.getenv("taito_mode"),
	})
	secrets := maskedTestValues(variables)

	composeFile, suffix := "", ""

	if isFile("./docker-compose-test.yaml") {
		composeFile, suffix = "docker-compose-test.yaml", "-test"
	}

	if isFile("./docker-compose-cicd.yaml") {
		composeFile, suffix = "docker-compose-cicd.yaml", "-cicd"
	}

	if file := "docker-compose-cicd-" + step.getenv(
		"taito_ci_provider",
	) + ".yaml"; isFile(
		"./" + file,
	) {
		composeFile = file
	}

	hostPath, composing, before := process.Quote(
		cmp.Or(step.getenv("DOCKER_HOST_PATH"), "."),
	), false, ""
	// test runs the suite with the test filter, which is left out when empty.
	test := func(suite string) string {
		return process.QuoteArgs(slices.Concat([]string{executable, suite}, testFilter))
	}
	command := func(suite string) string {
		return "export " + podLine(
			step.service(),
			"",
		) + " && docker exec " + options + " -it " + podName + " " + test(
			suite,
		)
	}

	if env != "local" {
		// Running against a remote service
		container := project + "-" + dir + suffix
		tested := process.Quote(container + ":latest")
		// REFACTOR: rename -tester image to -cicd
		source := project + "-" + dir + "-tester:latest"

		if !step.ci() {
			// Use development image for testing
			// NOTE: does not exist if project dir is not named after taito_vc_repository
			source = step.getenv("taito_vc_repository") + "_" + project + "-" + dir
		}

		before = "(docker image tag " + process.Quote(source) + " " + tested + " || (echo " +
			process.Quote(
				"ERROR: Container "+source+" must be built before tests can be run. HINT: "+commandName()+" start",
			) + " >&2 && (exit 1))) && "
		definition, _ := os.ReadFile("./" + composeFile)

		if composeFile != "" && strings.Contains(string(definition), container) {
			composing = true
			// On CI mode we might use root user
			file, err := step.ciComposeFile(composeFile, string(definition))

			if err != nil {
				return err
			}

			if file != composeFile {
				composeFile = file

				defer func() { _ = os.Remove(file) }()
			}

			command = func(suite string) string {
				return "DOCKER_HOST_PATH=" + hostPath + " COMPOSE_PROJECT_NAME=" + process.Quote(
					step.getenv("COMPOSE_PROJECT_NAME"),
				) +
					" docker compose -f " + process.Quote(
					"./"+composeFile,
				) + " run --rm " + options + " " + process.Quote(
					container,
				) + " sh -c " +
					process.Quote(
						"sleep 5 && "+test(suite),
					)
			}
		} else {
			command = func(suite string) string {
				return "docker run " + options + " --network=host -v \"$(pwd)\"/" + process.Quote(
					dir+":/"+dir,
				) + " --entrypoint sh " + tested + " " + test(
					suite,
				)
			}
		}
	}

	// The test variables go to docker in a file that only the user can
	// read, not in the arguments, which the process list shows. The
	// commands may run later on the host, so the script removes the file.
	file, kept, err := writeTestVariables(variables, composing)

	if err != nil {
		return err
	}

	if file != "" {
		option := "--env-file"

		if composing {
			option = "--env-from-file"
		}

		options += " " + option + " " + process.Quote(file)
		before = "trap " + process.Quote("rm -f "+process.Quote(file)) + " EXIT && " + before
	}

	for _, variable := range kept {
		options += " " + process.QuoteArgs([]string{"-e", variable})
	}

	commands := ""

	for _, suite := range step.testSuites("./"+dir+"/test-suites", suiteFilter) {
		commands += " && (echo && echo " + process.Quote(
			"TEST "+dir+":"+env+" suite="+suite,
		) + " && " + initCommand + " && " + command(
			suite,
		) + ")"
	}

	if composing {
		// Stop all test containers started by docker-compose, also after
		// a failure or an interrupt.
		defer func() {
			_ = step.cleanup().
				onHost("DOCKER_HOST_PATH=" + hostPath + " docker compose -f " + process.Quote("./"+composeFile) + " down || echo OK")
		}()
	}

	if commands == "" {
		if file != "" {
			_ = os.Remove(file)
		}

		return nil
	}

	commands = ": " + commands + " && :"

	if step.verbose() {
		shown := process.Command{Arguments: []string{before + commands}, Redact: secrets}.String()
		step.println(
			"--- ENV ---",
			"COMPOSE_PROJECT_NAME "+step.getenv("COMPOSE_PROJECT_NAME"),
			"",
			"--- EXECUTING ---",
			shown,
			"-----------------",
		)
	}

	run := process.Bash(`taito::execute_on_host_fg "$1"`, before+commands)
	run.Redact = secrets
	// The helper echoes the script, test values included, to taito_vout.
	// The script was printed above with the secrets masked, so silence that
	// echo. A taito that the script runs sets its own taito_vout.
	run.Environment = []string{"taito_vout=/dev/null"}

	if err := step.run(run); err != nil {
		if process.IsInterrupted(step.ctx, err) {
			return err
		}

		if step.verbose() && composeFile != "" {
			_ = step.onHost(
				"echo --- ALL CONTAINER LOGS ---; docker compose -f " + process.Quote(
					"./"+composeFile,
				) + " logs",
			)
		}

		return ExitStatus(1)
	}

	return nil
}

// testVariablesFile is the pattern of the names of the files that hold the
// test variables, in the project directory.
const testVariablesFile = ".taito-test-*.env"

// writeTestVariables writes the NAME=VALUE entries of variables to a new
// file in the working directory, the project, that only the user can read:
// for docker --env-file, or for docker compose --env-from-file when compose
// is set. It returns the file as a ./ path, empty when no entry fits, and
// the entries that the format cannot hold: a value with a line break, or
// for Compose a single quote, and a name that is not a plain identifier.
func writeTestVariables(variables []string, compose bool) (string, []string, error) {
	var lines strings.Builder
	var kept []string

	for _, variable := range variables {
		name, value, _ := strings.Cut(variable, "=")

		switch {
		case !testVariableName.MatchString(name) || strings.ContainsAny(value, "\r\n\x00"):
			kept = append(kept, variable)
		case compose && strings.Contains(value, "'"):
			kept = append(kept, variable)
		case compose:
			// Compose expands variables in values that are not in single
			// quotes, and reads single-quoted ones as they are.
			lines.WriteString(name + "='" + value + "'\n")
		default:
			lines.WriteString(name + "=" + value + "\n")
		}
	}

	if lines.Len() == 0 {
		return "", kept, nil
	}

	file, err := os.CreateTemp(".", testVariablesFile)

	if err != nil {
		return "", nil, fmt.Errorf("write the test variables: %w", err)
	}

	_, err = file.WriteString(lines.String())

	if err = errors.Join(err, file.Close()); err != nil {
		_ = os.Remove(file.Name())
		return "", nil, fmt.Errorf("write the test variables: %w", err)
	}

	return "./" + filepath.Base(file.Name()), kept, nil
}

// testVariableName matches the names that both env file formats read.
var testVariableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// maskedTestValues are the values of the NAME=VALUE entries whose names look
// secret, which traces mask.
func maskedTestValues(options []string) []string {
	var values []string

	for _, option := range options {
		if name, value, ok := strings.Cut(
			option,
			"=",
		); ok && value != "" &&
			process.SecretName(name) {
			values = append(values, value)
		}
	}

	return values
}

// testVariables are the NAME=VALUE entries of the variables whose names
// start with prefix, without the prefix.
func (step nativeStep) testVariables(prefix string) []string {
	var variables []string

	entries := step.environ()
	slices.Sort(entries)

	for _, entry := range entries {
		if rest, ok := strings.CutPrefix(
			entry,
			prefix,
		); ok &&
			!strings.Contains(entry, "npm_package_scripts") {
			variables = append(variables, rest)
		}
	}

	return variables
}

// ciComposeFile is the Compose test file to run. In CI/CD, which might run
// as root, it is a copy next to file with the taito user replaced by the
// current user, which the caller removes. The project file stays intact.
func (step nativeStep) ciComposeFile(file, definition string) (string, error) {
	if !step.ci() {
		return file, nil
	}

	user, err := step.toolOutput("whoami")

	if err != nil {
		return "", err
	}

	if user = strings.TrimSpace(user); user == "taito" {
		return file, nil
	}

	// Compose resolves relative paths from the directory of the file.
	copied := ".taito-ci-" + file

	return copied, os.WriteFile(
		copied,
		[]byte(taitoUser.ReplaceAllLiteralString(definition, "    user: "+user)),
		0o644,
	)
}

// taitoUser matches the taito user of a Compose service.
var taitoUser = regexp.MustCompile(`(?m)^    user: taito`)

// testSuites are the suites of file that match filter, or the default
// suite of the first line with a warning. Every word of a matching line is
// a suite, and so is every word of the first line, like the Bash plugin,
// which word-split the lines that grep and head printed.
func (step nativeStep) testSuites(file, filter string) []string {
	data, _ := os.ReadFile(file)
	lines := strings.Split(string(data), "\n")
	pattern, err := regexp.Compile(filter)

	if err != nil {
		pattern = regexp.MustCompile(regexp.QuoteMeta(filter))
	}

	var suites []string

	for _, line := range lines {
		if pattern.MatchString(line) {
			suites = append(suites, strings.Fields(line)...)
		}
	}

	if len(suites) > 0 {
		return suites
	}

	suites = strings.Fields(lines[0])
	suite := ""

	if len(suites) > 0 {
		suite = suites[0]
	}

	step.println("")
	step.note(
		"WARNING: No suite found with filter: "+filter,
		"Running the default test suite: "+suite,
	)
	step.println("")

	return suites
}
