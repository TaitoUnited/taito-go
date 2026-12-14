package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/admin"
	"github.com/TaitoUnited/taito-go/internal/bridge/address"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// runtime runs one compatibility command in place of the former Bash
// dispatcher. It owns this process's environment: Bash plugin handlers
// inherit it unchanged, as they did when the dispatcher exported it.
type runtime struct {
	ctx     context.Context
	runner  process.Runner
	streams process.IO
	// executable is the taito-go binary that Bash handlers call back.
	executable string
	// defaultRunner tells that runner is process.Default, which -v turns
	// tracing on for.
	defaultRunner bool

	command, origCommand string
	env, destEnv, target string
	params               []string

	verbose, debug, quiet, continueFlag, skipOverride bool
	// plan lists the steps of the command instead of running them.
	plan bool
}

// RunRuntime implements RuntimeCommand. The caller has already resolved the
// Taito CLI paths and exported them, see legacy/src/taito.
func RunRuntime(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	args []string,
) error {
	executable, err := chainPlanner()

	if err != nil {
		return err
	}

	run := &runtime{
		ctx:           ctx,
		runner:        process.Use(runner),
		streams:       streams,
		executable:    executable,
		defaultRunner: runner == nil,
	}

	return run.main(args)
}

func (run *runtime) out(text string) {
	_, _ = io.WriteString(run.streams.Stdout, text)
}

func (run *runtime) lines(lines ...string) {
	for _, line := range lines {
		writeLine(run.streams.Stdout, line)
	}
}

// fail prints lines to standard output and returns status, like the Bash
// validations it replaces.
func (run *runtime) fail(status int, lines ...string) error {
	run.lines(lines...)
	return ExitStatus(status)
}

// step returns a Go step that runs outside a chain, for the shared prompts
// and notes.
func (run *runtime) step() nativeStep {
	return nativeStep{
		ctx:     run.ctx,
		runner:  run.runner,
		streams: run.streams,
		getenv:  os.Getenv,
		lookup:  os.LookupEnv,
	}
}

// main runs the command in phases: prepare the environment, resolve the
// invocation and export it, then load, validate, plan and execute.
func (run *runtime) main(args []string) error {
	mode, extensionSpecs, projectPath, err := run.prepareEnvironment()

	if err != nil {
		return err
	}

	words, err := run.parseOptions(args)

	if err != nil {
		writeLine(run.streams.Stderr, fmt.Sprintf("%s: %v", commandName(), err))
		return ExitStatus(2)
	}

	if mode == "ci" && !run.quiet {
		run.printCIHeader(strings.Join(args, " "), projectPath)
	}

	if err := run.resolveInvocation(words); err != nil {
		return err
	}

	run.exportInvocation(mode)

	if run.defaultRunner {
		// Trace with -v in this process too, as a chain that continues in
		// a child process does.
		run.runner = process.Default()
	}

	if run.debug {
		run.lines("taito_command: "+run.command, "taito_target: "+run.target, "taito_env: "+run.env)
	}

	// NOTE: ci-publish is deprecated
	if slices.Contains(
		[]string{"unit", "scan", "docs", "ci-publish", "artifact-publish"},
		run.command,
	) &&
		imagesExist() {
		run.lines("", "Skipping "+run.command+". Image already exists.", "")
		return nil
	}

	return run.loadAndExecute(mode, extensionSpecs, projectPath)
}

// prepareEnvironment exports the launcher settings and enters the
// project. It returns the mode, the extension specifications of the
// launcher and the project directory.
func (run *runtime) prepareEnvironment() (mode, extensionSpecs, projectPath string, err error) {
	setenv("taito_mode", launcherMode())

	mode = os.Getenv("taito_mode")

	// Keep the Docker launcher's extension list. Existing plugins still
	// receive the space-separated value.
	extensionSpecs = os.Getenv("taito_enabled_extensions")
	setenv("taito_enabled_extensions", strings.ReplaceAll(extensionSpecs, ";", " "))

	if os.Getenv("taito_host_os") == "windows" {
		for _, name := range []string{"taito_run", "taito_run_fg", "taito_enabled_extensions"} {
			setenv(name, strings.ReplaceAll(os.Getenv(name), "//", "/"))
		}

		extensionSpecs = strings.ReplaceAll(extensionSpecs, "//", "/")
	}

	setenv("taito_home_path", taitoHome())
	setenv("taito_go_runtime_path", run.executable)

	projectPath, err = enterProject()

	return mode, extensionSpecs, projectPath, err
}

