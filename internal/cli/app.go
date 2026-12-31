package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/docgen"
	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/extension/remote"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// App holds the streams, runner and global options of one invocation.
type App struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Runner starts external tools. Nil selects process.Default.
	Runner process.Runner
	// Dir is where the project search starts. Empty selects the working
	// directory.
	Dir string

	// settings are the user settings.
	settings userSettings

	env    string
	output string
	plan   bool
	// worktree is the --worktree option: the git worktree whose project
	// the command runs in.
	worktree string
	// worktreeNote prints the worktree of the command once.
	worktreeNote sync.Once
	verbose      bool

	// shortFor is the short form that the command line was, and longForm
	// the command that it stands for and that runs.
	shortFor string
	longForm []string
	// taskHelp tells that a short form asks for the help of a task.
	taskHelp bool

	// targets lists completion candidates for each command that takes a
	// configured target.
	targets map[*cobra.Command]func(project.Effective) []string
	// loadFile reads taito.yaml once per invocation.
	loadFile func() (project.File, error)
	// cachedPlugins leaves out the remote plugins that are not fetched,
	// instead of fetching them, for completion and checks.
	cachedPlugins bool
	// args is the command line, without the name of the program.
	args []string
	// checkOnly ends every command before it runs, with what the policy
	// for AI agents says of it: see agentChecked.
	// records tells that the command may create what the cleanup of git
	// worktrees removes: it neither plans nor only reads.
	records bool
	// loadedWorktree is the worktree that the configuration was read for.
	loadedWorktree string
	checkOnly      bool
	// anyStack is that of the command that runs: see spec.
	anyStack bool
	// timed is --timings, and timings what it collects: see writeTimings.
	timed   bool
	timings *process.Timings
	// unmoved marks the stack of a git worktree whose ports could not be
	// moved, in a command with anyStack.
	unmoved bool
	// digest keeps the output of the tools of the command that runs, for
	// an AI agent: see startDigest.
	digest *digest
	// rawRunner is the Runner as the App got it, for the commands that the
	// App runs within itself, and nested marks an App that one runs.
	rawRunner process.Runner
	nested    bool
	// unanswered marks the plan of a command whose stdin is not a
	// terminal, so that nothing answers a question of its tools.
	unanswered bool
	// hooks are the plugin hooks of the command that runs.
	hooks *commandPlugins
	// zone is the configuration of the zone that a zone command resolved,
	// which resolve returns.
	zone *project.Effective
	// secretFiles holds the secrets that the command gives its tools as
	// files, such as the TLS certificates of a database; run removes them
	// when the command ends.
	secretFiles *ops.SecretFiles
}

func (app *App) streams() process.IO {
	// The output of the tools of an AI agent's command goes to a file.
	if app.digest != nil {
		return process.IO{Stdin: app.Stdin, Stdout: app.digest.file, Stderr: app.digest.file}
	}

	return process.IO{Stdin: app.Stdin, Stdout: app.Stdout, Stderr: app.Stderr}
}

// terminalStreams connects a tool that may ask its user, such as psql, to
// the terminal of the process.
func (app *App) terminalStreams() process.IO {
	if app.digest != nil {
		return process.IO{Stdin: os.Stdin, Stdout: app.digest.file, Stderr: app.digest.file}
	}

	return process.Terminal(app.Stdout)
}

func (app *App) jsonOutput() bool { return app.output == "json" }

// write prints value as JSON with --output json, and with text otherwise.
// A plan of a command with plugin hooks lists them too.
func (app *App) write(value any, text func(io.Writer) error) error {
	if app.plan && app.hooks.any() {
		return app.writeHookedPlan(value, text)
	}

	return app.writeValue(value, text)
}

// writeValue is write without the hooks.
func (app *App) writeValue(value any, text func(io.Writer) error) error {
	if app.jsonOutput() {
		return json.NewEncoder(app.Stdout).Encode(value)
	}

	return text(app.Stdout)
}

