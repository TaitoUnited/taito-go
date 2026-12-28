package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/docgen"
	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/shortform"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// The short forms of the commands. A short form has the target and the
// environment in the command, as in restart:server:dev, and is shorthand
// for one command of the long form, kubernetes restart --env dev server.
// shortCommand rewrites the arguments and the long form runs: there is one
// implementation of each command. The table of the forms is in
// internal/shortform; the help, the reference page and the completion
// come from it.
//
// The grammar is WORDS[:TARGET][:ENV] [ARG ...]:
//
//   - WORDS are the words of a form of the table (db connect, also written
//     db-connect), of a command of the long form (database connect) or the
//     name of a task of the project.
//   - The address follows the last word. A part of it that names an
//     environment of taito.yaml, local, or a name that an environment
//     pattern matches is the environment; another part is the target. A
//     part that is both is refused, with both readings.
//   - Only the words are read. The arguments after them are passed on as
//     they are, whatever colons they hold.

// shortTasks are the names that ran the scripts of a project in Taito CLI
// (Bash). As short forms they run the project task of the same name, and
// say so when the project has none.
var shortTasks = []string{"init", "install", "lint", "unit", "test"}

// annotationShort holds the short forms of a command, one per line, for
// its help and its reference.
const annotationShort = docgen.AnnotationShort

// shortRequest is a command line that is being read as a short form.
type shortRequest struct {
	app  *App
	root *cobra.Command
	file project.File
	// typed is the command words as typed, for messages.
	typed string
	// selected is the environment of --env among the global options, and
	// global whether the option is there.
	selected string
	global   bool
	// args are the arguments after the command words.
	args []string
}

// reading is what an address means: a target, an environment, or both.
type reading struct{ target, env string }

// shortCommand translates a short form to the arguments of the command
// that it stands for: restart:server:dev becomes kubernetes restart --env
// dev server, db recreate becomes database recreate with the only
// database, and test becomes task run test in a project with that task.
//
// translated is false for arguments that are no short form, which the
// caller reports as an unknown command. An error with translated set is
// that of a short form that cannot be expanded.
func (app *App) shortCommand(
	root *cobra.Command,
	args []string,
) (rewritten []string, translated bool, err error) {
	rest := withoutGlobals(root, args)
	globals := args[:len(args)-len(rest)]

	if len(rest) == 0 {
		return nil, false, nil
	}

	file, err := app.load()

	// Without a configuration nothing tells a target from an environment.
	if err != nil {
		return nil, false, nil //nolint:nilerr // the caller reports the configuration
	}

	request := shortRequest{app: app, root: root, file: file}
	request.selected, request.global = globalEnvironment(root, globals)

	words, err := request.expand(rest)

	if words == nil && err == nil {
		return nil, false, nil
	}

	if err != nil {
		var usage UsageError

		if !errors.As(err, &usage) {
			err = UsageError{Command: rootName, Err: err}
		}

		return nil, true, err
	}

	app.shortFor = strings.Join(rest[:len(rest)-len(request.args)], " ")
	app.longForm = slices.Concat([]string{rootName}, words)

	return slices.Concat(globals, words), true, nil
}

// addressedCommand translates a command of the long form whose last word
// has an address, such as database connect:main:dev, which its group would
// refuse as an unknown action. Other arguments are returned as they are.
func (app *App) addressedCommand(root *cobra.Command, args []string) ([]string, error) {
	rest := withoutGlobals(root, args)
	globals := args[:len(args)-len(rest)]

	// Other commands run without the configuration being read here.
	if _, _, found := addressed(root, rest); !found {
		return args, nil
	}

	file, err := app.load()

	if err != nil {
		return args, nil //nolint:nilerr // the command that runs reports the configuration
	}

	request := shortRequest{app: app, root: root, file: file}
	request.selected, request.global = globalEnvironment(root, globals)

	words, err := request.command(rest)

	if err != nil || words == nil {
		return args, err
	}

	app.shortFor = strings.Join(rest[:len(rest)-len(request.args)], " ")
	app.longForm = slices.Concat([]string{rootName}, words)

	return slices.Concat(globals, words), nil
}

// expand returns the words of the command that rest stands for, or nil
// when rest is no short form.
func (request *shortRequest) expand(rest []string) ([]string, error) {
	base, err := request.file.Resolve("")

	if err != nil {
		return nil, nil //nolint:nilerr // the command that runs reports the configuration
	}

	// The longest name wins: db connect before a task named db.
	for count := min(shortform.MaxWords, len(rest)); count >= 1; count-- {
		parsed, err := shortform.Parse(rest, count)

		if err != nil {
			continue
		}

		request.typed, request.args = strings.Join(rest[:count], " "), rest[count:]
		name := strings.Join(parsed.Words, " ")
		_, task := base.Tasks[name]

		// The name of a group of commands, such as config, is a form only
		// with an address: without one its actions follow. The words of
		// secret show name no command: show is no action of secret.
		form, found := shortform.Find(parsed.Key())
		group, unknown, _ := request.root.Find(parsed.Words)
		command := group != request.root && len(unknown) == 0

		// A form that needs a target is no form without an address.
		if found && (len(parsed.Address) > 0 || !command && !form.NeedsTarget) {
			words, err := request.resolve(
				parsed.Address,
				kindLabel(form.Target),
				func(config project.Effective) []string { return shortTargets(form.Target, config) },
				func(read reading) ([]string, error) { return request.form(form, read) },
			)

			var pending pendingError

			// A form whose command is not built yet is the retired
			// command, or the task of that name, until it is.
			if !errors.As(err, &pending) {
				return words, err
			}
		}

		if retired, found := shortform.FindRetired(parsed.Key()); found && !task {
			return nil, UsageError{Command: rootName, Err: fmt.Errorf(
				"there is no %s in Taito Go: %s",
				retired.Name,
				retired.Instead,
			)}
		}
	}

	if words, err := request.command(rest); words != nil || err != nil {
		return words, err
	}

	return request.task(rest, base)
}

