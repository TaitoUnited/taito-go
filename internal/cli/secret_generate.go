package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/prompt"
	"github.com/TaitoUnited/taito-go/internal/secret/generate"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// generateOptions are the options of secret generate.
type generateOptions struct {
	kind              string
	length            int
	replace, all, yes bool
}

// secretMethod is a selected secret and how its value is made.
type secretMethod struct {
	alias    string
	generate *project.SecretGenerate
	ref      project.Secret
}

// generateSecrets stores new values of the secrets with the given aliases,
// or with --all of every secret with a generate setting. It never prints a
// value.
func (app *App) generateSecrets(
	cmd *cobra.Command,
	aliases []string,
	options generateOptions,
) error {
	flags := cmd.Flags()
	override := flags.Changed("type") || flags.Changed("length")

	switch {
	case options.all && len(aliases) > 0:
		return usageErrorf(cmd, "name the secrets to generate, or pass --all, not both")
	case !options.all && len(aliases) == 0:
		return usageErrorf(
			cmd,
			"name the secrets to generate, or pass --all for every secret with a generate setting",
		)
	case options.all && override:
		return usageErrorf(
			cmd,
			"--type and --length apply to the secrets that you name; set generate of each secret in taito.yaml for --all",
		)
	}

	var forced *project.SecretGenerate

	if override {
		forced = &project.SecretGenerate{Type: options.kind}

		if flags.Changed("length") {
			if options.length < 1 {
				return usageErrorf(cmd, "--length %d: give a length of at least 1", options.length)
			}

			forced.Length = options.length
		}

		if err := checkMethod(forced); err != nil {
			if !slices.Contains([]string{"string", "words", "uuid", "manual"}, options.kind) {
				return usageErrorf(cmd, "--type %s: %v", options.kind, err)
			}

			return usageErrorf(cmd, "--length %d: %v", options.length, err)
		}
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	selected, err := selectSecrets(config, aliases, options.all, forced)

	if err != nil {
		return err
	}

	if options.all && options.replace {
		if selected, err = app.unsharedSecrets(selected); err != nil {
			return err
		}
	}

	if app.plan {
		return app.writeSecretListPlan(config, "generate", selected, options.replace)
	}

	return app.storeGenerated(cmd, config, selected, options)
}

// unsharedSecrets leaves out of selected the secrets that another
// environment has in the same store, such as those of dev that a pattern
// environment extending dev uses, and names them on stderr: --all
// --replace replaces only the values of the environment itself. A secret
// that is named is replaced, shared or not.
func (app *App) unsharedSecrets(selected []secretMethod) ([]secretMethod, error) {
	var kept []secretMethod

	for _, item := range selected {
		if item.ref.SharedWith == "" {
			kept = append(kept, item)
			continue
		}

		note := fmt.Sprintf(
			"Kept secret %q, which %s has in the same store; name it to replace its value there too.",
			item.alias,
			item.ref.SharedWith,
		)

		if err := ui.Write(app.Stderr, ui.Text(note)); err != nil {
			return nil, err
		}
	}

	return kept, nil
}

// checkMethod checks the options of generate, without making a value.
func checkMethod(method *project.SecretGenerate) error {
	if method.Manual() {
		if method.Length < 0 || method.Length > 4096 {
			return errors.New("specify a minimum length from 1 to 4096")
		}

		return nil
	}

	return generate.Check(method.Type, randomSize(method))
}

// randomSize is the length argument of generate.Random for method.
func randomSize(method *project.SecretGenerate) []string {
	if method.Length == 0 {
		return nil
	}

	return []string{strconv.Itoa(method.Length)}
}

// selectSecrets returns the secrets to generate in alias order, with their
// methods: forced, or the generate setting of the secret, or a string of 40
// characters. With all, the secrets with a generate setting.
func selectSecrets(
	config project.Effective,
	aliases []string,
	all bool,
	forced *project.SecretGenerate,
) ([]secretMethod, error) {
	if all {
		aliases = nil

		for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
			if config.Secrets[alias].Generate != nil {
				aliases = append(aliases, alias)
			}
		}

		if len(aliases) == 0 {
			return nil, fmt.Errorf(
				"no secret of %s has a generate setting; add generate to the secrets, or name them",
				config.Path,
			)
		}
	}

	var selected []secretMethod

	for _, alias := range slices.Compact(slices.Sorted(slices.Values(aliases))) {
		if err := ops.CheckSecretFor(config, alias, "write it"); err != nil {
			return nil, err
		}

		ref := config.Secrets[alias]
		method := ref.Generate

		if forced != nil {
			method = forced
		}

		if method != nil && !method.Manual() {
			if err := checkMethod(method); err != nil {
				return nil, fmt.Errorf("secret %q: generate: %w", alias, err)
			}
		}

		selected = append(selected, secretMethod{alias: alias, generate: method, ref: ref})
	}

	return selected, nil
}

