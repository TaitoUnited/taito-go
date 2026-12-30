package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/prompt"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// addOptions are the options of secret add.
type addOptions struct {
	kind     string
	length   int
	fromFile string
	// fromEnv is the environment whose value of the secret is copied.
	fromEnv string
	// declareOnly writes the declaration and sets no value.
	declareOnly bool
	yes         bool
}

// secretDocs is the page that tells how a secret reaches what reads it.
//
//nolint:gosec // The address of a page, not a credential.
const secretDocs = "https://taitounited.github.io/taito-go/guides/secrets/add-a-secret/"

func (app *App) secretAddCommand() *cobra.Command {
	var options addOptions

	return app.command(spec{
		use:   "add [NAME]",
		short: "Declare a new secret and set its value",
		long: "Add declares a secret under secrets in the configuration and sets its value. It adds the entry\n" +
			"after the last secret, in .taito/secrets.yaml when the project has that part and otherwise in\n" +
			"taito.yaml, and changes no other line of the file. No value is ever shown.\n\n" +
			"In a terminal, add asks for the name and for how the value is made, and shows the declaration\n" +
			"before it writes it. It sets the value in the selected environment, local without --env, and\n" +
			"then offers the other environments one by one. At the end it lists what is left for you: the\n" +
			"settings that give the secret to what reads it, and the environments without a value.\n\n" +
			"Every answer has an option, so that add also runs without a terminal, where it sets the value in\n" +
			"one environment:\n\n" +
			"  - --type and --length say how the value is made. A value of the type manual is read from stdin.\n" +
			"  - --from-file gives the file of a file or htpasswd secret.\n" +
			"  - --from-env copies the value from another environment.\n" +
			"  - --declare-only writes the declaration and sets no value.\n" +
			"  - --plan prints the declaration and its file without writing anything.\n\n" +
			"NAME is the name of the entry. Where the stores of the project name a secret with\n" +
			"${secret.property}, a name without a dot gets the suffix that most secrets of the project have,\n" +
			"such as '.secret'. In a terminal, add asks for it.\n\n" +
			"When the value cannot be set, the declaration stays and add says which command sets the value.",
		args: cobra.MaximumNArgs(1),
		plan: true,
		example: examples(
			"# Answer the questions in a terminal",
			rootName+" secret add",
			"# A random string of 48 characters in dev",
			rootName+" secret add --env dev --type string --length 48 session-key",
			"# A value that you have, from stdin",
			"printf '%s' \"$TOKEN\" | "+rootName+" secret add --env dev --type manual api-token",
			"# Use the value of dev for local development",
			rootName+" secret add --from-env dev api-token",
			"# Only the declaration, for a person to set the value",
			rootName+" secret add --declare-only --type manual api-token",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(
				&options.kind,
				"type",
				"",
				"how the value is made: string, words, uuid, manual, file, htpasswd, htpasswd-plain or csrkey",
			)
			flags.IntVar(&options.length, "length", 0,
				"the number of characters of a string, or of words, or the shortest manual value")
			flags.StringVar(
				&options.fromFile,
				"from-file",
				"",
				"read the value of a file secret, or the USER:PASSWORD lines of an htpasswd secret, from this file, or from stdin with -",
			)
			flags.StringVar(&options.fromEnv, "from-env", "",
				"copy the value from this environment instead of making one")
			flags.BoolVar(&options.declareOnly, "declare-only", false,
				"write the declaration and set no value")
			flags.BoolVar(&options.yes, "yes", false,
				"write the declaration without asking")
		},
		run: func(cmd *cobra.Command, args []string) error {
			return app.addSecret(cmd, args, options)
		},
	})
}