// printCIHeader prints the command and the environment of a CI/CD run.
func (run *runtime) printCIHeader(command, projectPath string) {
	username := ""

	if current, err := user.Current(); err == nil {
		username = current.Username
	}

	run.lines("",
		"--------------------------------------------------------------",
		commandName()+" "+command,
		"--------------------------------------------------------------",
		"",
		"USER: "+username,
		"HOME: "+os.Getenv("HOME"),
		"PWD: "+projectPath,
		"taito_project_path: "+projectPath,
		"DOCKER_HOST_PATH "+os.Getenv("DOCKER_HOST_PATH"),
		"COMPOSE_PROJECT_NAME "+os.Getenv("COMPOSE_PROJECT_NAME"),
		"")
}

// resolveInvocation sets the command, environment, target and parameters
// of the command line words.
func (run *runtime) resolveInvocation(words []string) error {
	invocation := address.Resolve(words)
	run.command = invocation.Name
	run.env = invocation.Environment
	run.destEnv = invocation.Destination
	run.target = invocation.Target
	run.params = invocation.Words[1:]

	if message := retiredCommand(run.command); message != "" {
		_, _ = fmt.Fprintln(run.streams.Stderr, message)
		return ExitStatus(1)
	}

	run.origCommand = run.command

	if run.command == "-h" {
		run.command = "--help"
	}

	// Help is a command option, so later arguments such as
	// `exec:server curl --help` reach the executable.
	if invocation.Help {
		run.params = []string{run.origCommand}
		run.command = "--help"
	}

	if run.command == "" {
		run.command = " "
	}

	if rest, ok := strings.CutPrefix(run.command, "--"); ok {
		run.command = "__" + rest
	}

	return nil
}

// loadAndExecute loads and validates the configuration, plans the chain
// and runs it.
func (run *runtime) loadAndExecute(mode, extensionSpecs, projectPath string) error {
	if err := run.downloadConfigOverride(projectPath); err != nil {
		return err
	}

	setenv("taito_timestamp", time.Now().Format("2006-01-02T15:04:05-07:00"))

	if err := run.loadConfiguration("config"); err != nil {
		return err
	}

	switch run.command {
	case "autocomplete", "descriptions":
		script := filepath.Join(os.Getenv("taito_cli_path"), "plugins", run.command)

		return statusOf(
			run.runner.Run(
				run.ctx,
				process.New("", script, strings.Join(run.params, " ")),
				run.streams,
			),
		)
	}

	if err := run.checkCommand(mode); errors.Is(err, errSkipped) {
		return nil
	} else if err != nil {
		return err
	}

	if err := run.loadConfiguration("targets"); err != nil {
		return err
	}

	if err := run.validate(mode); err != nil {
		return err
	}

	if err := run.exportSecrets(); err != nil {
		return err
	}

	if err := run.planChain(extensionSpecs); err != nil {
		return err
	}

	run.exportRequirements(mode)

	if run.plan {
		return run.writePlan()
	}

	if err := run.prepareAdmin(); err != nil {
		return err
	}

	return run.execute()
}

// downloadConfigOverride downloads a TAITO_CONFIG_OVERRIDE URL to the tmp
// directory of the project and points the variable at the copy.
func (run *runtime) downloadConfigOverride(projectPath string) error {
	override := os.Getenv("TAITO_CONFIG_OVERRIDE")

	if !strings.Contains(override, "://") {
		return nil
	}

	directory := filepath.Join(projectPath, "tmp")

	if err := os.MkdirAll(directory, 0o755); err != nil {
		return err
	}

	destination := filepath.Join(directory, "taito-config-override")

	if err := download(run.ctx, override, destination); err != nil {
		return fmt.Errorf("download TAITO_CONFIG_OVERRIDE: %w", err)
	}

	setenv("TAITO_CONFIG_OVERRIDE", destination)

	return nil
}

