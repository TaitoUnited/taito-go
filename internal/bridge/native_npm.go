package bridge

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// npmScripts returns the scripts of ./package.json, or nil without one.
func npmScripts() (map[string]string, error) {
	data, err := os.ReadFile("package.json")

	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}

	if err := json.Unmarshal(data, &manifest); err != nil {
		return nil, err
	}

	return manifest.Scripts, nil
}

func (step nativeStep) npmBinary() string {
	if step.getenv("taito_npm_use_yarn") == "true" {
		return "yarn"
	}

	return "npm"
}

// npmScript is the package.json script that implements a command.
type npmScript struct {
	name string
	// override replaces the rest of the command chain.
	override bool
	// host runs the script on the host.
	host bool
}

// findNPMScript looks for the script of a command, most specific first:
// taito-COMMAND and taito-host-COMMAND override the command unless
// overrides are skipped; COMMAND runs before the rest of the chain. Each
// is tried with the environment and without.
func findNPMScript(
	scripts map[string]string,
	command, target, env, options string,
	skipOverride bool,
) (npmScript, bool) {
	var candidates []npmScript

	if !skipOverride {
		candidates = append(candidates,
			npmScript{"taito-" + command + target + ":" + env + options, true, false},
			npmScript{"taito-" + command + target + options, true, false},
			npmScript{"taito-host-" + command + target + ":" + env + options, true, true},
			npmScript{"taito-host-" + command + target + options, true, true})
	}

	candidates = append(candidates,
		npmScript{command + target + ":" + env + options, false, false},
		npmScript{command + target + options, false, false})

	for _, candidate := range candidates {
		if _, ok := scripts[candidate.name]; ok {
			return candidate, true
		}
	}

	return npmScript{}, false
}

// npmCommand is the package.json script for the current command.
type npmCommand struct {
	script npmScript
	params []string
	found  bool
	// skipTest skips tests in CI/CD unless ci_exec_test is set.
	skipTest bool
	ciTest   bool
}

// npmCommandScript finds the package.json script that implements the
// command. Leading --options become part of the script name, so
// 'taito test:server:dev --watch suite' runs 'test:server:dev:watch -- suite'.
func (step nativeStep) npmCommandScript() (npmCommand, error) {
	scripts, err := npmScripts()

	if err != nil || scripts == nil {
		return npmCommand{}, err
	}

	command, env := step.getenv("taito_command"), step.getenv("taito_env")
	target := ""

	if step.getenv("taito_target") != "" {
		target = ":" + step.getenv("taito_target")
	}

	options := ""

	var params []string

	for _, arg := range step.args {
		if option, ok := strings.CutPrefix(arg, "--"); ok && len(params) == 0 {
			options += ":" + option
		} else {
			params = append(params, arg)
		}
	}

	script, found := findNPMScript(
		scripts,
		command,
		target,
		env,
		options,
		step.getenv("taito_skip_override") == "true",
	)
	base, _, _ := strings.Cut(script.name, ":")
	ciTest := step.ci() && (command == "test" || base == "test" || base == "taito-test")
	// Releases are not npm scripts.
	if strings.HasPrefix(command, "build-release") ||
		strings.HasPrefix(command, "artifact-release") {
		found = false
	}

	return npmCommand{
		script: script, params: params, found: found,
		skipTest: ciTest && step.getenv("ci_exec_test") != "true", ciTest: ciTest,
	}, nil
}

// npmScriptApplies tells whether the command has a package.json script, or
// is a CI/CD test to skip.
func npmScriptApplies(step nativeStep) bool {
	found, err := step.npmCommandScript()
	return err != nil || found.found || found.skipTest
}

// npmScriptPlan describes the script that the command would run.
func npmScriptPlan(step nativeStep) string {
	found, err := step.npmCommandScript()

	switch {
	case err != nil:
		return "Read package.json: " + err.Error()
	case found.skipTest:
		return "Skip the test because ci_exec_test is not true"
	case found.script.override:
		return "Run package.json script '" + found.script.name + "' instead of the remaining steps"
	default:
		return "Run package.json script '" + found.script.name + "'"
	}
}

