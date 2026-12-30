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
	// fromFile is the file that holds the value of a file secret, or the
	// users of an htpasswd secret; "-" is stdin.
	fromFile string
	// fromEnv is the environment whose values of the secrets are copied,
	// instead of making new ones.
	fromEnv string
	// skipHint is added to the error of a secret that needs a person, such
	// as the option of environment apply that leaves the secrets out.
	skipHint string
	// missing tells that the caller has looked the secrets up and that
	// none of them has a value.
	missing bool
}

// generated is a new value of a secret, with the certificate signing
// request of a csrkey secret.
type generated struct {
	value []byte
	csr   []byte
}

// secretMethod is a selected secret and how its value is made.
type secretMethod struct {
	alias    string
	generate *project.SecretGenerate
	ref      project.Secret
	// unset tells that nothing says how the value is made, so that a
	// person types the one that replaces it.
	unset bool
}

// generateSecrets stores new values of the secrets that aliases name, or
// with --all of every secret with a type. It never prints a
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
			"name the secrets to generate, or pass --all for every secret with a type",
		)
	case options.all && override:
		return usageErrorf(
			cmd,
			"--type and --length apply to the secrets that you name; set generate of each secret in taito.yaml for --all",
		)
	case flags.Changed("from-file") && (options.all || len(aliases) != 1):
		return usageErrorf(cmd, "--from-file gives the value of one secret; name that secret")
	case flags.Changed("from-file") && options.fromFile == "":
		return usageErrorf(cmd, "specify the file with --from-file=PATH, or - for stdin")
	case options.fromEnv != "" && (override || flags.Changed("from-file")):
		return usageErrorf(
			cmd,
			"--from-env copies the values as they are; leave out --type, --length and --from-file",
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
			if !slices.Contains(generateTypes, options.kind) || !flags.Changed("length") {
				return usageErrorf(cmd, "--type %s: %v", options.kind, err)
			}

			return usageErrorf(cmd, "--length %d: %v", options.length, err)
		}
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	var source project.Effective

	if options.fromEnv != "" {
		if options.fromEnv == config.Environment {
			return usageErrorf(
				cmd,
				"--from-env %s is the environment of the command; name another",
				options.fromEnv,
			)
		}

		if source, err = app.resolveFor(options.fromEnv); err != nil {
			return err
		}

		// Every secret can be copied, with a type or without, except one
		// that Taito only reads.
		if options.all {
			if aliases, err = app.writableSecrets(config); err != nil {
				return err
			}
		}
	}

	selected, err := selectSecrets(
		config,
		aliases,
		options.all && options.fromEnv == "",
		forced,
	)

	if err != nil {
		return err
	}

	if options.fromEnv != "" {
		// --all --replace replaces only the values of the environment
		// itself, wherever the new ones come from.
		if options.all && options.replace {
			if selected, err = app.unsharedSecrets(selected); err != nil {
				return err
			}
		}

		if app.plan {
			plan := app.writeSecretListPlan

			return plan(config, "copy:"+options.fromEnv, selected, options.replace)
		}

		return app.storeGenerated(cmd, config, selected, options, &source)
	}

	// Nothing tells that the value of a secret without a method is random:
	// it may be a token that a person stored, which a random value would
	// destroy. So the value that replaces it is typed.
	if options.replace {
		for i := range selected {
			if selected[i].generate == nil {
				selected[i].generate = &project.SecretGenerate{Type: "manual"}
				selected[i].unset = true
			}
		}
	}

	if options.fromFile != "" {
		if method := selected[0].generate; method == nil ||
			method.Type != "file" && !method.Htpasswd() {
			return usageErrorf(
				cmd,
				"--from-file is for a secret with the type file, htpasswd or htpasswd-plain; "+
					"give secret %q one, or pass --type",
				selected[0].alias,
			)
		}
	}

	if options.all && options.replace {
		if selected, err = app.unsharedSecrets(selected); err != nil {
			return err
		}
	}

	if app.plan {
		return app.writeSecretListPlan(config, "generate", selected, options.replace)
	}

	return app.storeGenerated(cmd, config, selected, options, nil)
}

// writableSecrets returns the secrets of config that Taito can write, in
// name order, and names the others on stderr: a copy of every secret
// leaves out the ones that the environment only reads.
func (app *App) writableSecrets(config project.Effective) ([]string, error) {
	var aliases []string

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		problem := ops.CheckSecretFor(config, alias, "write it")

		if problem == nil {
			aliases = append(aliases, alias)
			continue
		}

		note := fmt.Sprintf("Left out secret %q: %v", alias, problem)

		if err := ui.Write(app.Stderr, ui.Text(note)); err != nil {
			return nil, err
		}
	}

	return aliases, nil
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

