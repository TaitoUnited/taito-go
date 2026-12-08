package bridge

import (
	"fmt"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/process"
)

// parseOptions removes the runtime options and returns the command words.
// Options after the first non-option argument belong to the command, and
// unknown options before it are passed on to the command. A --plan after
// the command address is refused; see misplacedPlan.
func (run *runtime) parseOptions(args []string) ([]string, error) {
	options, command := splitLauncherArgs(args, nil)
	shell := false

	var words []string

	for _, option := range options {
		switch option.name {
		case "-m", "--mount", "-o", "--organization", "-p", "--project",
			"-d", "--dev", "-a", "--admin", "-r", "--root":
			// The host launcher has handled these.
		case "-c", "--continue":
			run.continueFlag = true
		case "-v", "--verbose":
			run.verbose = true
		case "-q", "--quiet":
			run.quiet = true
		case "--debug":
			run.verbose = true
			run.debug = true
		case "-z":
			run.skipOverride = true
		case "--plan":
			run.plan = true
		default:
			shell = shell || option.name == "--"
			words = append(words, option.name)
		}
	}

	if !shell {
		if err := misplacedPlan(command); err != nil {
			return nil, err
		}
	}

	return append(words, command...), nil
}

// exportInvocation exports the command, its address and the runtime
// options for the plugins.
func (run *runtime) exportInvocation(mode string) {
	// Define the variable, empty when unset, for handlers that use set -u.
	setenv("taito_default_password", os.Getenv("taito_default_password"))
	setenv("taito_continue", "true")
	setenv("taito_skip_override", fmt.Sprint(run.skipOverride))
	setenv("taito_command", run.command)
	setenv("taito_orig_command", run.origCommand)

	if os.Getenv("taito_command_root_context") == "" {
		setenv("taito_command_root_context", run.command)
	}

	setenv("taito_env", run.env)
	setenv("taito_dest_env", run.destEnv)
	setenv("taito_target_env", run.env)
	setenv("taito_target", run.target)
	setenv("taito_verbose", "false")
	setenv("taito_debug", fmt.Sprint(run.debug))
	setenv("taito_quiet", fmt.Sprint(run.quiet))
	setenv("taito_vout", "/dev/null")
	setenv("taito_dout", "/dev/null")

	// Nested commands split taito_options into words.
	options := []string{"-c"}

	if mode == "dev" {
		options = append(options, "-d")
	}

	if organization := os.Getenv("taito_organization_param"); organization != "" {
		options = append(options, "-o", organization)
	}

	if run.quiet {
		options = append(options, "-q")
	}

	if run.verbose {
		setenv("taito_verbose", "true")

		options = append(options, "-v")

		if process.IsTerminal(os.Stdin) {
			setenv("taito_vout", "/dev/tty")
		} else {
			setenv("taito_vout", "/dev/stdout")
		}
	}

	setenv("taito_options", strings.Join(options, " "))
	setenv("taito_db_proxy_bind_address", portForwardBindAddress(os.Getenv))
}