// pendingError reports a form whose command does not exist yet.
type pendingError struct{ form shortform.Form }

func (err pendingError) Error() string {
	return fmt.Sprintf("there is no command for %s yet", err.form.Name)
}

// usage reports a problem of the short form that was typed.
func (request *shortRequest) usage(format string, values ...any) error {
	return UsageError{Command: rootName, Err: fmt.Errorf(format, values...)}
}

// environment returns the environment that a reading runs in, which is
// empty for local, and the option that selects it in the long form. An
// environment in the address and --env together are refused: the command
// would run in one of them.
func (request *shortRequest) environment(read reading) (name string, option []string, err error) {
	if read.env == "" {
		if request.selected == project.LocalEnvironment {
			return "", nil, nil
		}

		return request.selected, nil, nil
	}

	if request.global || leadingEnvironment(request.args) {
		return "", nil, request.usage(
			"%s and --env both select an environment; select it once",
			request.typed,
		)
	}

	// Local too is passed on as the selection that it is: an --env further
	// on, which this function does not see behind an argument, then meets
	// it and is refused, instead of running the command there.
	if read.env == project.LocalEnvironment {
		return "", []string{"--env", read.env}, nil
	}

	return read.env, []string{"--env", read.env}, nil
}

// leadingEnvironment reports whether the options before the first
// argument select an environment. Later ones belong to the command that
// the arguments are passed to.
func leadingEnvironment(args []string) bool {
	for _, argument := range args {
		if argument == "--" || !strings.HasPrefix(argument, "-") {
			return false
		}

		if name, _, _ := strings.Cut(argument, "="); name == "--env" {
			return true
		}

		// -e, alone or after other global options as in -ne.
		if !strings.HasPrefix(argument, "--") &&
			strings.HasPrefix(strings.TrimLeft(argument[1:], "nvq"), "e") {
			return true
		}
	}

	return false
}

// targetLister lists the targets that a configuration has for a command.
type targetLister func(project.Effective) []string

// resolve reads the address as a target and an environment, and builds
// the command of the reading. An address with two readings is refused
// with the long form of each. label names the kind of the target, and
// targets lists the ones that the project has.
func (request *shortRequest) resolve(
	address []string,
	label string,
	targets targetLister,
	build func(reading) ([]string, error),
) ([]string, error) {
	if err := shortform.CheckAddress(address); err != nil {
		return nil, request.usage("%s: %w", request.typed, err)
	}

	readings, err := request.readings(address, targets)

	if err != nil {
		return nil, request.usage("%s: %w", request.typed, err)
	}

	if len(readings) == 1 {
		return build(readings[0])
	}

	var lines []string

	for _, read := range readings {
		if words, err := build(read); err == nil {
			lines = append(lines, "  "+rootName+" "+strings.Join(words, " "))
		}
	}

	if len(lines) == 0 {
		return build(readings[0])
	}

	return nil, request.usage(
		"%q in %s is both an environment and %s of the project; use the full command of the one you mean:\n%s",
		address[0],
		request.typed,
		label,
		strings.Join(lines, "\n"),
	)
}

// kindLabel names a kind of target in a message.
func kindLabel(kind string) string {
	switch kind {
	case shortform.Database:
		return "a database"
	case shortform.Link:
		return "a link"
	case shortform.Workflow:
		return "a workflow"
	default:
		return "a target"
	}
}

// readings splits an address by what its parts name. An environment is a
// name that taito.yaml defines or matches with a pattern, or local; any
// other part is the target. A lone part that is both has two readings.
// With two parts, the one that is an environment is the environment, and
// when both are, the first is the target if the project has it.
func (request *shortRequest) readings(address []string, targets targetLister) ([]reading, error) {
	file := request.file

	switch len(address) {
	case 0:
		return []reading{{}}, nil
	case 1:
		part := address[0]

		switch {
		case !file.Defines(part):
			return []reading{{target: part}}, nil
		case request.known(targets, part, part):
			return []reading{{env: part}, {target: part}}, nil
		default:
			return []reading{{env: part}}, nil
		}
	}

	first, second := address[0], address[1]

	switch firstEnv, secondEnv := file.Defines(first), file.Defines(second); {
	case firstEnv && secondEnv:
		// Both parts name an environment, so each may be the target of
		// the other. Two readings are refused by the caller.
		var both []reading

		if request.known(targets, first, second) {
			both = append(both, reading{target: first, env: second})
		}

		if first != second && request.known(targets, second, first) {
			both = append(both, reading{target: second, env: first})
		}

		if len(both) == 0 {
			return nil, errors.New("the address names two environments; use " + shortform.Grammar)
		}

		return both, nil
	case secondEnv:
		return []reading{{target: first, env: second}}, nil
	case firstEnv:
		return []reading{{target: second, env: first}}, nil
	default:
		return nil, fmt.Errorf(
			"%q is not an environment of the project (%s); use %s",
			second,
			request.environmentNames(),
			shortform.Grammar,
		)
	}
}

// environmentNames lists the environments of the project for a message:
// local, those that taito.yaml defines, and its patterns.
func (request *shortRequest) environmentNames() string {
	return strings.Join(
		slices.Concat(
			[]string{project.LocalEnvironment},
			request.file.Environments(),
			request.file.Patterns(),
		),
		", ",
	)
}

