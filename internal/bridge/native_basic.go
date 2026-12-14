package bridge

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/secret/generate"
	"github.com/TaitoUnited/taito-go/internal/style"
)

// The steps of the basic plugin, which every project has: printing the
// configuration, help files and environment details, waiting for and
// verifying deployments, and running CI/CD locally.

var versionHeading = regexp.MustCompile(`## [0-9]\.`)

func randomValue(kind string) nativeHandler {
	return func(step nativeStep) error {
		var args []string

		if kind != "uuid" && step.first() != "" {
			args = step.args[:1]
		}

		value, err := generate.Random(kind, args)

		if err != nil {
			return err
		}

		step.println(value)

		return nil
	}
}

func (step nativeStep) saveAdminCredentials() error {
	if step.getenv("taito_admin_key") != "" {
		step.println("Encrypting admin credentials and saving them to local disk")

		if err := runAdmin(step.ctx, "save"); err != nil {
			return err
		}
	}

	return nil
}

// printConfiguration prints the exported configuration, with the values of
// names that look secret, such as secret_value_1, masked as ***.
func (step nativeStep) printConfiguration() error {
	entries := step.environ()
	slices.Sort(entries)

	for _, entry := range entries {
		name, value, _ := strings.Cut(entry, "=")

		if strings.HasPrefix(name, "BASH_FUNC_") {
			continue
		}

		if process.SecretName(name) && value != "" {
			value = "***"
		}

		step.println(name + "=" + process.Quote(value))
	}

	return nil
}

// showFile returns a file of Taito CLI, the project, and the enabled
// plugins, joined for printing.
func (step nativeStep) showFile(name string, cliFirst bool) string {
	var content strings.Builder

	add := func(path string) {
		data, err := os.ReadFile(path)

		if err != nil {
			return
		}

		content.WriteString(strings.TrimRight(string(data), "\n") + "\n\n")
	}
	cli := step.getenv("taito_cli_path")

	if cliFirst {
		add(filepath.Join(cli, name))
	}

	add(filepath.Join(step.getenv("taito_project_path"), name))

	if !cliFirst {
		add(filepath.Join(cli, name))
	}

	roots := append(
		[]string{filepath.Join(cli, "plugins")},
		strings.Fields(step.getenv("taito_enabled_extensions"))...)

	for _, root := range roots {
		for _, plugin := range strings.Fields(step.getenv("taito_enabled_plugins")) {
			plugin, _, _ = strings.Cut(plugin, ":")
			add(filepath.Join(root, plugin, name))
		}
	}

	// The Bash helper printed the files with echo -e.
	return style.EchoEscapes(content.String()) + "\n"
}

func (step nativeStep) printTroubleshooting() error {
	step.printf("%s", step.showFile("trouble.txt", true))
	return nil
}

func (step nativeStep) printReadme() error {
	data, err := os.ReadFile(filepath.Join(step.getenv("taito_project_path"), "README.md"))

	if err != nil {
		return err
	}

	step.println(strings.TrimRight(string(data), "\n"))

	return nil
}

// printVersion prints the version or the release notes of the
// compatibility runtime and ends the chain. They are the release notes of
// Taito CLI 1.x: CHANGELOG.md of the runtime (legacy/ of this repository,
// the root of a taito-cli checkout), or of the checkout.
func (step nativeStep) printVersion() error {
	data, err := os.ReadFile(filepath.Join(step.getenv("taito_cli_path"), "CHANGELOG.md"))

	if errors.Is(err, fs.ErrNotExist) {
		data, err = os.ReadFile(filepath.Join(step.getenv("taito_checkout_path"), "CHANGELOG.md"))
	}

	if err != nil {
		return err
	}

	if slices.Contains(step.args, "--notes") {
		step.printf("%s\n", data)
		return errStopChain
	}

	for line := range strings.Lines(string(data)) {
		if versionHeading.MatchString(line) {
			step.println(strings.TrimRight(line[min(3, len(line)):], "\n"))
			break
		}
	}

	return errStopChain
}

func (step nativeStep) printDatabaseDetails() error {
	host, port := step.getenv("database_host"), step.getenv("database_port")

	if step.getenv("taito_env") != "local" {
		if value := step.getenv("database_real_host"); value != "" {
			host = value
		}

		if value := step.getenv("database_real_port"); value != "" {
			port = value
		}
	}

	step.println(
		"Database details:",
		"- host: "+host,
		"- port: "+port,
		"- name: "+step.getenv("database_name"),
	)
	// Credentials come from the secret plugins.
	return step.bash(`taito::show_db_credentials "$@"`, step.args...)
}

func (step nativeStep) printEnvironmentInfo() error {
	if err := step.require("taito_env"); err != nil {
		return err
	}

	domain := cmp.Or(step.getenv("taito_domain"), step.getenv("taito_default_domain"))
	step.println("Domain: "+domain, "IP addresses:")

	if domain != "" {
		// A name that does not resolve has no addresses to list.
		addresses, _ := net.DefaultResolver.LookupHost(step.ctx, domain)
		step.println(addresses...)
	}

	return nil
}

func (step nativeStep) waitForDeployment() error {
	if err := step.require("taito_app_url", "taito_target_env"); err != nil {
		return err
	}

	seconds := step.getenv("ci_test_wait")

	if seconds == "" {
		seconds = "15"
	}

	delay, err := strconv.ParseFloat(seconds, 64)

	if err != nil || delay < 0 {
		return fmt.Errorf("ci_test_wait must be a number of seconds, got %q", seconds)
	}

	step.println("", "")
	step.note("NOTE: Your application is now starting up at "+step.getenv("taito_target_env")+"!",
		"Waiting extra "+seconds+"s to make sure container rotate.",
		"You can configure sleep seconds with the ci_test_wait environment variable.")
	step.println("", "")

	return step.sleep(time.Duration(delay * float64(time.Second)))
}