// storeGenerated generates or asks for the values and stores them. Without
// replace, the secrets that have a value are left alone with --all, and
// fail the command when named. Every value is made before the first is
// stored, so that a cancelled prompt stores nothing.
func (app *App) storeGenerated(
	cmd *cobra.Command,
	config project.Effective,
	selected []secretMethod,
	options generateOptions,
) error {
	ctx := cmd.Context()
	providers := app.providers()

	var missing, existing []secretMethod

	for _, item := range selected {
		_, found, err := providers.FindSecret(ctx, config, item.alias)

		if err != nil {
			return err
		}

		if found {
			existing = append(existing, item)
		} else {
			missing = append(missing, item)
		}
	}

	targets := missing

	switch {
	case options.replace:
		targets = selected
	case options.all:
		for _, item := range existing {
			if err := ui.Write(
				app.Stderr,
				ui.Text(fmt.Sprintf("Kept secret %q, which has a value.", item.alias)),
			); err != nil {
				return err
			}
		}
	case len(existing) == 1:
		return fmt.Errorf(
			"secret %q has a value; pass --replace to store a new one",
			existing[0].alias,
		)
	case len(existing) > 1:
		return fmt.Errorf(
			"secrets %s have values; pass --replace to store new ones",
			quotedAliases(existing),
		)
	}

	if len(targets) == 0 {
		return ui.Write(
			app.Stderr,
			ui.Text("Every selected secret has a value; nothing to generate."),
		)
	}

	// Replacing a value outside local is confirmed: what reads the old one
	// stops working until it is restarted or redeployed.
	if options.replace && len(existing) > 0 && !options.yes &&
		config.Environment != project.LocalEnvironment {
		change := fmt.Sprintf(
			"replace the values of secrets %s in %s",
			quotedAliases(existing),
			config.Environment,
		)

		if len(existing) == 1 {
			change = fmt.Sprintf(
				"replace the value of secret %q in %s",
				existing[0].alias,
				config.Environment,
			)
		}

		if err := app.confirmChange(cmd, change); err != nil {
			return err
		}
	}

	values := make([][]byte, len(targets))

	for i, item := range targets {
		value, err := app.secretValue(ctx, item)

		if err != nil {
			return err
		}

		values[i] = value
	}

	for i, item := range targets {
		if err := providers.WriteSecret(ctx, config, item.alias, values[i], true); err != nil {
			return err
		}

		if err := ui.Write(
			app.Stderr,
			ui.Text(fmt.Sprintf("Stored a new value of secret %q.", item.alias)),
		); err != nil {
			return err
		}
	}

	return nil
}

// quotedAliases lists the aliases of items, quoted and comma-separated.
func quotedAliases(items []secretMethod) string {
	quoted := make([]string, len(items))

	for i, item := range items {
		quoted[i] = strconv.Quote(item.alias)
	}

	return strings.Join(quoted, ", ")
}