// npmCommandScripts runs the package.json script that implements the
// command. A taito-COMMAND script overrides the command: the workflow ends
// after it.
func (step nativeStep) npmCommandScripts() error {
	found, err := step.npmCommandScript()

	if err != nil {
		return err
	}

	script, params, ciTest := found.script, found.params, found.ciTest

	if found.skipTest {
		step.println("Skipping test because ci_exec_test != true")
		step.set("taito_hook_command_executed", "true")

		return nil
	}

	if !found.found {
		return nil
	}

	step.title()

	line := script.name

	if len(params) > 0 {
		line += " -- " + strings.Join(params, " ")
	}

	step.println("Running script '" + line + "'")
	step.set("taito_hook_command_executed", "true")
	run := []string{step.npmBinary(), "run", "-s", script.name}

	if len(params) > 0 {
		run = append(append(run, "--"), params...)
	}

	context := "npm " + script.name

	if script.host {
		// Bash ignored the exit status of host scripts.
		script := "\n  export taito_command_root_context=" + process.Quote(
			step.getenv("taito_command_root_context"),
		) +
			"\n  export taito_command_context=" + process.Quote(
			context,
		) + "\n  " + process.QuoteArgs(
			run,
		) + "\n"

		if err := step.tolerated(step.onHost(script)); err != nil {
			return err
		}
	} else {
		npm := process.New("", run...)
		npm.Environment = append(npm.Environment, "taito_command_context="+context)

		if err := step.run(npm); err != nil {
			if ciTest {
				// The verify step reverts the deployment.
				_ = os.WriteFile("taitoflag_test_failed", []byte("failed\n"), 0o600)
			}

			return err
		}
	}

	if script.override {
		return errStopChain
	}

	return nil
}

// npmClean runs the install-clean script and deletes every node_modules
// directory on the host.
func (step nativeStep) npmClean() error {
	if target := step.getenv("taito_target"); target != "" && target != "npm" {
		return nil
	}

	return step.cleanNodeModules()
}

func (step nativeStep) cleanNodeModules() error {
	scripts, err := npmScripts()

	if err != nil {
		return err
	}

	if _, ok := scripts["install-clean"]; ok {
		npm := step.npmBinary()

		if err := step.onHostRun(npm, "run", "install-clean"); err != nil {
			return err
		}
	}

	return step.onHost("\n  echo \"Deleting all node_modules directories\"\n" +
		"  find . -name \"node_modules\" -type d -prune -exec rm -rf '{}' + || :\n")
}

// npmInstall installs the libraries on the host, then runs the
// install-all, install-ci or install-dev script. Libraries are installed
// on the host for editors and to avoid Linux file permission problems.
func (step nativeStep) npmInstall() error {
	scripts, err := npmScripts()

	if err != nil {
		return err
	}

	ci := step.ci()
	_, hasCI := scripts["install-ci"]
	_, hasDev := scripts["install-dev"]
	postinstall, ask := "", false

	switch {
	case step.hasArg("--all"):
		postinstall, ask = "install-all", true
	case ci && hasCI:
		postinstall = "install-ci"
	case !ci && hasDev:
		postinstall, ask = "install-dev", true
	}

	runPostinstall := postinstall != ""

	if runPostinstall && ask && !ci {
		runPostinstall = step.confirmed(
			"Install all libraries on host for autocompletion purposes?",
			defaultYes,
		)
	}

	if step.hasArg("--clean") {
		if err := step.cleanNodeModules(); err != nil {
			return err
		}
	}

	npm, install := step.npmBinary(), "install"

	if step.hasArg("--lock") {
		install = "ci"
	}

	if err := step.onHostRun(npm, install); err != nil {
		return err
	}

	if !runPostinstall {
		return nil
	}

	run := []string{npm, "run", postinstall}

	if ci && os.Geteuid() == 0 && npm == "npm" {
		run = []string{npm, "run", "--unsafe-perm", postinstall}
	}

	return step.onHostRun(run...)
}

func (step nativeStep) npmInstallLocally() error {
	if env := step.getenv("taito_env"); env != "local" {
		step.println("Not installing npm libraries for " + env + " environment")
		return nil
	}

	return step.npmInstall()
}