// listedTargets are the kinds of targets that taito.yaml lists in full, so
// that a name that it does not list is no target of the kind.
var listedTargets = []string{shortform.Database, shortform.Link, shortform.Workflow}

// notEnvironment reports the lone part of an address that is no
// environment of the project and no target of the form either, such as
// the canary of deploy:canary in a project without that environment and
// workflow: it names both lists, instead of the error of a command that
// runs without an environment.
func (request *shortRequest) notEnvironment(form shortform.Form, read reading) error {
	if read.env != "" || read.target == "" || request.file.Defines(read.target) {
		return nil
	}

	if form.Target == "" {
		return request.usage(
			"%q is not an environment of the project (%s), and %s takes no target; use %s",
			read.target,
			request.environmentNames(),
			form.Name,
			form.Synopsis(),
		)
	}

	if !slices.Contains(listedTargets, form.Target) {
		return nil
	}

	selected := request.selected

	if selected == project.LocalEnvironment {
		selected = ""
	}

	var names []string

	for _, environment := range []string{"", selected} {
		if config, err := request.file.Resolve(environment); err == nil {
			names = append(names, shortTargets(form.Target, config)...)
		}
	}

	slices.Sort(names)
	names = slices.Compact(names)

	if slices.Contains(names, read.target) {
		return nil
	}

	kind := strings.TrimPrefix(kindLabel(form.Target), "a ")
	listed := strings.Join(names, ", ")

	if listed == "" {
		listed = "none"
	}

	return request.usage(
		"%q is neither an environment nor %s of the project (environments: %s; %ss: %s); use %s",
		read.target,
		kindLabel(form.Target),
		request.environmentNames(),
		kind,
		listed,
		form.Synopsis(),
	)
}

// known reports whether the project has a target with the name, in local
// or in the environment.
func (request *shortRequest) known(targets targetLister, name, env string) bool {
	if targets == nil {
		return false
	}

	for _, environment := range []string{"", env} {
		config, err := request.file.Resolve(environment)

		if err == nil && slices.Contains(targets(config), name) {
			return true
		}
	}

	return false
}