// providers builds provider clients that use the app's runner and output.
func (app *App) providers() ops.Providers {
	providers := ops.Providers{Runner: app.Runner, Output: app.Stdout}

	if app.verbose {
		providers.Trace = app.Stderr
	}

	// A plan reads no secret and writes no file.
	if !app.plan {
		if app.secretFiles == nil {
			app.secretFiles = &ops.SecretFiles{}
		}

		providers.SecretFiles = app.secretFiles
	}

	return providers
}

// checkingProviders are the providers of a check that runs nothing, such
// as of the settings of a database before the commands that use it: like
// a plan, it reads no secret and writes no file.
func (app *App) checkingProviders() ops.Providers {
	providers := app.providers()
	providers.SecretFiles = nil

	return providers
}

// removeSecretFiles removes the secret files that the command wrote for
// its tools, once it has ended.
func (app *App) removeSecretFiles() {
	if err := app.secretFiles.Remove(); err != nil {
		writeNote(app.Stderr, ui.Warn, "%v; remove the directory", err)
	}
}

// workDir returns where the project search starts: Dir, or the working
// directory.
func (app *App) workDir() (string, error) {
	directory := app.Dir

	if directory == "" {
		var err error

		if directory, err = os.Getwd(); err != nil {
			return "", fmt.Errorf("get working directory: %w", err)
		}
	}

	if name := cmp.Or(app.worktree, os.Getenv(worktreeVariable)); name != "" {
		return worktreeDirectory(directory, name)
	}

	return directory, nil
}

// checkWorktree refuses a command whose configuration was read for
// another checkout than the one that --worktree names: an option after
// the command words that routing did not see.
func (app *App) checkWorktree() error {
	selected := cmp.Or(app.worktree, os.Getenv(worktreeVariable))

	if app.loadFile == nil || selected == app.loadedWorktree {
		return nil
	}

	return fmt.Errorf(
		"put --worktree %s before the command: the configuration was read for %s",
		selected, cmp.Or(app.loadedWorktree, "the checkout of the working directory"),
	)
}

// load reads the nearest taito.yaml. The file is read once and shared by
// routing, completion and the command itself.
func (app *App) load() (project.File, error) {
	if app.loadFile == nil {
		app.loadFile = sync.OnceValues(func() (project.File, error) {
			app.loadedWorktree = cmp.Or(app.worktree, os.Getenv(worktreeVariable))
			directory, err := app.workDir()

			if err != nil {
				return project.File{}, err
			}

			cache := remote.NewCache(app.Stderr)

			// Organization defaults are fetched even when plugins are not:
			// without them the configuration would be different.
			return project.LoadFromWith(directory, developerFiles(project.LoadOptions{
				Plugins:  cache.Locator(context.Background(), !app.cachedPlugins),
				Defaults: cache.Locator(context.Background(), true),
			}))
		})
	}

	return app.loadFile()
}

// resolve loads taito.yaml for the selected environment.
func (app *App) resolve() (project.Effective, error) {
	if app.zone != nil {
		return *app.zone, nil
	}

	file, err := app.load()

	if err != nil {
		return project.Effective{}, configuration(err)
	}

	// A zone directory has no environments: a command without --env, such
	// as config explain, sees the settings of the zone commands, and still
	// counts as one that names no environment.
	if app.env == "" && file.IsZone() {
		config, err := file.ResolveBase(project.ZoneEnvironment)
		config.Environment, config.Implicit = project.ZoneEnvironment, true

		return config, err
	}

	config, err := file.Resolve(app.env)

	if err == nil {
		file.MarkShared(&config)

		config, err = app.inWorktree(config)
	}

	return config, configuration(err)
}