// download saves the body of url to destination, which keeps its old
// content unless the download completes.
func download(ctx context.Context, url, destination string) error {
	//nolint:gosec // The user configures the URL.
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)

	if err != nil {
		return err
	}

	response, err := http.DefaultClient.Do(request) //nolint:gosec // The user configures the URL.

	if err != nil {
		return err
	}

	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", url, response.Status)
	}

	file, err := os.CreateTemp(filepath.Dir(destination), ".download-*")

	if err != nil {
		return err
	}

	defer os.Remove(file.Name())

	_, err = io.Copy(file, response.Body)

	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}

	return os.Rename(file.Name(), destination)
}

// loadConfiguration runs a stage of legacy/src/config.bash, which reads the
// Bash configuration files, and replaces this process's environment with the
// result.
func (run *runtime) loadConfiguration(stage string) error {
	loader := filepath.Join(os.Getenv("taito_src_path"), "config.bash")
	return loadEnvironment(run.ctx, run.runner, run.streams, loader, stage)
}

// exportSecrets exports the name, method and namespace of each configured
// secret as indexed variables.
func (run *runtime) exportSecrets() error {
	secrets, err := parseSecretSpecs(os.Getenv("taito_secrets"), os.Getenv("taito_namespace"))

	if err != nil {
		_, _ = fmt.Fprintln(run.streams.Stderr, err)
		return ExitStatus(1)
	}

	var names strings.Builder

	for _, s := range secrets {
		names.WriteString(" " + s.name)

		for _, field := range [][2]string{{"name", s.name}, {"method", s.method}, {"namespace", s.namespace}} {
			indexed, _ := s.variable(field[0])
			setenv(indexed, field[1])
		}
	}

	setenv("taito_secret_names", names.String())

	return nil
}

func (run *runtime) execute() error {
	env := os.Getenv("taito_env")

	switch {
	case run.command == "shell" && os.Getenv("taito_target") == "" && (env == "local" || env == "zone"):
		return run.step().bash(`
taito::export_terraform_env
/bin/bash`)
	case run.command == "__":
		return run.step().bash(`taito::export_terraform_env; eval "$@"`, run.params...)
	}

	if run.debug {
		run.lines("", "TAITO CLI: Executing on "+os.Getenv("taito_namespace")+" environment:",
			strings.ReplaceAll(os.Getenv("taito_command_chain"), " ", "\n"))
	}

	err := statusOf(run.runChain())

	var status ExitStatus

	switch {
	case errors.As(err, &status) && status == 130, errors.As(err, new(process.Interrupted)):
		run.out("Cancelled\n")
	case err != nil:
		run.out("ERROR! Command failed.\n")
	}

	return err
}

// runChain runs the chain, starting an SSH agent for it when none is
// running.
func (run *runtime) runChain() error {
	next := process.New("", run.executable, ChainNextCommand).With(run.params...)

	if command, ok := withSSHAgent(os.Getenv, next); ok {
		return run.runner.Run(run.ctx, command, run.streams)
	}

	return RunChain(run.ctx, run.runner, run.streams, os.LookupEnv, run.params)
}

// prepareAdmin restores the encrypted administrator credentials.
func (run *runtime) prepareAdmin() error {
	key := os.Getenv("taito_admin_key")

	if key == "" {
		return nil
	}

	if err := admin.ValidateKey(key); err != nil {
		return run.fail(1, "", "ERROR: "+err.Error())
	}

	if run.command != "auth" {
		home, err := os.UserHomeDir()

		if err != nil {
			return err
		}

		if !fileExists(filepath.Join(home, ".taito", "admin_creds.enc")) {
			return run.fail(
				1,
				"",
				"ERROR: Admin credentials file missing. Authenticate as admin first.",
			)
		}

		if err := runAdmin(run.ctx, "restore"); err != nil {
			return err
		}

		// Hide the admin key from plugins.
		setenv("taito_admin_key", "-")
		run.out("Decrypted admin credentials. Executing as admin.\n")
	}

	setenv("taito_is_admin", "true")

	return nil
}

// runAdmin saves or restores the encrypted administrator credentials.
func runAdmin(ctx context.Context, operation string) error {
	key := os.Getenv("taito_admin_key")

	if err := admin.ValidateKey(key); err != nil {
		return err
	}

	home, err := os.UserHomeDir()

	if err != nil {
		return err
	}

	archive := admin.Archive{Home: home, Key: key, Stderr: os.Stderr}

	switch operation {
	case "save":
		return archive.Save(ctx)
	case "restore":
		return archive.Restore(ctx)
	default:
		return errors.New("unknown administrator archive operation")
	}
}