// verifyDeployment fails when tests failed and reverts the deployment when
// configured.
func (step nativeStep) verifyDeployment() error {
	if err := step.require("taito_env"); err != nil {
		return err
	}

	if step.getenv("taito_mode") == "ci" && step.getenv("ci_exec_test") != "true" ||
		!fileExists("taitoflag_test_failed") {
		return nil
	}

	step.println("Tests failed")

	if step.getenv("ci_exec_revert") == "true" {
		step.println("Reverting deployment")
		env := step.getenv("taito_env")

		if err := step.taito(nil, "db", "revert:"+env); err != nil {
			return err
		}

		if err := step.taito(nil, "deployment", "revert:"+env); err != nil {
			return err
		}
	}

	return ExitStatus(1)
}

func (step nativeStep) cleanEnvironment() error {
	if !slices.Contains(step.args, "--clean") {
		step.println("Not cleaning any files")
		return nil
	}

	if err := step.require("taito_project_path"); err != nil {
		return err
	}

	step.println("Deleting old temporary files")
	project := step.getenv("taito_project_path")

	return errors.Join(
		os.RemoveAll(filepath.Join(project, "tmp")),
		os.RemoveAll(filepath.Join(project, "secrets")),
	)
}

func (step nativeStep) confirmEnvironmentDestroy() error {
	if err := step.require("taito_target_env", "taito_project"); err != nil {
		return err
	}

	step.println(
		"Deleting " + step.getenv(
			"taito_target_env",
		) + " environment of " + step.getenv(
			"taito_project",
		),
	)

	return step.confirm("Do you really want to continue?", defaultNo)
}

func (step nativeStep) runCI() error {
	if err := step.require(
		"taito_branch",
		"taito_vc_repository_url",
		"taito_target_env",
	); err != nil {
		return err
	}

	env := step.getenv("taito_target_env")

	if !step.confirmed("Do you want to execute CI/CD for "+env, defaultYes) {
		return nil
	}

	tag := step.first()

	if tag == "" {
		output, err := step.output(
			process.New("", "git", "rev-parse", step.getenv("taito_branch")),
			step.stderr(),
		)

		if err != nil {
			return err
		}

		tag = strings.TrimSpace(output)
	}

	repository := strings.Replace(step.getenv("taito_vc_repository_url"), "/", ":", 1)
	// taito_options is split into words on purpose.
	script := fmt.Sprintf(`
  function cleanup {
    rm -rf %[1]s &> /dev/null || :
  }
  cleanup
  trap cleanup EXIT
  mkdir -p tmp/ci
  git clone --single-branch --branch %[2]s %[3]s %[1]s
  `+commandName()+` -r %[4]s ci run %[5]s %[6]s
`, process.Quote("tmp/ci/"+env), process.Quote(step.getenv("taito_branch")), process.Quote("git@"+repository),
		step.getenv("taito_options"), process.Quote("continue:"+env), process.Quote(tag))

	return step.onHost(script)
}

// continueCI runs local-ci.sh in the clone prepared by runCI.
func (step nativeStep) continueCI() error {
	if err := step.require("taito_target_env"); err != nil {
		return err
	}

	env := step.getenv("taito_target_env")
	directory := filepath.Join("tmp", "ci", env)

	defer os.RemoveAll(directory)

	// TODO: fetch secrets from the host instead.
	copied := step.runner.Run(
		step.ctx,
		process.New("", "cp", "-r", "secrets", directory),
		process.IO{Stdout: io.Discard, Stderr: io.Discard},
	)

	if err := step.tolerated(copied); err != nil {
		return err
	}

	step.println("Image tag: " + step.first())
	command, _ := withSSHAgent(
		step.getenv,
		process.New(directory, "./local-ci.sh", env, step.first()),
	)

	return step.run(command)
}

func (step nativeStep) initializeCIUser() error {
	if err := step.require("taito_mode", "taito_command", "HOME"); err != nil {
		return err
	}

	home := step.getenv("HOME")
	username := ""

	if current, err := user.Current(); err == nil {
		username = current.Username
	}

	if home == "/root" || home == "/home/"+username {
		return nil
	}

	step.title()

	return step.run(process.New("", "/taito-cli-deps/tools/user-init.sh"))
}

// exportCISecrets exports the CI/CD secrets for database deployments and
// tests once per command.
func (step nativeStep) exportCISecrets() error {
	command := step.getenv("taito_command")
	// taito_testing_secrets is kept for backwards compatibility.
	secrets := step.getenv("taito_cicd_secrets") + " " + step.getenv("taito_testing_secrets")
	log, done := step.verboseOutput()
	_, _ = fmt.Fprintln(log, "Exporting ci/cd secrets: "+secrets)

	done()

	for _, secret := range strings.Fields(secrets) {
		name, _ := beforeLast(secret, ":")
		step.println("Exporting secret " + name)
		environment := []string{
			"taito_command_root_context=" + step.getenv("taito_command_root_context"),
			"taito_command_context=" + command,
		}
		nested := step.taitoCommand(
			[]string{"-q", "-c"},
			"secret-export:"+step.getenv("taito_env"),
			name,
		)
		nested.Environment = environment

		if err := step.run(nested); err != nil {
			return err
		}
	}

	step.set("basic_cicd_secrets_already_fetched", "true")

	return nil
}