// execute runs commands in order, or prints them in plan mode.
func (app *App) execute(
	ctx context.Context,
	config project.Effective,
	commands []process.Command,
) error {
	if app.plan {
		return app.writePlan(newProcessPlan(config, app.planToolsImage(commands), commands))
	}

	streams, hint := app.hintedStreams(commands)

	return hint(
		process.RunEach(
			ctx,
			app.Runner,
			commands,
			streams,
			func(_ int, command *process.Command) error {
				return app.resolveSecretRefs(ctx, config, command)
			},
		),
	)
}

// resolveSecretRefs reads the secrets that the SecretRefs of command name,
// such as the secretVariables of a Terraform module, just before the
// command runs, and adds them to its Secrets.
func (app *App) resolveSecretRefs(
	ctx context.Context,
	config project.Effective,
	command *process.Command,
) error {
	if len(command.SecretRefs) == 0 {
		return nil
	}

	secrets := command.Secrets[:len(command.Secrets):len(command.Secrets)]

	for _, entry := range command.SecretRefs {
		variable, name, _ := strings.Cut(entry, "=")
		value, err := app.providers().SecretVariable(ctx, config, name)

		if err != nil {
			return fmt.Errorf("read secret %q for %s: %w", name, variable, err)
		}

		secrets = append(secrets, variable+"="+value)
	}

	command.Secrets = secrets

	return nil
}

// writePlan prints plan, as text or JSON, with the plugin hooks of the
// command among its steps.
func (app *App) writePlan(plan processPlan) error {
	plan, err := app.withHookSteps(context.Background(), plan)

	if err != nil {
		return err
	}

	if app.hooks != nil {
		plan.Command = app.hooks.session.Command

		if len(plan.Plugins) > 0 {
			plan.PluginsFrom = pluginsFrom(app.hooks.session.Config)
		}
	}

	return app.writeValue(plan, func(out io.Writer) error {
		return writeProcessPlan(out, plan)
	})
}

// spec declares one command. It is the single source of the command's
// syntax, help, argument rules, plan support and completion candidates.
type spec struct {
	// use is the command name followed by its argument synopsis.
	use   string
	short string
	long  string
	// example lists example command lines, built with examples.
	example string
	// args validates the positional arguments. Its errors are usage errors;
	// errors that are not UsageErrors already report the synopsis.
	args cobra.PositionalArgs
	// passthrough stops option parsing at the first positional argument, so
	// that everything after the target reaches the underlying tool as is.
	// Taito options among those arguments get a warning.
	passthrough bool
	// raw disables option parsing entirely, for commands whose arguments
	// all belong to the underlying tool.
	raw bool
	// plan marks commands that support --plan; with --plan they also
	// support --output json.
	plan bool
	// json marks commands whose output has a JSON form.
	json bool
	// remote marks commands that always reach a remote environment, and
	// fail without --env.
	remote bool
	// ownHooks marks a command that runs the plugin hooks itself, after
	// its confirmation: see App.hooks. A run command with ownHooks sets
	// App.hooks itself, as the zone commands do.
	ownHooks bool
	flags    func(*pflag.FlagSet)
	targets  func(project.Effective) []string

	// anyStack marks a command that runs no stack, and so works in a git
	// worktree whose Compose files cannot run next to another stack: it
	// lists the stacks or removes one.
	anyStack bool

	// Exactly one of run, runConfig and steps runs the command.
	run func(cmd *cobra.Command, args []string) error
	// runConfig runs the command with the configuration of the selected
	// environment.
	runConfig func(cmd *cobra.Command, args []string, config project.Effective) error
	// steps lists the external commands to run for the configuration of the
	// selected environment. It implies plan support: --plan prints them.
	steps func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error)
}

// The reference generator reads the annotations of the commands.
const (
	annotationNative = docgen.AnnotationNative
	annotationPlan   = docgen.AnnotationPlan
	annotationJSON   = docgen.AnnotationJSON
	// annotationForwards tells the reference which commands pass their
	// arguments on.
	annotationForwards = docgen.AnnotationForwards
	// annotationRemote marks the commands that always reach a remote
	// environment: without --env they fail before they do anything.
	annotationRemote = docgen.AnnotationRemote
)