// generateTypes are the values of --type.
var generateTypes = []string{
	"string", "words", "uuid", "manual", "file", "htpasswd", "htpasswd-plain", "csrkey",
}

// checkMethod checks the options of generate, without making a value.
func checkMethod(method *project.SecretGenerate) error {
	switch {
	case method.Manual():
		if method.Length < 0 || method.Length > 4096 {
			return errors.New("specify a minimum length from 1 to 4096")
		}

		return nil
	case !method.Random() && slices.Contains(generateTypes, method.Type):
		if method.Length != 0 {
			return fmt.Errorf("the type %s takes no length", method.Type)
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
// methods: forced, or the type of the secret, or none. With
// all, the secrets with a type.
func selectSecrets(
	config project.Effective,
	aliases []string,
	all bool,
	forced *project.SecretGenerate,
) ([]secretMethod, error) {
	var err error

	if all {
		aliases = nil

		for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
			if config.Secrets[alias].Generate() != nil {
				aliases = append(aliases, alias)
			}
		}

		if len(aliases) == 0 {
			return nil, fmt.Errorf(
				"no secret of %s has a type; set type on the secrets, or name them",
				config.Path,
			)
		}
	} else if aliases, err = ops.SecretNames(config, aliases); err != nil {
		return nil, err
	}

	var selected []secretMethod

	for _, alias := range aliases {
		if err := ops.CheckSecretFor(config, alias, "write it"); err != nil {
			return nil, err
		}

		ref := config.Secrets[alias]
		method := ref.Generate()

		if forced != nil {
			method = forced
		}

		if method != nil {
			if err := checkMethod(method); err != nil {
				return nil, fmt.Errorf("secret %q: %w", alias, err)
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
	source *project.Effective,
) error {
	ctx := cmd.Context()
	providers := app.providers()

	// The caller that has checked the secrets passes the ones without a
	// value, which are not looked up again.
	existing, missing := []secretMethod(nil), selected

	if !options.missing {
		var err error

		if existing, missing, _, err = app.secretsWithValues(
			ctx,
			config,
			selected,
			"",
		); err != nil {
			return err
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
		nothing := "Every selected secret has a value; nothing to generate."

		if source != nil {
			nothing = "Every selected secret has a value; nothing to copy. " +
				"Pass --replace to copy over them."
		}

		return ui.Write(app.Stderr, ui.Text(nothing))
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

	values := make([]generated, len(targets))

	if source != nil {
		var err error

		if targets, values, err = app.copiedValues(
			ctx,
			*source,
			config,
			targets,
			options.all,
		); err != nil {
			return err
		}
	} else {
		// The secrets that need a person fail before any prompt, so that a
		// run without a terminal asks for nothing and stores nothing.
		if err := app.checkInteractive(targets, options); err != nil {
			return err
		}

		for i, item := range targets {
			value, err := app.secretValue(ctx, item, options)

			if err != nil {
				return err
			}

			values[i] = value
		}
	}

	for i, item := range targets {
		if err := providers.WriteSecret(
			ctx,
			config,
			item.alias,
			values[i].value,
			true,
		); err != nil {
			return err
		}

		stored := fmt.Sprintf("Stored a new value of secret %q.", item.alias)

		if source != nil {
			stored = fmt.Sprintf(
				"Copied secret %q from %s to %s.",
				item.alias,
				source.Environment,
				config.Environment,
			)
		}

		if err := ui.Write(app.Stderr, ui.Text(stored)); err != nil {
			return err
		}

		if err := app.writeRequest(item.alias, values[i].csr); err != nil {
			return err
		}
	}

	return nil
}

// copiedValues reads the values of targets from the environment of source.
// A secret that has no value there fails the command when it is named, and
// with all is left out with a note. Every value is read before the first
// is stored.
func (app *App) copiedValues(
	ctx context.Context,
	source, config project.Effective,
	targets []secretMethod,
	all bool,
) ([]secretMethod, []generated, error) {
	var (
		copied []secretMethod
		values []generated
	)

	for _, item := range targets {
		if _, declared := source.Secrets[item.alias]; !declared && all {
			continue
		}

		// A secret that both environments have in one place has the value
		// already: storing it again would only add a version.
		if project.SameSecret(source, config, item.alias) {
			if !all {
				return nil, nil, fmt.Errorf(
					"secret %q of %s is the same secret in the same store as that of %s; "+
						"there is nothing to copy",
					item.alias, config.Environment, source.Environment,
				)
			}

			if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
				"Left out secret %q, which %s and %s have in the same store.",
				item.alias, source.Environment, config.Environment,
			))); err != nil {
				return nil, nil, err
			}

			continue
		}

		value, found, err := app.providers().FindSecret(ctx, source, item.alias)

		switch {
		case err != nil:
			return nil, nil, fmt.Errorf("read secret %q of %s: %w", item.alias,
				source.Environment, err)
		case !found && all:
			if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
				"Left out secret %q, which has no value in %s.", item.alias, source.Environment,
			))); err != nil {
				return nil, nil, err
			}

			continue
		case !found:
			return nil, nil, fmt.Errorf("secret %q has no value in %s to copy", item.alias,
				source.Environment)
		}

		copied = append(copied, item)
		values = append(values, generated{value: value})
	}

	return copied, values, nil
}

// needsPerson tells what a secret needs that a run without a terminal
// cannot give, or "" when Taito can make its value alone.
func needsPerson(item secretMethod, options generateOptions) string {
	method := item.generate

	switch {
	case item.unset:
		return "has no type, so its new value is typed by hand"
	case method.Random():
		return ""
	case method.Manual():
		return "is typed by hand (type manual)"
	case method.Type == "csrkey":
		if method.Domain != "" {
			return ""
		}

		return "needs the domain of its certificate request (domain)"
	case options.fromFile != "":
		return ""
	case method.Type == "file":
		return "is the contents of a file (type file)"
	default:
		return "is a list of users and passwords (type " + method.Type + ")"
	}
}

// checkInteractive fails without a terminal, and in CI/CD, when a target
// needs a person, and tells how to give the value without one.
func (app *App) checkInteractive(targets []secretMethod, options generateOptions) error {
	if stdinIsTerminal(app.Stdin) && !ciMode() {
		return nil
	}

	for _, item := range targets {
		reason := needsPerson(item, options)

		if reason == "" {
			continue
		}

		fix := fmt.Sprintf("store the value with '%s secret write %s'", rootName, item.alias)

		switch {
		case item.unset:
			fix += " or a random one with --type string"
		case item.generate.Type == "file":
			fix = fmt.Sprintf(
				"give the file with '%s secret generate --from-file PATH %s'",
				rootName,
				item.alias,
			)
		case item.generate.Htpasswd():
			fix = fmt.Sprintf(
				"give the users as USER:PASSWORD lines with '%s secret generate --from-file PATH %s', or - for stdin",
				rootName,
				item.alias,
			)
		case item.generate.Type == "csrkey":
			fix = "set domain of the secret in taito.yaml"
		}

		return fmt.Errorf(
			"secret %q %s, which needs a terminal; run the command in a terminal, or %s%s",
			item.alias,
			reason,
			fix,
			options.skipHint,
		)
	}

	return nil
}

// writeRequest writes the certificate signing request of a csrkey secret
// to ALIAS.csr in the current directory, and tells what to do with it. A
// request is no secret: it holds the public key and the subject.
func (app *App) writeRequest(alias string, csr []byte) error {
	if csr == nil {
		return nil
	}

	path := alias + ".csr"

	if err := os.WriteFile(path, csr, 0o644); err != nil {
		return fmt.Errorf("write the certificate signing request of secret %q: %w", alias, err)
	}

	return ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
		"Wrote the certificate signing request of secret %q to %s; send it to the certificate authority.",
		alias,
		path,
	)))
}