// addSecret declares a secret and sets its value, asking in a terminal for
// what the options do not say.
func (app *App) addSecret(cmd *cobra.Command, args []string, options addOptions) error {
	ctx := cmd.Context()
	flags := cmd.Flags()
	asks := stdinIsTerminal(app.Stdin) && !ciMode()

	switch {
	case options.declareOnly && (options.fromEnv != "" || options.fromFile != ""):
		return usageErrorf(
			cmd,
			"--declare-only sets no value; leave out --from-env and --from-file",
		)
	case options.fromEnv != "" && options.fromFile != "":
		return usageErrorf(cmd, "give the value with --from-env or --from-file, not both")
	case flags.Changed("length") && options.length < 1:
		return usageErrorf(cmd, "--length %d: give a length of at least 1", options.length)
	}

	file, err := app.load()

	if err != nil {
		return configuration(err)
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	if options.fromEnv != "" {
		if options.fromEnv == config.Environment {
			return usageErrorf(cmd, "--from-env %s is the environment of the command; name another",
				options.fromEnv)
		}

		if _, err := app.resolveFor(options.fromEnv); err != nil {
			return err
		}
	}

	if asks && !app.plan {
		if err := ui.Write(
			app.Stderr,
			ui.Heading("Add a secret to "+config.Name),
		); err != nil {
			return err
		}
	}

	name, err := app.addName(ctx, cmd, file, config, args, asks)

	if err != nil {
		return err
	}

	method, err := app.addMethod(ctx, cmd, options, asks)

	if err != nil {
		return err
	}

	// A value from stdin is piped: a terminal that is not asked, as in
	// CI/CD mode, would wait for it without a word.
	if method.Manual() && !asks && !options.declareOnly && options.fromEnv == "" &&
		stdinIsTerminal(app.Stdin) {
		return usageErrorf(
			cmd,
			"the value of a manual secret is typed in a terminal, which this run does not ask; "+
				"pipe the value on stdin, or pass --declare-only",
		)
	}

	edit, err := project.DeclareSecret(file.Path, name, method)

	if err != nil {
		return err
	}

	if app.plan {
		return app.writeAddPlan(config, name, method, edit, options)
	}

	if asks {
		if err := app.showDeclaration(edit); err != nil {
			return err
		}

		if !options.yes {
			if err := app.confirmDeclaration(ctx); err != nil {
				return err
			}
		}
	}

	if config, err = app.declare(edit, name); err != nil {
		return err
	}

	adding := secretAdding{name: name, method: method, options: options, asks: asks}

	if !options.declareOnly {
		how := valueSource{}

		if options.fromEnv != "" {
			how.copyFrom = options.fromEnv
		}

		adding.setValue(ctx, app, config, how)

		if asks && ctx.Err() == nil {
			if err := adding.others(ctx, app, file); err != nil && ctx.Err() == nil {
				return err
			}
		}
	}

	if err := app.writeLeft(file, config, adding); err != nil {
		return err
	}

	// An interrupted run ends as one, after it has said what is left.
	if ctx.Err() != nil {
		return context.Cause(ctx)
	}

	if len(adding.failed) > 0 {
		return fmt.Errorf(
			"secret %q is declared and has no value in %s",
			name,
			strings.Join(adding.failed, ", "),
		)
	}

	return nil
}

// resolveFor resolves the configuration for environment, as resolve does
// for the environment of the command.
func (app *App) resolveFor(environment string) (project.Effective, error) {
	selected := app.env

	defer func() { app.env = selected }()

	app.env = environment

	if environment == project.LocalEnvironment && selected == "" {
		app.env = ""
	}

	return app.resolve()
}

// addName returns the name of the new secret: the argument, or the answer
// in a terminal, with a suffix where the stores of the project use one.
func (app *App) addName(
	ctx context.Context,
	cmd *cobra.Command,
	file project.File,
	config project.Effective,
	args []string,
	asks bool,
) (string, error) {
	name := ""

	switch {
	case len(args) == 1:
		name = strings.TrimSpace(args[0])
	case asks:
		answer, err := app.askField(ctx, "Name of the secret", "")

		if err != nil {
			return "", err
		}

		name = answer
	}

	if name == "" {
		return "", usageErrorf(cmd, "name the secret to add")
	}

	if existing, err := ops.SecretName(config, name); err == nil {
		return "", fmt.Errorf(
			"secret %q is already declared in %s; store a value with '%s secret write %s' "+
				"or replace it with '%s secret rotate %s'",
			existing, config.Path, rootName, existing, rootName, existing,
		)
	}

	if strings.Contains(name, ".") || !usesSecretProperty(file) {
		return name, nil
	}

	suffix := commonSuffix(config)

	if asks {
		answer, err := app.askField(ctx, "Suffix of the name", suffix)

		if err != nil {
			return "", err
		}

		suffix = strings.TrimPrefix(answer, ".")
	}

	name += "." + suffix

	if _, found := config.Secrets[name]; found {
		return "", fmt.Errorf(
			"secret %q is already declared in %s; give the whole name of the new secret, "+
				"with the part after the dot",
			name, config.Path,
		)
	}

	if asks {
		if err := ui.Write(
			app.Stderr,
			ui.Text("  "+ui.Muted.Render("The secret will be named")+" "+ui.Strong.Render(name)),
		); err != nil {
			return "", err
		}
	}

	return name, nil
}

// usesSecretProperty tells whether the configuration names the stores of
// its secrets by the part of the name after the dot.
func usesSecretProperty(file project.File) bool {
	joined, err := file.Joined()

	return err == nil && strings.Contains(string(joined), project.SecretPropertyVariable)
}

// commonSuffix is the part after the last dot that most secrets of config
// have, or secret when none has one.
func commonSuffix(config project.Effective) string {
	counts := map[string]int{}

	for alias := range config.Secrets {
		if dot := strings.LastIndex(alias, "."); dot > 0 && dot < len(alias)-1 {
			counts[alias[dot+1:]]++
		}
	}

	best := "secret"

	for _, suffix := range slices.Sorted(maps.Keys(counts)) {
		if counts[suffix] > counts[best] {
			best = suffix
		}
	}

	return best
}

// addChoices are the ways to make the value that add offers, the most
// common first, with the type of each.
var addChoices = []struct{ label, kind string }{
	{"I type or paste it", "manual"},
	{"Random string", "string"},
	{"UUID", "uuid"},
	{"From a file", "file"},
}

// addMethod returns how the value of the new secret is made: --type and
// --length, or the answers in a terminal.
func (app *App) addMethod(
	ctx context.Context,
	cmd *cobra.Command,
	options addOptions,
	asks bool,
) (*project.SecretGenerate, error) {
	flags := cmd.Flags()
	method := &project.SecretGenerate{Type: options.kind, Length: options.length}

	switch {
	case flags.Changed("type"):
	case options.fromFile != "":
		method.Type = "file"
	case options.fromEnv != "" || options.declareOnly && !asks:
		// A value that comes from elsewhere is one that a person has.
		method.Type = "manual"
	case asks:
		labels := make([]string, len(addChoices))

		for i, choice := range addChoices {
			labels[i] = choice.label
		}

		choice, err := app.choose(ctx, "How is the value made?", labels)

		if err != nil {
			return nil, err
		}

		method.Type = addChoices[choice].kind

		if method.Type == "string" && !flags.Changed("length") {
			answer, err := app.askField(ctx, "Length", "40")

			if err != nil {
				return nil, err
			}

			if method.Length, err = strconv.Atoi(answer); err != nil {
				return nil, fmt.Errorf("length %q: give a number", answer)
			}
		}
	default:
		return nil, usageErrorf(
			cmd,
			"say how the value is made with --type, such as --type string or --type manual, "+
				"or run the command in a terminal",
		)
	}

	if !method.Random() && !method.Manual() && !flags.Changed("length") {
		method.Length = 0
	}

	if options.fromFile != "" && method.Type != "file" && !method.Htpasswd() {
		return nil, usageErrorf(
			cmd,
			"--from-file gives the value of a secret of the type file, htpasswd or htpasswd-plain, "+
				"not %s; pipe the value of a manual secret on stdin",
			method.Type,
		)
	}

	if err := checkMethod(method); err != nil {
		if !slices.Contains(generateTypes, method.Type) {
			return nil, usageErrorf(cmd, "--type %s: %v", method.Type, err)
		}

		return nil, usageErrorf(cmd, "--length %d: %v", method.Length, err)
	}

	return method, nil
}

// choose asks question with the choices of options on stderr and returns
// the index of the answer. Ctrl-C cancels the command.
func (app *App) choose(ctx context.Context, question string, options []string) (int, error) {
	if err := ui.Write(app.Stderr, ui.Text("")); err != nil {
		return 0, err
	}

	choice, err := prompt.Select(ctx, app.Stdin, ui.Writer(app.Stderr), prompt.Choices{
		Options: options,
		Render: func(cursor int) []string {
			return ui.ChoiceLines(question, options, cursor)
		},
		Answered: func(choice int) string { return ui.Answered(question, options[choice]) },
	})

	if errors.Is(err, prompt.ErrInterrupted) {
		_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: "Cancelled"})

		return 0, errCancelled
	}

	return choice, err
}

