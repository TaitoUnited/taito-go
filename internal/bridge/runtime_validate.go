package bridge

import (
	"errors"
	"math/rand/v2"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// errSkipped tells that the runtime skipped the command successfully.
var errSkipped = errors.New("command skipped")

// checkCommand handles commands that the runtime itself answers and prints
// command-specific notices. It returns errSkipped for a command that it
// skips.
func (run *runtime) checkCommand(mode string) error {
	command := run.command

	if command == "check" {
		current, _ := user.Current()

		if current == nil || current.Username != "taito" && current.Username != "root" {
			return run.fail(
				1,
				"",
				"ERROR: 'taito' user has not been initialized properly.",
				"",
				"Run '"+commandName()+" upgrade'.",
			)
		}

		run.out("Checking Taito CLI\n")

		return run.step().bash(`
cat "$taito_run" > /dev/null || echo "ERROR: log file $taito_run does not exist"
cat "$taito_run_fg" > /dev/null || echo "ERROR: fg log file $taito_run_fg does not exist"
taito::execute_on_host "echo && echo Looks like..."
taito::execute_on_host_fg "echo && echo Taito CLI is OK!"`)
	}

	if mode == "ci" && command == "test" && os.Getenv("ci_exec_test") != "true" {
		run.lines("", "Skipping test in ci mode. ci_exec_test is false.", "")
		return errSkipped
	}

	if mode == "ci" && command == "release" && os.Getenv("ci_exec_release") != "true" {
		run.lines("", "Skipping release in ci mode. ci_exec_release is false.", "")
		return errSkipped
	}

	if command == "build-prepare" {
		tag := ""

		if len(run.params) > 0 {
			tag = run.params[0]
		}

		run.lines("",
			"-----------------------------------------------------------------",
			"ENVIRONMENT: "+os.Getenv("taito_target_env"),
			"IMAGE_TAG: "+tag,
			"-----------------------------------------------------------------",
			"")
	}

	if command == "db-recreate" && os.Getenv("taito_target_env") != "local" {
		run.step().note(
			"NOTE: You may need to stop the application first with '"+commandName()+" stop:"+os.Getenv("taito_target_env")+
				"'",
			"to end all database connections.")
	}

	prefix := ""

	if context := os.Getenv("taito_command_context"); context != "" {
		prefix = os.Getenv("H1Ps") + context + os.Getenv("H1Pe") + " "
	}

	setenv("taito_command_context_prefix", prefix)

	// Remind about unfinished configuration once in a while.
	//nolint:gosec // The reminder does not need a secure random source.
	if rand.IntN(4) == 0 && mode != "ci" && !run.quiet &&
		!slices.Contains([]string{"__help", "readme", "trouble", "env-apply"}, command) &&
		!strings.HasPrefix(
			command,
			"project-",
		) && !strings.HasSuffix(os.Getenv("taito_project"), "-template") {
		if data, err := os.ReadFile(
			"CONFIGURATION.md",
		); err == nil &&
			strings.Contains(string(data), "* [ ] All done") {
			run.step().note("NOTE: This project has not yet been fully configured.",
				"See the '[ ] All done' checkboxes in CONFIGURATION.md.")
		}
	}

	env := os.Getenv("taito_env")
	environments := os.Getenv("taito_environments")

	if !slices.Contains(append([]string{"zone", "local"}, strings.Fields(environments)...), env) {
		return run.fail(
			1,
			"",
			"ERROR: Unknown environment '"+env+"'",
			"Valid environments: local "+environments,
		)
	}

	if target := os.Getenv("taito_target"); target != "" && mode != "ci" && !knownTarget(target) {
		return run.fail(1, "",
			"ERROR: Unknown target '"+target+"'",
			"",
			"Environments: local "+environments,
			"Containers: "+os.Getenv("taito_containers"),
			"Functions: "+os.Getenv("taito_functions"),
			"Databases: "+os.Getenv("taito_databases"),
			"Buckets: "+os.Getenv("taito_buckets"))
	}

	return nil
}

// knownTarget reports whether target is root or one of the configured
// containers, functions, static contents, databases or buckets.
func knownTarget(target string) bool {
	if target == "root" {
		return true
	}

	for _, kind := range []string{"containers", "functions", "static_contents", "databases", "buckets"} {
		if listed(os.Getenv("taito_"+kind), target) {
			return true
		}
	}

	return false
}

// validate checks the selected environment and confirms risky operations.
// checkCommand has already checked that the environment exists.
func (run *runtime) validate(mode string) error {
	command := run.command
	env := os.Getenv("taito_env")
	targetEnv := os.Getenv("taito_target_env")

	if command == "auth" && env == "local" && os.Getenv("taito_type") != "zone" {
		return run.fail(
			130,
			"",
			"ERROR: You cannot authenticate to local environment.",
			"Specify environment: "+commandName()+" auth:ENV.",
		)
	}

	if command == "env-apply" && os.Getenv("taito_domain") == "" && mentionsDomain() {
		defaultDomain := os.Getenv("taito_default_domain")
		ip := strings.Join(run.hostAddresses(defaultDomain), "\n")
		parent := defaultDomain

		if _, after, found := strings.Cut(defaultDomain, "."); found {
			parent = after
		}

		return run.fail(130, "",
			"ERROR: taito_domain has not been set for "+targetEnv+" environment.",
			"Configure DNS and set taito_domain for "+targetEnv+" environment in",
			"scripts/taito/env-prod.sh. Some DNS entry examples are shown below:",
			"",
			"a) CNAME appdomain.com  -->  "+parent,
			"b) A     appdomain.com  -->  "+ip,
			"")
	}

	if command == "env" && env == "local" {
		return run.fail(1, "ERROR: You cannot use the 'local' env with the env command.")
	}

	if lines, ok := removedCommand(command); ok {
		return run.fail(130, lines...)
	}

	zoneCommand := strings.HasPrefix(command, "zone-") && command != "zone-create"

	if zoneCommand && os.Getenv("taito_type") != "zone" {
		return run.fail(130, "", "ERROR: You can run zone commands only inside a zone directory.")
	}

	if zoneCommand && command != "zone-status" && !run.quiet {
		run.lines("", "The operation is targeting zone "+os.Getenv("taito_zone")+".")

		if err := run.step().confirm("Do you want to continue?", defaultYes); err != nil {
			return err
		}
	}

	if (environmentBase(env) == "prod" || environmentBase(os.Getenv("taito_dest_env")) == "prod") &&
		!slices.Contains(
			[]string{"info", "status", "logs"},
			command,
		) && !strings.HasPrefix(command, "open-") &&
		mode != "ci" && !run.continueFlag && !run.quiet {
		run.lines(
			"",
			"The operation is targeting prod environment of "+os.Getenv("taito_project")+".",
		)

		if err := run.step().confirm("Do you want to continue anyway?", defaultNo); err != nil {
			return err
		}

		if command == "init" {
			run.lines(
				"",
				"Command 'taito "+run.origCommand+"' is not meant to be run on production environment.",
			)

			if err := run.step().confirm("Do you want to continue anyway?", defaultNo); err != nil {
				return err
			}
		}
	}

	if (command == "env-apply" || command == "env-destroy") && productionLike(targetEnv) {
		run.lines(
			"",
			"Running 'taito "+strings.ReplaceAll(
				command,
				"-",
				" ",
			)+"' on "+targetEnv+" environment most likely requires",
			"admin privileges. You may not be allowed to execute all operations.",
		)

		if err := run.step().confirm("Do you want to continue anyway?", defaultNo); err != nil {
			return err
		}
	}

	if command == "env-merge" {
		return run.exportMerge()
	}

	return nil
}

func mentionsDomain() bool {
	files, _ := filepath.Glob(filepath.Join("scripts", "taito", "*.sh"))

	for _, file := range append([]string{"taito-config.sh"}, files...) {
		if data, err := os.ReadFile(
			file,
		); err == nil &&
			strings.Contains(string(data), "taito_domain") {
			return true
		}
	}

	return false
}

// hostAddresses returns the addresses of a host name, or none when it does
// not resolve.
func (run *runtime) hostAddresses(name string) []string {
	if name == "" {
		return nil
	}

	addresses, _ := net.DefaultResolver.LookupHost(run.ctx, name)

	return addresses
}

// exportMerge validates an env merge and exports its source and destination.
// Changes are merged from an environment to the later ones in the order of
// taito_environments, leaving out feature environments.
func (run *runtime) exportMerge() error {
	destination := ""

	for _, param := range run.params {
		if strings.HasPrefix(param, "-") || destination != "" {
			return run.fail(1, "ERROR: Invalid parameter "+param)
		}

		destination = branchOf(param)
	}

	var branches []string

	for _, env := range strings.Fields(os.Getenv("taito_environments")) {
		if !strings.HasPrefix(env, "feat") {
			branches = append(branches, branchOf(env))
		}
	}

	var merges strings.Builder

	for index := 1; index < len(branches); index++ {
		merges.WriteString(" " + branches[index-1] + "->" + branches[index] + " ")
	}

	source := os.Getenv("taito_branch")

	if source == "" {
		output, err := run.runner.Output(
			run.ctx,
			process.New("", "git", "symbolic-ref", "--short", "HEAD"),
			run.streams.Stderr,
		)

		if err != nil {
			return statusOf(err)
		}

		source = strings.TrimSpace(string(output))
	}

	// The merge goes through every environment between the two.
	from := slices.Index(branches, source)

	if destination == "" && from >= 0 && from+1 < len(branches) {
		destination = branches[from+1]
	}

	if from < 0 || slices.Index(branches, destination) <= from {
		return run.fail(1,
			"Merging from "+source+" to "+destination+" is not allowed.",
			"Changes must be merged from one environment to another in this order:",
			os.Getenv("taito_environments"))
	}

	setenv("taito_env_merge_source", source)
	setenv("taito_env_merge_dest", destination)
	setenv("taito_env_merges", merges.String())

	return nil
}

// branchOf returns the Git branch of an environment: master for prod.
func branchOf(env string) string {
	if env == "prod" {
		return "master"
	}

	return env
}