// quotedAliases lists the aliases of items, quoted and comma-separated.
func quotedAliases(items []secretMethod) string {
	quoted := make([]string, len(items))

	for i, item := range items {
		quoted[i] = strconv.Quote(item.alias)
	}

	return strings.Join(quoted, ", ")
}

// secretValue makes the value of a secret: random by its method, read
// from the file of --from-file, or asked on the terminal.
func (app *App) secretValue(
	ctx context.Context,
	item secretMethod,
	options generateOptions,
) (generated, error) {
	method := item.generate

	if method == nil {
		method = &project.SecretGenerate{Type: "string"}
	}

	switch {
	case method.Random():
		value, err := generate.Random(method.Type, randomSize(method))

		return generated{value: []byte(value)}, err
	case method.Manual():
		value, err := app.typedValue(ctx, item.alias, method.ManualLength())

		return generated{value: value}, err
	case method.Type == "csrkey":
		return app.certificateKey(ctx, item.alias, method)
	}

	var (
		input []byte
		err   error
	)

	switch {
	case options.fromFile != "":
		input, err = app.readValueFile(ctx, options.fromFile)
	case method.Type == "file":
		input, err = app.askValueFile(ctx, item.alias)
	default:
		value, err := app.askUsers(ctx, item.alias, method.Type == "htpasswd-plain")

		return generated{value: value}, err
	}

	if err != nil || method.Type == "file" {
		return generated{value: input}, err
	}

	value, err := generate.Htpasswd(input, method.Type == "htpasswd-plain")

	if err != nil {
		return generated{}, fmt.Errorf("users of secret %q: %w", item.alias, err)
	}

	return generated{value: value}, nil
}