// askField asks a question of the flow on stderr, after an empty line, and
// reads a line that is shown as typed. An empty line gives fallback. In a
// terminal the question then gives way to a line with its answer.
func (app *App) askField(ctx context.Context, text, fallback string) (string, error) {
	if err := ui.Write(app.Stderr, ui.Text(""), ui.Ask{Text: text, Default: fallback}); err != nil {
		return "", err
	}

	line, err := prompt.ReadLineContext(ctx, app.Stdin)

	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return "", err
	}

	answer := cmp.Or(strings.TrimSpace(line), fallback)

	if answer != "" && stdinIsTerminal(app.Stdin) && ui.Terminal(app.Stderr) {
		return answer, ui.Reanswer(app.Stderr, text, answer)
	}

	return answer, nil
}

// askHiddenField asks a question of the flow on stderr and reads a line
// without echo.
func (app *App) askHiddenField(ctx context.Context, text string) (string, error) {
	if err := ui.Write(app.Stderr, ui.Ask{Text: text}); err != nil {
		return "", err
	}

	value, err := readHidden(ctx, app.Stdin)

	_, _ = fmt.Fprintln(app.Stderr)

	return value, err
}

// showDeclaration prints the lines that the edit adds, and their file.
func (app *App) showDeclaration(edit project.SecretEdit) error {
	return ui.Write(
		app.Stderr,
		ui.Text(""),
		ui.Box{Title: "Declaration in " + app.shownPath(edit.Path), Text: edit.Lines, YAML: true},
	)
}