// shortTargets lists the targets of a kind that config has.
func shortTargets(kind string, config project.Effective) []string {
	var names []string

	switch kind {
	case shortform.Container:
		names = slices.Concat(
			composeTargets(config), kubernetesTargets(config), cloudRunTargets(config),
		)
	case shortform.Database:
		names = databaseTargets(config)
	case shortform.Link:
		names = linkTargets(config)
	case shortform.Workflow:
		names = workflowTargets(config)
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// taskSuffixes lists the targets of the task name: what follows NAME- in
// the names of the tasks.
func taskSuffixes(name string) targetLister {
	return func(config project.Effective) []string {
		var suffixes []string

		for _, task := range taskTargets(config) {
			if suffix, found := strings.CutPrefix(task, name+"-"); found {
				suffixes = append(suffixes, suffix)
			}
		}

		return suffixes
	}
}

// form builds the command of a form of the table for a reading.
func (request *shortRequest) form(form shortform.Form, read reading) ([]string, error) {
	env, option, err := request.environment(read)

	if err != nil {
		return nil, err
	}

	config, err := request.file.Resolve(env)

	if err != nil {
		return nil, err
	}

	if err := request.notEnvironment(form, read); err != nil {
		return nil, err
	}

	if read.target != "" && form.Target == "" {
		return nil, request.usage("%s takes no target; use %s", form.Name, form.Synopsis())
	}

	if read.target == "" && form.NeedsTarget {
		return nil, request.usage("%s needs a target; use %s", form.Name, form.Synopsis())
	}

	run, cmd, err := pickRun(request.root, form, config, env, read.target)

	if err != nil {
		return nil, err
	}

	target, takes := read.target, targetUse(cmd)

	switch {
	case target != "" && takes == targetNone:
		return nil, request.usage(
			"%s takes no target; use %s %s",
			run.Command,
			rootName,
			strings.TrimSuffix(form.Name+":"+read.env, ":"),
		)
	case target == "" && form.DefaultTarget && takes == targetRequired:
		if target, err = onlyTarget(form, read.env, config); err != nil {
			return nil, request.usage("%w", err)
		}
	}

	switches, args := leadingSwitches(cmd, request.args)

	if form.Arguments == "SECRET" && len(args) == 0 {
		return nil, request.usage("%w", nameTheSecret(form, read.env, config))
	}

	words := slices.Concat(run.Words(), run.Options, option, switches)

	// The first arguments that are not options become the options of the
	// command that take them, unless the option is among the arguments.
	for _, name := range run.ArgumentOptions {
		index := firstArgument(cmd, args)

		if index < 0 || slices.ContainsFunc(args, func(argument string) bool {
			return argument == "--" || argument == name || strings.HasPrefix(argument, name+"=")
		}) {
			break
		}

		words = append(words, name, args[index])
		args = slices.Delete(slices.Clone(args), index, index+1)
	}

	// deploy:ENV TAG LABEL of the Bash version added scripts/helm-LABEL.yaml
	// for each label after the tag.
	if form.Arguments == "[TAG]" {
		if index := firstArgument(cmd, args); index >= 0 {
			return nil, request.usage(
				"%s",
				labelHint(form.Name, config.Directory, cmd, args[index:]),
			)
		}
	}

	if target != "" {
		words = append(words, target)
	}

	return slices.Concat(words, args), nil
}

// labelFile is the values file that the Bash version added for a label
// after the tag of deploy: the label in lower case, with its spaces as
// dashes and repeated dashes as one, in scripts/helm-LABEL.yaml.
func labelFile(label string) string {
	name := strings.ReplaceAll(strings.ToLower(label), " ", "-")

	for strings.Contains(name, "--") {
		name = strings.ReplaceAll(name, "--", "-")
	}

	return "scripts/helm-" + name + ".yaml"
}

// labelHint is the error of deploy:ENV TAG LABEL ..., the labels of the
// Bash version: it names the --render options of the files that the
// labels stand for. The Bash version skipped a label without a file, so a
// file that does not exist is named as one to leave out.
func labelHint(name, directory string, cmd *cobra.Command, args []string) string {
	var labels, options, missing []string

	for index := firstArgument(cmd, args); index >= 0; index = firstArgument(cmd, args) {
		label := args[index]
		args = args[index+1:]

		labels = append(labels, strconv.Quote(label))
		file := labelFile(label)

		if _, err := os.Stat(filepath.Join(directory, filepath.FromSlash(file))); err == nil {
			options = append(options, "--render "+process.Quote(file))
		} else {
			missing = append(missing, process.Quote(file))
		}
	}

	follow := "follows"

	if len(labels) > 1 {
		follow = "follow"
	}

	hint := fmt.Sprintf(
		"%s takes one TAG, and %s %s it. For a label, the Bash version added the Helm "+
			"values file scripts/helm-LABEL.yaml, with the label in lower case and its spaces "+
			"as dashes, and skipped a label without that file",
		name,
		strings.Join(labels, ", "),
		follow,
	)

	if len(options) > 0 {
		hint += "; use " + strings.Join(options, " ")
	}

	switch len(missing) {
	case 0:
	case 1:
		hint += "; " + missing[0] + " does not exist, so leave its label out"
	default:
		hint += "; " + strings.Join(missing, ", ") + " do not exist, so leave their labels out"
	}

	return hint
}

// leadingSwitches splits off the options at the start of args that are
// switches of cmd, such as --plan and --dry-run. They directly follow the
// words of a short form, so they are meant for taito and go before the
// target, where a command that passes its arguments on still reads them.
// An option with a value, an option that cmd does not have, and anything
// from -- on stay where they are.
func leadingSwitches(cmd *cobra.Command, args []string) (switches, rest []string) {
	if cmd == nil {
		return nil, args
	}

	for index, argument := range args {
		name, long := strings.CutPrefix(argument, "--")
		flag := cmd.Flag(name)

		if !long || name == "" || flag == nil || flag.Value.Type() != "bool" {
			return args[:index], args[index:]
		}
	}

	return args, nil
}

// firstArgument returns the index of the first of args that is neither an
// option nor the value of an option of cmd, such as the TAG of deploy:dev
// --values a.yaml TAG, or -1 when there is none before --.
func firstArgument(cmd *cobra.Command, args []string) int {
	for index := 0; index < len(args); index++ {
		argument := args[index]

		switch {
		case argument == "--":
			return -1
		case !strings.HasPrefix(argument, "-") || argument == "-":
			return index
		case strings.Contains(argument, "=") || cmd == nil:
			continue
		}

		// An option with a value, written apart from it, is followed by
		// the value: --values a.yaml, or -e dev.
		var flag *pflag.Flag

		if name, long := strings.CutPrefix(argument, "--"); long {
			flag = cmd.Flag(name)
		} else if len(argument) == 2 {
			flag = cmd.Flags().ShorthandLookup(argument[1:])

			if flag == nil {
				flag = cmd.InheritedFlags().ShorthandLookup(argument[1:])
			}
		}

		if flag != nil && flag.NoOptDefVal == "" {
			index++
		}
	}

	return -1
}

// The use of a target by a command: its first argument.
const (
	targetNone = iota
	targetOptional
	targetRequired
)

// targetUse tells whether cmd takes a target, from its synopsis.
func targetUse(cmd *cobra.Command) int {
	fields := strings.Fields(cmd.Use)

	switch {
	case len(fields) < 2:
		return targetNone
	case strings.HasPrefix(fields[1], "["):
		return targetOptional
	default:
		return targetRequired
	}
}

// findCommand returns the command of the long form with the words, or nil
// when the tree has none.
func findCommand(root *cobra.Command, words []string) *cobra.Command {
	cmd, rest, err := root.Find(words)

	if err != nil || cmd == root || len(rest) > 0 || cmd.HasSubCommands() ||
		cmd.Annotations[annotationNative] == "" {
		return nil
	}

	return cmd
}

// composeServer reports whether the environment of config runs Docker
// Compose on a server.
func composeServer(config project.Effective) bool {
	return config.Compose != nil && config.Compose.Host != ""
}

// applies reports whether a platform is that of the target in the
// environment env of config.
func applies(platform shortform.Platform, config project.Effective, env, target string) bool {
	has := func(targets []string) bool { return target == "" || slices.Contains(targets, target) }

	switch platform {
	case shortform.Compose:
		return env == "" || composeServer(config)
	case shortform.Remote:
		return env != "" && !composeServer(config)
	case shortform.Kubernetes:
		return env != "" && config.Kubernetes != nil && has(kubernetesTargets(config))
	case shortform.CloudRun:
		return env != "" && config.CloudRun != nil && has(cloudRunTargets(config))
	default:
		return true
	}
}

// pickRun returns the command of a form for a target in an environment:
// the first of its commands that exists and applies there.
func pickRun(
	root *cobra.Command,
	form shortform.Form,
	config project.Effective,
	env, target string,
) (shortform.Run, *cobra.Command, error) {
	var (
		platforms []string
		pending   bool
	)

	for _, run := range form.Runs {
		cmd := findCommand(root, run.Words())

		if cmd == nil {
			pending = pending || run.Pending

			continue
		}

		if applies(run.On, config, env, target) {
			return run, cmd, nil
		}

		if label := run.On.Label(); !slices.Contains(platforms, label) {
			platforms = append(platforms, label)
		}
	}

	fail := func(format string, values ...any) (shortform.Run, *cobra.Command, error) {
		return shortform.Run{}, nil, UsageError{
			Command: rootName,
			Err:     fmt.Errorf(format, values...),
		}
	}
	runsOn := strings.Join(platforms, ", ")

	switch {
	case len(platforms) == 0 && pending:
		return shortform.Run{}, nil, pendingError{form}
	case env == "":
		return fail(
			"%s runs on %s and needs an environment, as in %s %s",
			form.Name, runsOn, rootName, strings.Replace(form.Synopsis(), "[:ENV]", ":ENV", 1),
		)
	case len(platforms) == 1 && platforms[0] == shortform.Compose.Label():
		return fail(
			"%s runs the local Compose project, or that of an environment with compose.host, "+
				"and takes no other environment",
			form.Name,
		)
	}

	// Where the environment has the target, for which the form has no
	// command.
	for _, platform := range []shortform.Platform{shortform.Kubernetes, shortform.CloudRun} {
		if applies(platform, config, env, target) {
			return fail(
				"there is no %s for %s, where the environment %s has %s; %s runs on %s",
				form.Name,
				platform.Label(),
				env,
				cmpOr(target, "its containers"),
				form.Name,
				runsOn,
			)
		}
	}

	if target != "" && (config.Kubernetes != nil || config.CloudRun != nil) {
		return fail(
			"%q is not a target of kubernetes or cloudRun in the environment %s of %s",
			target,
			env,
			config.Path,
		)
	}

	return fail(
		"the environment %s of %s has no kubernetes or cloudRun section",
		env,
		config.Path,
	)
}

func cmpOr(value, fallback string) string {
	if value == "" {
		return fallback
	}

	return `"` + value + `"`
}

// defaultTargets are the targets that a form without one in its address
// chooses from: the databases, or the workflows. When the project has
// several workflows, those that deployments.lifecycle gives to the
// environment commands are left out, so that deploy:dev runs the one
// workflow that is not the apply, down or destroy of the environment.
// When that still leaves several, it runs the workflow named deploy.
func defaultTargets(form shortform.Form, config project.Effective) []string {
	names := shortTargets(form.Target, config)

	if form.Target != shortform.Workflow || len(names) < 2 {
		return names
	}

	deployed := slices.DeleteFunc(slices.Clone(names), func(name string) bool {
		for _, workflow := range config.Deployments.Lifecycle {
			if workflow == name {
				return true
			}
		}

		return false
	})

	if len(deployed) == 1 {
		return deployed
	}

	// Among several, the workflow named deploy is the one that deploy runs.
	if slices.Contains(names, "deploy") {
		return []string{"deploy"}
	}

	return names
}

// onlyTarget returns the target of a form without one in its address: the
// only database or workflow of the project.
func onlyTarget(form shortform.Form, env string, config project.Effective) (string, error) {
	names := defaultTargets(form, config)
	kind := strings.TrimPrefix(kindLabel(form.Target), "a ")

	switch len(names) {
	case 0:
		return "", fmt.Errorf("%s has no %ss", config.Path, kind)
	case 1:
		return names[0], nil
	}

	address := names[0]

	if env != "" {
		address += ":" + env
	}

	return "", fmt.Errorf(
		"the project has the %ss %s; name one, as in %s %s:%s",
		kind,
		strings.Join(names, ", "),
		rootName,
		form.Name,
		address,
	)
}

// nameTheSecret is the error of a short secret command without the name
// of a secret, which its command needs.
func nameTheSecret(form shortform.Form, env string, config project.Effective) error {
	address := form.Name

	if env != "" {
		address += ":" + env
	}

	names := slices.Sorted(maps.Keys(config.Secrets))

	if len(names) == 0 {
		return fmt.Errorf("%s has no secrets", config.Path)
	}

	return fmt.Errorf(
		"name the secret, as in %s %s %s; the secrets are %s",
		rootName,
		address,
		names[0],
		strings.Join(names, ", "),
	)
}

// maxCommandWords is more than the words of any command of the long form.
const maxCommandWords = 4

// addressed finds the command of the long form that rest starts with,
// when its last word has an address, as in database connect:main:dev.
func addressed(root *cobra.Command, rest []string) (shortform.Parsed, *cobra.Command, bool) {
	for count := min(maxCommandWords, len(rest)); count >= 1; count-- {
		parsed, err := shortform.Parse(rest, count)

		if err != nil || len(parsed.Address) == 0 {
			continue
		}

		if cmd := findCommand(root, parsed.Words); cmd != nil {
			return parsed, cmd, true
		}
	}

	return shortform.Parsed{}, nil, false
}

// command builds the command of a command of the long form with an
// address, such as database connect:main:dev: the target is its first
// argument. It returns nil for other arguments.
func (request *shortRequest) command(rest []string) ([]string, error) {
	parsed, cmd, found := addressed(request.root, rest)

	if !found {
		return nil, nil
	}

	request.typed, request.args = strings.Join(rest[:parsed.Used], " "), rest[parsed.Used:]
	words := parsed.Words

	// The targets of the command are those that it completes.
	return request.resolve(
		parsed.Address,
		"a target",
		request.app.targets[cmd],
		func(read reading) ([]string, error) {
			_, option, err := request.environment(read)

			if err != nil {
				return nil, err
			}

			if read.target != "" && targetUse(cmd) == targetNone {
				return nil, request.usage(
					"%s takes no target; use %s",
					strings.Join(words, " "),
					strings.Join(words, " ")+"[:ENV]",
				)
			}

			long := slices.Concat(words, option)

			if read.target != "" {
				long = append(long, read.target)
			}

			return slices.Concat(long, request.args), nil
		},
	)
}

// task builds the command of a task of the project that rest names:
// task run NAME. It returns nil when the project has no such task, unless
// the name is one that always was a task.
func (request *shortRequest) task(rest []string, base project.Effective) ([]string, error) {
	parsed, err := shortform.Parse(rest, 1)

	if err != nil {
		return nil, nil //nolint:nilerr // not a short form
	}

	name := parsed.Words[0]
	_, defined := base.Tasks[name]
	expected := slices.Contains(shortTasks, name)

	if !defined && !expected {
		// A task that only an environment has counts too.
		if valid := shortform.CheckAddress(
			parsed.Address,
		) == nil; len(parsed.Address) == 0 ||
			!valid {
			return nil, nil
		}

		// An address that does not resolve leaves no readings.
		readings, _ := request.readings(parsed.Address, taskSuffixes(name))

		if !slices.ContainsFunc(readings, func(read reading) bool {
			config, err := request.file.Resolve(read.env)

			return err == nil && shortTask(name, read.target, config) != nil
		}) {
			return nil, nil
		}
	}

	request.typed, request.args = rest[0], rest[1:]

	return request.resolve(
		parsed.Address,
		"a target of the task",
		taskSuffixes(name),
		func(read reading) ([]string, error) {
			env, option, err := request.environment(read)

			if err != nil {
				return nil, err
			}

			config, err := request.file.Resolve(env)

			if err != nil {
				return nil, err
			}

			words := shortTask(name, read.target, config)

			if words == nil {
				return nil, request.usage(
					"%s has no task %s; define it under tasks, and see %s task list",
					config.Path,
					name,
					rootName,
				)
			}

			// The environment and the switches of taito go before the name
			// of the task, since what follows the name is passed on to the
			// task.
			switches, args := leadingSwitches(
				findCommand(request.root, []string{"task", "run"}),
				request.args,
			)

			// NAME:TARGET -h asks for the help too, where TARGET is an
			// argument of the task.
			request.app.taskHelp = helpAlone(args)

			return slices.Concat(
				slices.Insert(words, 2, slices.Concat(option, switches)...),
				args,
			), nil
		},
	)
}

// shortTask returns the command of a short task command, or nil when the
// project has no task for it: the task NAME-TARGET, or the task NAME, which
// gets the target as its first argument. A task that a plugin disables in
// the environment counts, so that task run says why it does not run.
func shortTask(name, target string, config project.Effective) []string {
	defined := func(task string) bool {
		_, enabled := config.Tasks[task]
		_, disabled := config.DisabledTasks[task]

		return enabled || disabled
	}

	switch {
	case target != "" && defined(name+"-"+target):
		return []string{"task", "run", name + "-" + target}
	case !defined(name):
		return nil
	case target != "":
		return []string{"task", "run", name, target}
	default:
		return []string{"task", "run", name}
	}
}

// unknownCommand is the error of a command that is neither a command nor
// a short form.
// It names the closest commands and short forms.
func (app *App) unknownCommand(root *cobra.Command, args []string) error {
	// Outside a project the word is still unknown, and the commands that
	// need no project are its candidates. A directory of the Bash version
	// keeps its own error, which names the migration.
	file, err := app.load()
	outside := errors.Is(err, project.ErrConfigNotFound) &&
		!strings.Contains(err.Error(), project.LegacyConfigName)

	if err != nil && !outside {
		return err
	}

	// The short forms are read with the base configuration, so when that
	// is not valid, a short form is not unknown: the configuration is the
	// error.
	if !outside {
		if _, err := file.Resolve(""); err != nil {
			return err
		}
	}

	rest := withoutGlobals(root, args)

	if len(rest) == 0 || strings.HasPrefix(rest[0], "-") {
		return UsageError{Command: rootName, Err: fmt.Errorf(
			"%s is not an option of %s; options of a command go after the command words",
			strings.Join(args, " "),
			rootName,
		)}
	}

	word, _, _ := strings.Cut(rest[0], ":")
	typed := []string{word}

	if len(rest) > 1 && !strings.HasPrefix(rest[1], "-") {
		second, _, _ := strings.Cut(rest[1], ":")
		typed = append([]string{word + " " + second}, typed...)
	}

	cmd, remaining, err := root.Find(rest)
	group := err == nil && cmd != root && cmd.HasSubCommands() && len(remaining) > 0
	candidates := app.commandNames(root)

	// For an unknown action of a group, such as secret shwo, the short
	// forms of two words come first, and then the actions of the group.
	if group {
		candidates = slices.DeleteFunc(
			candidates,
			func(name string) bool { return !strings.HasPrefix(name, word+" ") },
		)
		typed = typed[:1]
	}

	hint := ""

	for _, name := range typed {
		if best := nearest(name, candidates); best != "" {
			hint = fmt.Sprintf("; did you mean %q?", best)

			break
		}
	}

	if group && hint == "" {
		return unknownAction(cmd, remaining[0])
	}

	return UsageError{Command: rootName, Err: fmt.Errorf(
		"unknown command %q%s\nA command is a command of %s --help, one of its aliases, or a task of the project",
		strings.Join(rest[:len(strings.Fields(typed[0]))], " "),
		hint,
		rootName,
	)}
}

// nearest returns the candidate that name is most likely a typing error
// of, or an empty string: at most two edits away for a name of five
// characters or more, and one for a shorter name.
func nearest(name string, candidates []string) string {
	best, limit := "", 1

	if len(name) >= 5 {
		limit = 2
	}

	for _, candidate := range candidates {
		if distance := extension.EditDistance(name, candidate); distance <= limit && distance > 0 {
			best, limit = candidate, distance-1
		}
	}

	return best
}

// commandNames lists what a command line may start with: the commands of
// the long form, the short forms, and the tasks of the project.
func (app *App) commandNames(root *cobra.Command) []string {
	var names []string

	for _, cmd := range entries(root) {
		path := strings.TrimPrefix(cmd.CommandPath(), rootName+" ")
		first, _, _ := strings.Cut(path, " ")
		names = append(names, path, first)
	}

	for _, form := range shortform.Forms {
		names = append(names, form.Name)
	}

	if file, err := app.load(); err == nil {
		if base, err := file.Resolve(""); err == nil {
			names = append(names, taskTargets(base)...)
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// noteLongForm prints the command that a short form stands for, with
// --plan and --verbose, so that what runs is never a guess.
func (app *App) noteLongForm() {
	if app.shortFor == "" || !app.plan && !app.verbose {
		return
	}

	writeNote(
		app.Stderr,
		ui.Muted,
		"%s is short for %s",
		app.shortFor,
		// The colour tells where the command starts and ends.
		ui.Accent.Render(strings.Join(app.longForm, " ")),
	)

	// In a terminal an empty line sets the note apart from the plan.
	if app.plan && ui.Terminal(app.Stdout) {
		_ = ui.Write(app.Stderr, ui.Text(""))
	}

	app.shortFor = ""
}

// markShortForms notes the short forms of each command on it, for the
// help and the reference.
func markShortForms(root *cobra.Command) {
	for _, form := range shortform.Forms {
		for _, run := range form.Runs {
			cmd := findCommand(root, run.Words())

			if cmd == nil {
				continue
			}

			line := rootName + " " + form.SynopsisOf(targetUse(cmd) != targetNone)

			if lines := strings.Split(
				cmd.Annotations[annotationShort],
				"\n",
			); !slices.Contains(
				lines,
				line,
			) {
				cmd.Annotations[annotationShort] = strings.TrimPrefix(
					cmd.Annotations[annotationShort]+"\n"+line, "\n",
				)
			}
		}
	}
}

// shortHelp describes the short forms in the root help, from the table.
func shortHelp(root *cobra.Command) string {
	var help strings.Builder

	help.WriteString("Command aliases, with the target and the environment in the command\n")

	entry := func(synopsis, runs string) {
		fmt.Fprintf(&help, "  %s\n      %s\n", synopsis, runs)
	}

	for _, group := range shortform.Groups {
		for _, form := range shortform.InGroup(group) {
			var commands []string

			for _, run := range form.Runs {
				if findCommand(root, run.Words()) != nil {
					commands = append(
						commands,
						strings.Join(slices.Concat([]string{run.Command}, run.Options), " "),
					)
				}
			}

			if len(commands) > 0 {
				entry(form.Synopsis(), strings.Join(commands, ", "))
			}
		}
	}

	entry(shortform.CommandSynopsis, "COMMAND --env ENV TARGET, for every command above")
	entry(shortform.TaskSynopsis, "task run TASK, for a task of the project")
	help.WriteString(
		"  A part of the address that names an environment of taito.yaml is the\n" +
			"  environment; another part is the target. The words of an alias may be\n" +
			"  joined with a hyphen, as in db-deploy:dev.\n",
	)

	return help.String()
}

// shortOpen translates open LINK:ENV to open --env ENV LINK: the address
// follows the argument of open, and options may follow the address. ENV is an environment of the project or
// local; anything else stays a link name, for the open command to report.
func (app *App) shortOpen(root *cobra.Command, args []string) []string {
	rest := withoutGlobals(root, args)
	globals := args[:len(args)-len(rest)]

	if len(rest) < 2 || rest[0] != "open" {
		return args
	}

	// Options may follow the address, as in open app:dev --plan. A word
	// that is not an option is not: open takes one link.
	trailing := rest[2:]

	if slices.ContainsFunc(trailing, func(word string) bool {
		return !strings.HasPrefix(word, "-") || word == "--" ||
			word == "--env" || strings.HasPrefix(word, "--env=")
	}) {
		return args
	}

	split := strings.LastIndex(rest[1], ":")

	if split <= 0 {
		return args
	}

	link, env := rest[1][:split], rest[1][split+1:]
	file, err := app.load()

	if err != nil {
		return args
	}

	switch _, global := globalEnvironment(root, globals); {
	case env == "local" && !global:
		app.shortFor, app.longForm = "open "+rest[1], []string{rootName, "open", link}

		return slices.Concat(globals, []string{"open", link}, trailing)
	case file.Defines(env) && !global:
		app.shortFor = "open " + rest[1]
		app.longForm = []string{rootName, "open", "--env", env, link}

		return slices.Concat(globals, []string{"open", "--env", env, link}, trailing)
	default:
		return args
	}
}

// writeShortSuggestions completes the short forms of the project: each
// line is a command with its address, such as restart:server:dev, of which
// the completion scripts offer one part at a time.
func (app *App) writeShortSuggestions(root *cobra.Command, mode string, prefix []string) error {
	// Completion does not fetch plugins.
	app.cachedPlugins = true

	file, err := app.load()

	if err != nil {
		return nil //nolint:nilerr // without a project there are no short forms to complete
	}

	base, err := file.Resolve("")

	if err != nil {
		return nil //nolint:nilerr // a configuration that does not resolve offers nothing
	}

	filter := strings.Join(prefix, " ")

	for _, suggestion := range shortSuggestions(root, file, base) {
		if !strings.HasPrefix(suggestion[0], filter) {
			continue
		}

		if err := writeSuggestion(
			app.Stdout, mode, suggestion[0], "Short for "+rootName+" "+suggestion[1],
		); err != nil {
			return err
		}
	}

	return nil
}

// shortEnvironment is an environment that the completion offers: the name
// to show, which for a pattern such as pr-* is its prefix pr-, for the
// user to finish, and the configuration that tells what the environment
// has.
type shortEnvironment struct {
	name   string
	config project.Effective
}

// shortEnvironments lists local, without a name, and the environments and
// patterns of the project that resolve.
func shortEnvironments(file project.File, base project.Effective) []shortEnvironment {
	environments := []shortEnvironment{{config: base}}

	for _, sample := range file.Samples("") {
		if sample.Entry == project.LocalEnvironment {
			continue
		}

		config, err := file.Resolve(sample.Name)

		if err != nil {
			continue
		}

		name := sample.Entry

		if project.IsEnvironmentPattern(name) {
			name = strings.TrimSuffix(name, "*")
		}

		environments = append(environments, shortEnvironment{name, config})
	}

	return environments
}

// shortSuggestions lists the short forms of a project, each with the
// command that it runs, in a stable order. It reads the configuration
// only: it runs no tools and reaches no network.
func shortSuggestions(root *cobra.Command, file project.File, base project.Effective) [][2]string {
	var lines [][2]string

	add := func(line, command string) { lines = append(lines, [2]string{line, command}) }
	environments := shortEnvironments(file, base)

	address := func(name string, parts ...string) string {
		for _, part := range parts {
			if part != "" {
				name += ":" + part
			}
		}

		return name
	}

	for _, form := range shortform.Forms {
		for _, env := range environments {
			// The secret forms are offered with an environment, where the
			// secrets of a store are.
			if env.name == "" && (form.NeedsEnvironment || form.Group == "Secrets") {
				continue
			}

			targets := []string{""}

			if form.Target != "" {
				targets = append(targets, shortTargets(form.Target, env.config)...)
			}

			// The only database or workflow needs no name.
			if form.DefaultTarget && len(defaultTargets(form, env.config)) == 1 {
				targets = targets[:1]
			}

			for _, target := range targets {
				run, cmd, err := pickRun(root, form, env.config, env.name, target)

				if err != nil {
					continue
				}

				switch takes := targetUse(cmd); {
				case form.Target == "":
				case (form.TrailingAddress || form.NeedsTarget) && target == "":
					continue
				case form.TrailingAddress:
					add(address(form.Name+" "+target, env.name), run.Command)

					continue
				case target != "" && takes == targetNone:
					continue
				// In local the bare word is offered also for a command that
				// needs a target, to go on from: Compose services need not
				// be among compose.targets.
				case target == "" && takes == targetRequired && !form.DefaultTarget && env.name != "":
					continue
				case target == "" && form.DefaultTarget && takes == targetRequired &&
					len(defaultTargets(form, env.config)) != 1:
					continue
				}

				line := address(form.Name, target, env.name)
				add(line, run.Command)

				if form.Group == "Secrets" {
					for _, secret := range secretTargets(env.config) {
						add(line+" "+secret, run.Command)
					}
				}
			}
		}
	}

	for _, env := range environments {
		for _, task := range taskTargets(env.config) {
			if form, found := shortform.Find(task); found && !form.NeedsTarget ||
				isNative(root, []string{task}) ||
				strings.Contains(task, ":") {
				continue
			}

			add(address(task, env.name), "task run "+task)
		}
	}

	return lines
}

// shortFormWarnings lists the tasks of the project that a short form
// hides: the form wins, and the task runs with task run.
func shortFormWarnings(root *cobra.Command, file project.File) []string {
	base, err := file.Resolve("")

	if err != nil {
		return nil
	}

	var warnings []string

	for _, task := range taskTargets(base) {
		form, found := shortform.Find(task)

		// A form that needs a target leaves the bare name to the task.
		if !found || form.NeedsTarget ||
			!slices.ContainsFunc(form.Runs, func(run shortform.Run) bool {
				return findCommand(root, run.Words()) != nil
			}) {
			continue
		}

		// A task that the database names under migrate is what the form
		// runs: db deploy runs database migrate deploy, which runs it.
		if slices.ContainsFunc(
			slices.Collect(maps.Values(base.Databases)),
			func(db project.Database) bool {
				return slices.Contains(slices.Collect(maps.Values(db.Migrate)), task)
			},
		) && strings.HasPrefix(form.Runs[0].Command, "database migrate ") {
			continue
		}

		warnings = append(warnings, fmt.Sprintf(
			"task %s has the name of the alias %s, which wins: %s %s runs %s %s; "+
				"run the task with %s task run %s",
			task, form.Name, rootName, task, rootName, form.Runs[0].Command, rootName, task,
		))
	}

	return warnings
}

// globalEnvironment returns the environment that the global options
// select, and whether one of them is --env.
func globalEnvironment(root *cobra.Command, globals []string) (env string, given bool) {
	flags := pflag.NewFlagSet(rootName, pflag.ContinueOnError)
	flags.AddFlagSet(root.PersistentFlags())
	flags.SetOutput(io.Discard)

	// The options are parsed again when the command runs, so the values
	// that this leaves in them do not matter.
	if flags.Parse(slices.Clone(globals)) != nil {
		return "", false
	}

	flag := flags.Lookup("env")

	return flag.Value.String(), flag.Changed
}