// readValueFile reads the file of --from-file, or stdin for "-".
func (app *App) readValueFile(ctx context.Context, path string) ([]byte, error) {
	if path == "-" {
		data, err := app.readPiped(ctx, app.Stdin, "--from-file PATH")

		if err != nil {
			return nil, fmt.Errorf("read secret input: %w", err)
		}

		return data, nil
	}

	data, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("read secret input: %w", err)
	}

	return data, nil
}

// askLine asks text on stderr and reads a line that is shown as typed.
func (app *App) askLine(ctx context.Context, text string) (string, error) {
	if err := ui.Write(app.Stderr, ui.Question{Text: text}); err != nil {
		return "", err
	}

	line, err := prompt.ReadLineContext(ctx, app.Stdin)

	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return "", err
	}

	return strings.TrimSpace(line), nil
}

// askHidden asks text on stderr and reads a line without echo.
func (app *App) askHidden(ctx context.Context, text string) (string, error) {
	if err := ui.Write(app.Stderr, ui.Question{Text: text}); err != nil {
		return "", err
	}

	value, err := readHidden(ctx, app.Stdin)

	_, _ = fmt.Fprintln(app.Stderr)

	return value, err
}

// askValueFile asks for the file that holds the value of a file secret,
// and reads it.
func (app *App) askValueFile(ctx context.Context, alias string) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		path, err := app.askLine(
			ctx,
			fmt.Sprintf("File with the value of secret %q, such as secret.json:", alias),
		)

		if err != nil {
			return nil, fmt.Errorf("read the file of secret %q: %w", alias, err)
		}

		data, err := os.ReadFile(path)

		if err == nil && path != "" {
			return data, nil
		}

		if attempt == 3 {
			return nil, fmt.Errorf("no file for secret %q", alias)
		}

		problem := "Name a file."

		if path != "" {
			problem = fmt.Sprintf("Cannot read %s.", path)
		}

		if err := ui.Write(
			app.Stderr,
			ui.Note(ui.Warn, notePrefix, problem+" Try again."),
		); err != nil {
			return nil, err
		}
	}
}

// askUsers asks for user names and passwords until an empty name, and
// returns them as an htpasswd file. A password is never shown.
func (app *App) askUsers(ctx context.Context, alias string, plain bool) ([]byte, error) {
	intro := fmt.Sprintf(
		"Users of secret %q. Enter an empty user name when you are done.",
		alias,
	)

	if plain {
		intro += " The passwords are stored as they are, not hashed."
	}

	if err := ui.Write(app.Stderr, ui.Text(intro)); err != nil {
		return nil, err
	}

	var (
		names []string
		lines = map[string]string{}
	)

	for failures := 0; ; {
		name, err := app.askLine(ctx, "User name:")

		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("read the users of secret %q: %w", alias, err)
		}

		if name == "" {
			break
		}

		password, err := app.askHidden(ctx, "Password:")

		if err != nil {
			return nil, fmt.Errorf("read the users of secret %q: %w", alias, err)
		}

		again, err := app.askHidden(ctx, "The same password again:")

		if err != nil {
			return nil, fmt.Errorf("read the users of secret %q: %w", alias, err)
		}

		problem := ""

		line, err := generate.HtpasswdLine(name, []byte(password), plain)

		switch {
		case password != again:
			problem = "The passwords differ."
		case password == "":
			problem = "The password is empty."
		case err != nil:
			problem = "The user was not added: " + err.Error() + "."
		}

		if problem != "" {
			if failures++; failures == 3 {
				return nil, fmt.Errorf(
					"no users for secret %q: %s",
					alias,
					strings.ToLower(strings.TrimSuffix(problem, ".")),
				)
			}

			if err := ui.Write(
				app.Stderr,
				ui.Note(ui.Warn, notePrefix, problem+" Try again."),
			); err != nil {
				return nil, err
			}

			continue
		}

		if _, listed := lines[name]; !listed {
			names = append(names, name)
		}

		lines[name] = line
	}

	if len(names) == 0 {
		return nil, fmt.Errorf("no users for secret %q", alias)
	}

	var output strings.Builder

	for _, name := range names {
		output.WriteString(lines[name] + "\n")
	}

	return []byte(output.String()), nil
}