// shownPath is path relative to the working directory, when it is in it.
func (app *App) shownPath(path string) string {
	directory, err := app.workDir()

	if err != nil {
		return path
	}

	if relative, found := strings.CutPrefix(path, strings.TrimSuffix(directory, "/")+"/"); found {
		return relative
	}

	return path
}

// confirmDeclaration asks before the configuration is edited; Enter
// agrees.
func (app *App) confirmDeclaration(ctx context.Context) error {
	choice, err := app.choose(ctx, "Write it?", []string{"Yes, write it", "No, cancel"})

	if err != nil || choice == 0 {
		return err
	}

	_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: "Cancelled"})

	return errCancelled
}

// declare writes the declaration and reads the configuration again. A
// declaration that the configuration does not accept, such as a secret
// without a store, is taken back.
func (app *App) declare(edit project.SecretEdit, name string) (project.Effective, error) {
	if err := edit.Apply(); err != nil {
		return project.Effective{}, fmt.Errorf("write %s: %w", edit.Path, err)
	}

	app.loadFile = nil

	config, err := app.resolve()

	if err == nil {
		if _, found := config.Secrets[name]; !found {
			err = fmt.Errorf("the configuration does not read secret %q from %s", name, edit.Path)
		}
	}

	if err != nil {
		app.loadFile = nil

		if reverted := edit.Revert(); reverted != nil {
			return project.Effective{}, errors.Join(err, reverted)
		}

		return project.Effective{}, fmt.Errorf(
			"secret %q was not added, as the configuration does not accept it: %w",
			name,
			err,
		)
	}

	return config, ui.Write(
		app.Stderr,
		ui.Status{
			Tone: ui.Good,
			Text: fmt.Sprintf("Declared %s in %s", name, app.shownPath(edit.Path)),
		},
	)
}

// valueSource tells where the value of an environment comes from: another
// environment, the keyboard, or, with neither, the method of the secret.
type valueSource struct {
	copyFrom string
	typed    bool
}

// secretAdding is a secret that add declared, and where its value went.
type secretAdding struct {
	name    string
	method  *project.SecretGenerate
	options addOptions
	asks    bool
	// set and failed are the environments that got a value, in order, and
	// those where setting it failed. kept are those that had one.
	set, kept, failed []string
	// outcomes tells what became of the value in each of those.
	outcomes map[string]string
}

// storeText describes where config keeps the secret alias.
func storeText(config project.Effective, alias string) string {
	ref := config.Secrets[alias]

	if path, file, err := ops.SecretFile(config, alias); err == nil && file {
		return "file " + path
	}

	if ref.Kubernetes != nil {
		return fmt.Sprintf("Kubernetes secret %s, key %s", ref.Kubernetes.Name, ref.Kubernetes.Key)
	}

	return ref.Store()
}