// remoteHelp ends the help of the commands that always need --env.
const remoteHelp = "It needs --env, also with --plan, as it always acts on a remote environment: without --env it\n" +
	"fails. --env local selects a local one, such as a local cluster."

// command builds a native command from s.
func (app *App) command(s spec) *cobra.Command {
	cmd := &cobra.Command{
		Use:                   s.use,
		Short:                 s.short,
		Long:                  s.long,
		Example:               s.example,
		Args:                  usageArgs(s.args),
		DisableFlagParsing:    s.raw,
		DisableFlagsInUseLine: true,
		Annotations:           map[string]string{annotationNative: "true"},
		RunE:                  app.runner(s),
	}

	if s.plan || s.steps != nil {
		cmd.Annotations[annotationPlan] = "true"
	}

	if s.steps != nil || s.runConfig != nil || s.ownHooks {
		cmd.Annotations[annotationHooks] = "true"
	}

	if s.json {
		cmd.Annotations[annotationJSON] = "true"
	}

	if s.remote {
		cmd.Annotations[annotationRemote] = "true"
		cmd.Long = strings.TrimPrefix(cmd.Long+"\n\n"+remoteHelp, "\n\n")
	}

	if s.flags != nil {
		s.flags(cmd.Flags())
	}

	if s.passthrough {
		cmd.Flags().SetInterspersed(false)
		cmd.Annotations[annotationForwards] = "true"
	}

	if s.targets != nil {
		app.targets[cmd] = s.targets
	}

	return cmd
}

// runner returns the function that runs the command s declares.
func (app *App) runner(s spec) func(*cobra.Command, []string) error {
	run := s.run

	switch {
	case s.steps != nil:
		run = func(cmd *cobra.Command, args []string) error {
			config, err := app.resolve()

			if err != nil {
				return err
			}

			if app.hooks, err = app.commandPlugins(cmd, args, config); err != nil {
				return err
			}

			commands, err := s.steps(cmd, args, config)

			if err != nil {
				return err
			}

			return app.withPlugins(
				cmd,
				func() error { return app.execute(cmd.Context(), config, commands) },
			)
		}
	case s.runConfig != nil:
		run = func(cmd *cobra.Command, args []string) error {
			app.anyStack = s.anyStack
			config, err := app.resolve()

			if err != nil {
				return err
			}

			// A stack that could not be moved has values of the main checkout
			// among its own: no plugin gets them.
			if app.unmoved {
				return s.runConfig(cmd, args, config)
			}

			if app.hooks, err = app.commandPlugins(cmd, args, config); err != nil {
				return err
			}

			if s.ownHooks {
				defer app.hooks.close()

				return s.runConfig(cmd, args, config)
			}

			return app.withPlugins(cmd, func() error { return s.runConfig(cmd, args, config) })
		}
	}

	checked := func(cmd *cobra.Command, args []string) error {
		report := app.startDigest(cmd)

		return app.environmentRequired(cmd, args, report(run(cmd, args)))
	}

	if !s.passthrough {
		return checked
	}

	return func(cmd *cobra.Command, args []string) error {
		if err := app.checkPassedOptions(cmd, args); err != nil {
			return err
		}

		return checked(cmd, args)
	}
}

// environmentRequired turns err, when a provider refused to act without
// --env, into a usage error with an example of the command with --env.
func (app *App) environmentRequired(cmd *cobra.Command, args []string, err error) error {
	var required ops.EnvironmentRequired

	if !errors.As(err, &required) {
		return err
	}

	return usageErrorf(cmd, "%v, as in %s", err, app.envExample(cmd, args))
}

// needsEnvironment is the error of a command that always reaches a remote
// environment, run without --env.
func (app *App) needsEnvironment(cmd *cobra.Command, args []string) error {
	return usageErrorf(cmd, "%s needs an environment; pass --env, as in %s",
		strings.TrimPrefix(cmd.CommandPath(), rootName+" "), app.envExample(cmd, args))
}