// certificateKey makes the private key of a csrkey secret and its
// certificate signing request, for the domain and subject of the generate
// setting. Without a domain it asks for them.
func (app *App) certificateKey(
	ctx context.Context,
	alias string,
	method *project.SecretGenerate,
) (generated, error) {
	request := generate.CSR{Domain: method.Domain}
	subject := maps.Clone(method.Subject)

	if subject == nil {
		subject = map[string]string{}
	}

	if request.Domain == "" {
		domain, err := app.askLine(
			ctx,
			fmt.Sprintf("Domain name of the certificate of secret %q:", alias),
		)

		if err != nil || domain == "" {
			return generated{}, errors.Join(
				fmt.Errorf("no domain for the certificate request of secret %q", alias),
				err,
			)
		}

		request.Domain = domain

		for _, field := range []struct{ key, text string }{
			{"country", "Country code, such as FI (optional):"},
			{"province", "State or province (optional):"},
			{"locality", "City (optional):"},
			{"organization", "Organization (optional):"},
			{"organizationalUnit", "Organizational unit (optional):"},
			{"email", "Email (optional):"},
		} {
			if subject[field.key] != "" {
				continue
			}

			answer, err := app.askLine(ctx, field.text)

			if err != nil && !errors.Is(err, io.EOF) {
				return generated{}, fmt.Errorf(
					"read the certificate request of secret %q: %w",
					alias,
					err,
				)
			}

			subject[field.key] = answer
		}
	}

	for _, field := range []struct {
		key   string
		value *[]string
	}{
		{"country", &request.Subject.Country},
		{"province", &request.Subject.Province},
		{"locality", &request.Subject.Locality},
		{"organization", &request.Subject.Organization},
		{"organizationalUnit", &request.Subject.OrganizationalUnit},
	} {
		if subject[field.key] != "" {
			*field.value = []string{subject[field.key]}
		}
	}

	request.Email = subject["email"]

	key, csr, err := request.Generate()

	if err != nil {
		return generated{}, fmt.Errorf("secret %q: %w", alias, err)
	}

	return generated{value: key, csr: csr}, nil
}

// typedValue asks for the value of a secret, of at least minimum
// characters, twice and without echo.
func (app *App) typedValue(ctx context.Context, alias string, minimum int) ([]byte, error) {
	question := fmt.Sprintf("Value of secret %q:", alias)

	if minimum > 1 {
		question = fmt.Sprintf("Value of secret %q (at least %d characters):", alias, minimum)
	}

	warn := func(problem string) error {
		return ui.Write(app.Stderr, ui.Note(ui.Warn, notePrefix, problem))
	}

	return app.typedValueAsked(ctx, alias, minimum, question, "The same value again:",
		app.askHidden, warn)
}

// typedValueAsked is typedValue with its two questions, the way to ask
// them and the way to say what is wrong with an answer.
func (app *App) typedValueAsked(
	ctx context.Context,
	alias string,
	minimum int,
	question, repeat string,
	ask func(context.Context, string) (string, error),
	warn func(problem string) error,
) ([]byte, error) {
	for attempt := 1; ; attempt++ {
		value, err := ask(ctx, question)

		if err != nil {
			return nil, fmt.Errorf("read the value of secret %q: %w", alias, err)
		}

		again, err := ask(ctx, repeat)

		if err != nil {
			return nil, fmt.Errorf("read the value of secret %q: %w", alias, err)
		}

		problem := ""

		switch {
		case value != again:
			problem = "The values differ."
		case value == "":
			problem = "The value is empty."
		case utf8.RuneCountInString(value) < minimum:
			problem = fmt.Sprintf("The value has fewer than %d characters.", minimum)
		default:
			return []byte(value), nil
		}

		if attempt == 3 {
			return nil, fmt.Errorf(
				"no value for secret %q: %s",
				alias,
				strings.ToLower(strings.TrimSuffix(problem, ".")),
			)
		}

		if err := warn(problem + " Try again."); err != nil {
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
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	Operation     string `json:"operation"`
	Replace       bool   `json:"replace,omitempty"`
	// From is the environment that the values are copied from.
	From    string           `json:"from,omitempty"`
	Secrets []secretPlanItem `json:"secrets"`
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

	if from, copies := strings.CutPrefix(operation, "copy:"); copies {
		operation, plan.Operation, plan.From = "copy", "copy", from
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
		case plan.From != "" && replace:
			text.line("# Copy", "the values of these secrets from "+plan.From+
				", replacing the ones they have")
		case plan.From != "":
			text.line("# Copy", "the values of these secrets from "+plan.From+
				" where they have none; the others are left alone")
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