// shownStore is storeText with the path of a file as shownPath gives it.
func (app *App) shownStore(config project.Effective, alias string) string {
	text := storeText(config, alias)

	if path, file := strings.CutPrefix(text, "file "); file {
		return "file " + app.shownPath(path)
	}

	return text
}

// setValue sets the value of the secret in the environment of config and
// reports it. A failure is reported and recorded, and does not end the
// command: the secret stays declared.
func (adding *secretAdding) setValue(
	ctx context.Context,
	app *App,
	config project.Effective,
	how valueSource,
) {
	environment := config.Environment

	_ = ui.Write(
		app.Stderr,
		ui.Text(""),
		ui.Heading("Value in "+environment),
		ui.Text("  "+ui.Muted.Render("Store")+"  "+app.shownStore(config, adding.name)),
	)

	done, err := adding.store(ctx, app, config, how)

	if adding.outcomes == nil {
		adding.outcomes = map[string]string{}
	}

	switch {
	case err != nil && (errors.Is(err, errCancelled) || ctx.Err() != nil):
		adding.failed = append(adding.failed, environment)
		adding.outcomes[environment] = ui.Warn.Mark() + " No value: cancelled"
	case err != nil:
		adding.failed = append(adding.failed, environment)
		adding.outcomes[environment] = ui.Bad.Mark() + " No value: it could not be set"

		_ = ui.Write(
			app.Stderr,
			ui.Status{Tone: ui.Bad, Text: environment + ": " + err.Error()},
			ui.Text(fmt.Sprintf(
				"  The secret is declared and has no value in %s yet. Set it with:\n    %s",
				environment,
				ui.Accent.Render(valueCommand(adding.name, environment)),
			)),
		)
	case done == "":
		adding.kept = append(adding.kept, environment)
		adding.outcomes[environment] = ui.Good.Mark() + " Kept the value that it had"

		_ = ui.Write(app.Stderr, ui.Status{
			Tone: ui.Warn,
			Text: fmt.Sprintf("Kept the value that the secret has in %s", environment),
		})
	default:
		adding.set = append(adding.set, environment)
		adding.outcomes[environment] = ui.Good.Mark() + " " + strings.TrimSuffix(
			strings.TrimSuffix(done, " in "+environment), " to "+environment)

		// The environment that the value was copied from has it.
		if from := how.copyFrom; from != "" && !slices.Contains(adding.environments(), from) {
			adding.kept = append(adding.kept, from)
			adding.outcomes[from] = ui.Good.Mark() + " Has the value that was copied"
		}

		_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Good, Text: done})
	}
}

// environments are the environments that add has dealt with, in order.
func (adding *secretAdding) environments() []string {
	return slices.Concat(adding.set, adding.kept, adding.failed)
}

// rows are the environments of the summary: those that the configuration
// defines by name, local first, and then the others that add dealt with,
// such as one that matches a pattern.
func (adding *secretAdding) rows(file project.File) []string {
	rows := environmentsWithLocal(file)

	for _, environment := range adding.environments() {
		if !slices.Contains(rows, environment) {
			rows = append(rows, environment)
		}
	}

	return rows
}

// valueCommand is the command that sets the value of the secret alias in
// environment.
func valueCommand(alias, environment string) string {
	command := rootName + " secret generate"

	if environment != project.LocalEnvironment {
		command += " --env " + environment
	}

	return command + " " + alias
}