// envExample is cmd with args and --env of an environment of the project:
// dev when it has one, or else the first one other than local.
func (app *App) envExample(cmd *cobra.Command, args []string) string {
	example := "dev"

	if file, err := app.load(); err == nil {
		names := slices.DeleteFunc(
			file.Environments(),
			func(name string) bool { return name == project.LocalEnvironment },
		)

		if len(names) > 0 && !slices.Contains(names, example) {
			example = names[0]
		}
	}

	words := slices.Concat([]string{cmd.CommandPath(), "--env", example}, quotedWords(args))

	return strings.Join(words, " ")
}

// quotedWords quotes args for a command line in a message.
func quotedWords(args []string) []string {
	quoted := make([]string, len(args))

	for index, arg := range args {
		quoted[index] = process.Quote(arg)
	}

	return quoted
}

// usageArgs makes the errors of check usage errors. Errors from Cobra's
// validators, such as "accepts 1 arg(s), received 2", become the synopsis.
func usageArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	if check == nil {
		return nil
	}

	return func(cmd *cobra.Command, args []string) error {
		err := check(cmd, args)

		if err == nil {
			return nil
		}

		var usage UsageError

		if errors.As(err, &usage) {
			return err
		}

		return usageErrorf(cmd, "expected %s", synopsis(cmd))
	}
}

// examples formats example command lines for the help, indented like the
// options. Lines that start with # are comments.
func examples(lines ...string) string { return "  " + strings.Join(lines, "\n  ") }

// described sets the long help of cmd, for commands that helpers build.
func described(long string, cmd *cobra.Command) *cobra.Command {
	cmd.Long = long

	if cmd.Annotations[annotationRemote] != "" {
		cmd.Long += "\n\n" + remoteHelp
	}

	return cmd
}

// group builds a native command whose actions are subcommands.
func (app *App) group(use, short string, actions ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:                   use + " ACTION",
		Short:                 short,
		Args:                  cobra.ArbitraryArgs,
		DisableFlagsInUseLine: true,
		Annotations:           map[string]string{annotationNative: "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return unknownAction(cmd, args[0])
			}

			return cmd.Help()
		},
	}
	cmd.AddCommand(actions...)

	return cmd
}

// unknownAction reports action, which the group cmd does not have, with
// its actions and the closest one.
func unknownAction(cmd *cobra.Command, action string) error {
	var names []string

	for _, child := range cmd.Commands() {
		if child.IsAvailableCommand() {
			names = append(names, child.Name())
		}
	}

	hint := ""

	if best := extension.Suggest(action, names); best != "" {
		hint = fmt.Sprintf("; did you mean %q?", best)
	}

	return usageErrorf(
		cmd,
		"unknown %s action %q%s\nActions: %s",
		strings.TrimPrefix(
			cmd.CommandPath(),
			rootName+" ",
		),
		action,
		hint,
		strings.Join(names, ", "),
	)
}

// isGroup reports whether cmd is a native command whose actions are
// subcommands.
func isGroup(cmd *cobra.Command) bool {
	return cmd.Annotations[annotationNative] != "" && cmd.HasSubCommands()
}

// annotationContainerHelp marks a container whose bare name shows its help,
// as it has no command of its own.
const annotationContainerHelp = "taito/container-help"

// container groups commands under a name without a command of its own:
// the bare name and NAME --help show the actions.
func container(use, short string, children ...*cobra.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:                   use + " ACTION",
		Short:                 short,
		Hidden:                true,
		DisableFlagsInUseLine: true,
		Annotations:           map[string]string{annotationContainerHelp: "true"},
	}

	cmd.AddCommand(children...)

	return cmd
}

// showsContainerHelp reports whether rest, the words after the name of the
// container cmd, ask for its help.
func showsContainerHelp(cmd *cobra.Command, rest []string) bool {
	if cmd.Annotations[annotationNative] != "" || !cmd.HasSubCommands() {
		return false
	}

	switch len(rest) {
	case 0:
		return cmd.Annotations[annotationContainerHelp] != ""
	case 1:
		return rest[0] == "-h" || rest[0] == "--help"
	}

	return false
}