// secretValue makes the value of a secret: random by its method, or asked
// on the terminal for a manual one.
func (app *App) secretValue(ctx context.Context, item secretMethod) ([]byte, error) {
	method := item.generate

	if method == nil {
		method = &project.SecretGenerate{Type: "string"}
	}

	if !method.Manual() {
		value, err := generate.Random(method.Type, randomSize(method))

		return []byte(value), err
	}

	if !stdinIsTerminal(app.Stdin) || ciMode() {
		return nil, fmt.Errorf(
			"secret %q is typed by hand (generate type manual), which needs a terminal; "+
				"run the command in a terminal, or store the value with '"+rootName+" secret write %s'",
			item.alias,
			item.alias,
		)
	}

	minimum := method.ManualLength()

	for attempt := 1; ; attempt++ {
		question := ui.Question{
			Text: fmt.Sprintf("Value of secret %q (at least %d characters):", item.alias, minimum),
		}

		if err := ui.Write(app.Stderr, question); err != nil {
			return nil, err
		}

		value, err := readHidden(ctx, app.Stdin)

		if err != nil {
			return nil, fmt.Errorf("read the value of secret %q: %w", item.alias, err)
		}

		_, _ = fmt.Fprintln(app.Stderr)

		if err := ui.Write(app.Stderr, ui.Question{Text: "The same value again:"}); err != nil {
			return nil, err
		}

		again, err := readHidden(ctx, app.Stdin)

		if err != nil {
			return nil, fmt.Errorf("read the value of secret %q: %w", item.alias, err)
		}

		_, _ = fmt.Fprintln(app.Stderr)

		problem := ""

		switch {
		case value != again:
			problem = "The values differ."
		case utf8.RuneCountInString(value) < minimum:
			problem = fmt.Sprintf("The value has fewer than %d characters.", minimum)
		default:
			return []byte(value), nil
		}

		if attempt == 3 {
			return nil, fmt.Errorf(
				"no value for secret %q: %s",
				item.alias,
				strings.ToLower(strings.TrimSuffix(problem, ".")),
			)
		}

		if err := ui.Write(
			app.Stderr,
			ui.Note(ui.Warn, notePrefix, problem+" Try again."),
		); err != nil {
			return nil, err
		}
	}
}

// readHidden reads a line without echo from a terminal on in; tests
// replace it.
var readHidden = func(ctx context.Context, in io.Reader) (string, error) {
	if file, ok := in.(*os.File); ok {
		return prompt.ReadHidden(ctx, int(file.Fd()))
	}

	return prompt.ReadLineContext(ctx, in)
}

// secretListPlan is the plan of a command on several secrets, such as
// secret generate: their names, stores and methods, never values.
type secretListPlan struct {
	SchemaVersion int              `json:"schemaVersion"`
	ConfigPath    string           `json:"configPath"`
	Environment   string           `json:"environment,omitempty"`
	Operation     string           `json:"operation"`
	Replace       bool             `json:"replace,omitempty"`
	Secrets       []secretPlanItem `json:"secrets"`
}

// secretPlanItem is one secret of a secretListPlan.
type secretPlanItem struct {
	Secret string `json:"secret"`
	Store  string `json:"store"`
	// File is the file of a secret in a file.
	File string `json:"file,omitempty"`
	// Method is how generate makes the value.
	Method string `json:"method,omitempty"`
}

// writeSecretListPlan prints the plan of operation on the secrets: generate,
// which stores new values unless replace leaves the ones with a value, or
// delete.
func (app *App) writeSecretListPlan(
	config project.Effective,
	operation string,
	selected []secretMethod,
	replace bool,
) error {
	plan := secretListPlan{
		SchemaVersion: 1,
		ConfigPath:    config.Path,
		Environment:   config.Environment,
		Operation:     operation,
		Replace:       replace,
	}

	for _, item := range selected {
		entry := secretPlanItem{Secret: item.alias, Store: item.ref.Store()}

		if path, file, err := ops.SecretFile(config, item.alias); err != nil {
			return err
		} else if file {
			entry.File = path
		}

		if operation == "generate" {
			entry.Method = item.generate.Method()
		}

		plan.Secrets = append(plan.Secrets, entry)
	}

	return app.write(plan, func(out io.Writer) error {
		text := newReport(out)
		text.line("# Configuration", plan.ConfigPath)
		text.line("# Environment", plan.Environment)

		switch {
		case operation == "delete":
			text.line("# Delete", "the values of these secrets, from their stores")
		case replace:
			text.line("# Generate", "new values of these secrets, replacing the ones they have")
		default:
			text.line(
				"# Generate",
				"values of these secrets that have none; the others are left alone",
			)
		}

		if err := text.flush(); err != nil {
			return err
		}

		table := &ui.Table{Indent: "  ", Tones: []ui.Tone{ui.Accent}}

		for _, entry := range plan.Secrets {
			store := entry.Store

			if entry.File != "" {
				store = "file " + entry.File
			}

			if entry.Method != "" {
				table.Row(entry.Secret, entry.Method, store)
			} else {
				table.Row(entry.Secret, store)
			}
		}

		return ui.Write(out, table)
	})
}