// store makes or copies the value and stores it, and returns what it did,
// such as "Generated a value of 48 characters", or nothing when the secret
// has a value that it keeps.
func (adding *secretAdding) store(
	ctx context.Context,
	app *App,
	config project.Effective,
	how valueSource,
) (string, error) {
	providers := app.providers()
	alias := adding.name

	if err := providers.CheckWriteSecret(config, alias, true); err != nil {
		return "", err
	}

	if _, found, err := providers.FindSecret(ctx, config, alias); err != nil {
		return "", err
	} else if found {
		return "", nil
	}

	var (
		value []byte
		done  string
	)

	item := secretMethod{alias: alias, generate: adding.method, ref: config.Secrets[alias]}
	options := generateOptions{fromFile: adding.options.fromFile}

	switch {
	case how.copyFrom != "":
		source, err := app.resolveFor(how.copyFrom)

		if err != nil {
			return "", err
		}

		if value, err = providers.ReadSecret(ctx, source, alias); err != nil {
			return "", fmt.Errorf("read the value of %s: %w", how.copyFrom, err)
		}

		done = "Copied the value from " + how.copyFrom + " to " + config.Environment
	case how.typed || adding.method.Manual() && adding.asks:
		// The length of a random secret is that of a generated value, not
		// the least that a person may type.
		question, minimum := "Value", (*project.SecretGenerate)(nil).ManualLength()

		if adding.method.Manual() {
			minimum = adding.method.ManualLength()
		}

		if minimum > 1 {
			question = fmt.Sprintf("Value (at least %d characters)", minimum)
		}

		warn := func(problem string) error {
			return ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: problem})
		}

		typed, err := app.typedValueAsked(ctx, alias, minimum, question,
			"The same value again", app.askHiddenField, warn)

		if err != nil {
			return "", err
		}

		value, done = typed, "Stored the value in "+config.Environment
	case adding.method.Manual():
		// Without a terminal the value comes from stdin, as it does for
		// secret write.
		data, err := app.readPiped(ctx, app.Stdin, "--from-env ENV")

		if err != nil {
			return "", fmt.Errorf("read secret input: %w", err)
		}

		if len(data) == 0 {
			return "", errors.New("no value on stdin")
		}

		length := utf8.RuneCount(bytes.TrimRight(data, "\r\n"))

		// A piped value is a person's own, like that of secret write: only
		// a length that the declaration sets is held against it.
		if minimum := adding.method.Length; length < minimum {
			return "", fmt.Errorf(
				"the value on stdin has %d characters, and the secret needs at least %d",
				length, minimum,
			)
		}

		value, done = data, "Stored the value in "+config.Environment
	default:
		if err := app.checkInteractive([]secretMethod{item}, options); err != nil {
			return "", err
		}

		made, err := app.secretValue(ctx, item, options)

		if err != nil {
			return "", err
		}

		value, done = made.value, "Stored the value in "+config.Environment

		if adding.method.Random() {
			done = "Generated a value (" + adding.method.Method() + ") in " + config.Environment
		}

		defer func() { _ = app.writeRequest(alias, made.csr) }()
	}

	return done, providers.WriteSecret(ctx, config, alias, value, true)
}

// doneChoice is the answer that ends a list of follow-up choices. It is the
// first choice, so that Enter ends the flow.
const doneChoice = "No, I am done"

// others offers the environments that have no value yet, one by one, until
// the person is done or none is left.
func (adding *secretAdding) others(ctx context.Context, app *App, file project.File) error {
	for {
		var remaining []string

		for _, environment := range environmentsWithLocal(file) {
			if !slices.Contains(adding.environments(), environment) {
				remaining = append(remaining, environment)
			}
		}

		if len(remaining) == 0 {
			return nil
		}

		choice, err := app.choose(
			ctx,
			"Add it to another environment?",
			append([]string{doneChoice}, remaining...),
		)

		if err != nil || choice == 0 {
			return err
		}

		config, err := app.resolveFor(remaining[choice-1])

		if err != nil {
			return err
		}

		how, err := adding.source(ctx, app, config.Environment)

		if err != nil {
			return err
		}

		adding.setValue(ctx, app, config, how)
	}
}

// environmentsWithLocal are the environments that the configuration
// defines by name, local first.
func environmentsWithLocal(file project.File) []string {
	environments := []string{project.LocalEnvironment}

	for _, environment := range file.Environments() {
		if environment != project.LocalEnvironment {
			environments = append(environments, environment)
		}
	}

	return environments
}

// source asks where the value of environment comes from. A secret whose
// value a person gives is not asked when no environment has a value to
// copy.
func (adding *secretAdding) source(
	ctx context.Context,
	app *App,
	environment string,
) (valueSource, error) {
	first := "I type or paste it"
	sources := []valueSource{{typed: true}}

	switch {
	case adding.method.Type == "file":
		first, sources[0] = "From a file", valueSource{}
	case adding.method.Htpasswd():
		first, sources[0] = "I enter the users", valueSource{}
	case adding.method.Type == "csrkey":
		first, sources[0] = "A new key and certificate request", valueSource{}
	}

	labels := []string{first}

	for _, other := range adding.set {
		labels = append(labels, "Copy from "+other)
		sources = append(sources, valueSource{copyFrom: other})
	}

	if adding.method.Random() {
		labels = append(labels, "Generate a new one")
		sources = append(sources, valueSource{})
	}

	if len(labels) == 1 {
		return sources[0], nil
	}

	choice, err := app.choose(ctx, "Value for "+environment, labels)

	return sources[choice], err
}