// UsageError reports invalid arguments. It exits with status 2.
type UsageError struct {
	Command string
	Err     error
}

func (err UsageError) Error() string { return err.Err.Error() }
func (err UsageError) Unwrap() error { return err.Err }
func (UsageError) ExitCode() int     { return 2 }

func usageErrorf(cmd *cobra.Command, format string, args ...any) error {
	return UsageError{Command: cmd.CommandPath(), Err: fmt.Errorf(format, args...)}
}

// asUsageError reports err, an invalid option or argument value, as a
// usage error of cmd.
func asUsageError(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}

	var usage UsageError

	if errors.As(err, &usage) {
		return err
	}

	return UsageError{Command: cmd.CommandPath(), Err: err}
}

// synopsis renders the command path and argument synopsis without the
// program name.
func synopsis(cmd *cobra.Command) string {
	path := strings.TrimPrefix(cmd.CommandPath(), rootName+" ")

	if _, arguments, ok := strings.Cut(cmd.Use, " "); ok {
		return path + " " + arguments
	}

	return path
}

// checkPassedOptions refuses taito options that ended up among the
// arguments passed to a tool, such as "task run build --plan", where the
// user surely meant the taito option: --plan, and --env with an environment
// of taito.yaml, would otherwise run the command for real or in the wrong
// environment. Other taito options there get a warning, as tools often have
// one of the same name, such as docker run --env NAME=VALUE. Of the
// shorthands only -e with an environment is refused: the others, such as
// head -n 5 and kubectl get -o yaml, are too common in tools to warn about.
// A "--" ends the check; it and the arguments after it reach the tool
// unchanged.
func (app *App) checkPassedOptions(cmd *cobra.Command, args []string) error {
	if len(args) == 0 || cmd.ArgsLenAtDash() == 0 {
		return nil
	}

	for i, arg := range args[1:] {
		if arg == "--" {
			return nil
		}

		name, value, hasValue := strings.Cut(arg, "=")
		size := 1

		if (name == "--env" || name == "-e") && !hasValue && i+2 < len(args) {
			value, size = args[i+2], 2
		}

		switch {
		case name == "--plan" || (name == "--env" || name == "-e") && app.isEnvironment(value):
			at := i + 1
			path := strings.Fields(strings.TrimPrefix(cmd.CommandPath(), rootName+" "))
			corrected := slices.Concat(
				[]string{rootName},
				path,
				givenOptions(cmd),
				args[at:at+size],
				args[:at],
				args[at+size:],
			)

			return usageErrorf(
				cmd,
				"%s is passed on to the command, not used by "+rootName+"; put it before %s:\n  %s\n"+
					"To pass it on to the command, put -- before %s.",
				name,
				args[0],
				process.QuoteArgs(corrected),
				args[0],
			)
		case name == "--env" || name == "--output":
			writeNote(
				app.Stderr,
				ui.Warn,
				"%s is passed on to the command; put it before %s to use it as a %s option",
				name,
				args[0],
				rootName,
			)
		}
	}

	return nil
}

// isEnvironment reports whether name is local, an environment of
// taito.yaml or a name that one of its patterns matches.
func (app *App) isEnvironment(name string) bool {
	if name == "local" {
		return true
	}

	file, err := app.load()

	return err == nil && file.Defines(name)
}

// givenOptions renders the options given to cmd, for a corrected command
// line.
func givenOptions(cmd *cobra.Command) []string {
	var options []string

	cmd.Flags().Visit(func(flag *pflag.Flag) {
		if flag.Value.Type() == "bool" {
			options = append(options, "--"+flag.Name)
		} else {
			options = append(options, "--"+flag.Name+"="+flag.Value.String())
		}
	})

	return options
}