// writeLeft lists what add leaves to the person: the settings that give
// the secret to what reads it, and the environments without a value.
func (app *App) writeLeft(file project.File, config project.Effective, adding secretAdding) error {
	group, _, _ := strings.Cut(adding.name, ".")
	variable := strings.ToUpper(strings.NewReplacer("-", "_", ".", "_").Replace(group))

	var items []string

	if local, err := app.resolveFor(project.LocalEnvironment); err == nil && local.Compose != nil &&
		len(local.Compose.Services) > 0 {
		service := slices.Sorted(maps.Keys(local.Compose.Services))[0]
		items = append(items, "Give it to a local container, in the compose section:\n"+
			"  services:\n    "+service+":\n      secretRefs:\n        "+variable+": "+adding.name)
	}

	if len(config.Deployments.Terraform) > 0 {
		module := slices.Sorted(maps.Keys(config.Deployments.Terraform))[0]
		items = append(items, "Give it to Terraform, in deployments.terraform."+module+":\n"+
			"  secretVariables:\n    "+strings.ToLower(variable)+": "+adding.name)
	}

	if len(config.Deployments.Helm) > 0 {
		items = append(items,
			"Give it to the Helm release: map the secret in the values of the chart, where the "+
				"other secrets of the project are.")
	}

	for _, environment := range adding.rows(file) {
		if !slices.Contains(slices.Concat(adding.set, adding.kept), environment) {
			items = append(items, "Set the value in "+environment+":\n  "+
				ui.Accent.Render(valueCommand(adding.name, environment)))
		}
	}

	table := &ui.Table{
		Header: []string{"Environment", "Value"},
		Border: ui.Terminal(app.Stderr),
		Indent: "  ",
		Tones:  []ui.Tone{ui.Accent},
	}

	for _, environment := range adding.rows(file) {
		table.Row(
			environment,
			cmp.Or(adding.outcomes[environment], ui.Muted.Render("- No value yet")),
		)
	}

	if err := ui.Write(app.Stderr, ui.Text(""), ui.Heading("Summary"), table); err != nil ||
		len(items) == 0 {
		return err
	}

	return ui.Write(
		app.Stderr,
		ui.Text(""),
		ui.Heading("Left for you"),
		ui.Numbered(items...),
		ui.Text(""),
		ui.Text(ui.Muted.Render("Guide")+"  "+ui.Link.Render(secretDocs)),
	)
}

// addPlan is the plan of secret add.
type addPlan struct {
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	Secret        string `json:"secret"`
	// File is the file that gets the declaration, and Declaration its
	// lines.
	File        string `json:"file"`
	Declaration string `json:"declaration"`
	Method      string `json:"method"`
	// Value tells where the value comes from, or that none is set.
	Value string `json:"value"`
}

// writeAddPlan prints what add would write, without writing it.
func (app *App) writeAddPlan(
	config project.Effective,
	name string,
	method *project.SecretGenerate,
	edit project.SecretEdit,
	options addOptions,
) error {
	plan := addPlan{
		SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment,
		Secret: name, File: edit.Path, Declaration: edit.Lines, Method: method.Method(),
		Value: "made as the declaration says, in " + config.Environment,
	}

	switch {
	case options.declareOnly:
		plan.Value = "none: --declare-only"
	case options.fromEnv != "":
		plan.Value = "copied from " + options.fromEnv + " to " + config.Environment
	}

	return app.write(plan, func(out io.Writer) error {
		text := newReport(out)
		text.line("# Configuration", plan.ConfigPath)
		text.line("# Environment", plan.Environment)
		text.line("# Secret", plan.Secret)
		text.line("# Add to", plan.File)
		text.line("# Value", plan.Value)

		if err := text.flush(); err != nil {
			return err
		}

		_, err := io.WriteString(out, plan.Declaration)

		return err
	})
}
