package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// preparation is what environment apply does before its workflow: it
// generates the values that the secrets with a generate setting lack, and
// creates the databases with create, with their users. Destroy drops the
// databases after its workflow.
type preparation struct {
	secrets   []secretMethod
	databases []string
}

func (prepared preparation) empty() bool {
	return len(prepared.secrets) == 0 && len(prepared.databases) == 0
}

// planBefore is a step of a plan that runs before the workflow, and is
// not one command: the secrets that get a value when they have none, or a
// database that is created when it does not exist.
type planBefore struct {
	// Kind is "secrets" or "database".
	Kind        string `json:"kind"`
	Description string `json:"description"`
	// Skip is the option that leaves the step out.
	Skip string `json:"skip"`
	// Secrets are the secrets and how their values are made, never values.
	Secrets []secretPlanItem `json:"secrets,omitempty"`
	// Database is the name of the database target, Check the command that
	// tells whether the database exists, Create the commands that run
	// when it does not, and Update those that run when it does.
	// Proxy describes the proxy that the commands of a database run
	// through, when it has one.
	Database string            `json:"database,omitempty"`
	Proxy    string            `json:"proxy,omitempty"`
	Check    *process.Command  `json:"check,omitempty"`
	Create   []process.Command `json:"create,omitempty"`
	Update   []process.Command `json:"update,omitempty"`
}

// The options of environment apply that leave a part of the preparation
// out.
const (
	skipSecretsOption   = "--skip-secrets"
	skipDatabasesOption = "--skip-databases"
)

// environmentPreparation selects what apply prepares in the environment
// of config: the secrets with a generate setting, and the databases with
// create, each unless its option skips it. A remote secret or database
// that local inherits from the base settings, and so shares with another
// environment, is left out with a note.
func (app *App) environmentPreparation(
	config project.Effective,
	options workflowOptions,
) (preparation, error) {
	var prepared preparation

	inherited := func(err error, what string) (bool, error) {
		var shared ops.InheritedByLocal

		if !errors.As(err, &shared) {
			return false, err
		}

		writeNote(app.Stderr, ui.Warn, "left out %s: %v", what, err)

		return true, nil
	}

	if !options.skipSecrets {
		for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
			ref := config.Secrets[alias]

			if ref.Generate == nil {
				continue
			}

			if err := ops.CheckSecretFor(config, alias, "write it"); err != nil {
				if skipped, err := inherited(err, fmt.Sprintf("secret %q", alias)); skipped {
					continue
				} else if err != nil {
					return preparation{}, err
				}
			}

			if err := checkMethod(ref.Generate); err != nil {
				return preparation{}, fmt.Errorf("secret %q: generate: %w", alias, err)
			}

			prepared.secrets = append(
				prepared.secrets,
				secretMethod{alias: alias, generate: ref.Generate, ref: ref},
			)
		}
	}

	if !options.skipDatabases {
		for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
			if !config.Databases[alias].Created() {
				continue
			}

			if _, err := app.checkingProviders().DatabaseConnection(
				context.Background(),
				config,
				alias,
				false,
			); err != nil {
				if skipped, err := inherited(err, fmt.Sprintf("database %q", alias)); skipped {
					continue
				} else if err != nil {
					return preparation{}, err
				}
			}

			prepared.databases = append(prepared.databases, alias)
		}
	}

	return prepared, nil
}

// planPreparation describes prepared for a plan, without reading a secret
// or connecting to a database.
func (app *App) planPreparation(
	ctx context.Context,
	config project.Effective,
	prepared preparation,
) ([]planBefore, error) {
	var before []planBefore

	if len(prepared.secrets) > 0 {
		step := planBefore{
			Kind:        "secrets",
			Description: "generate the values of the secrets that have none; the others are left alone",
			Skip:        skipSecretsOption,
		}

		for _, item := range prepared.secrets {
			entry := secretPlanItem{
				Secret: item.alias,
				Store:  item.ref.Store(),
				Method: item.generate.Method(),
			}

			if path, file, err := ops.SecretFile(config, item.alias); err != nil {
				return nil, err
			} else if file {
				entry.File = path
			}

			step.Secrets = append(step.Secrets, entry)
		}

		before = append(before, step)
	}

	providers := app.providers()

	for _, alias := range prepared.databases {
		db := config.Databases[alias]
		step := planBefore{
			Kind:        "database",
			Description: fmt.Sprintf("create database %q unless it exists", db.Name),
			Skip:        skipDatabasesOption,
			Database:    alias,
			Proxy:       proxyPlan(db),
		}

		check, err := providers.DatabaseLifecycle(ctx, config, alias, "exists", false)

		if err != nil {
			return nil, err
		}

		step.Check = &check[0]

		if step.Create, err = providers.DatabaseLifecycle(
			ctx,
			config,
			alias,
			"create",
			false,
		); err != nil {
			return nil, err
		}

		if db.Roles.Manager.Managed() {
			step.Description += ", and create or update its users"

			if step.Update, err = providers.DatabaseLifecycle(
				ctx,
				config,
				alias,
				"users",
				false,
			); err != nil {
				return nil, err
			}
		}

		before = append(before, step)
	}

	return before, nil
}

// prepareEnvironment does what prepared selects, before the workflow of
// environment apply: first the secrets, whose values the databases may
// need for the passwords of their users, then the databases. Both ask
// for confirmation in a terminal, unless --yes is given, and only when
// there is something to generate or create; elsewhere they go on, as
// apply does. A dry run changes nothing and tells what would happen.
func (app *App) prepareEnvironment(
	cmd *cobra.Command,
	config project.Effective,
	prepared preparation,
	options workflowOptions,
) error {
	ctx := cmd.Context()
	asks := !options.yes && stdinIsTerminal(app.Stdin) && !ciMode()
	say := func(tone ui.Tone, format string, args ...any) error {
		return ui.Write(app.Stderr, ui.Status{Tone: tone, Text: fmt.Sprintf(format, args...)})
	}

	if len(prepared.secrets) > 0 {
		_, missing, announced, err := app.secretsWithValues(
			ctx,
			config,
			prepared.secrets,
			" (leave out with "+skipSecretsOption+")",
		)

		if err != nil {
			return err
		}

		switch {
		case len(missing) == 0:
			if announced {
				text := fmt.Sprintf("All %d secrets have a value.", len(prepared.secrets))

				if len(prepared.secrets) == 1 {
					text = "The secret has a value."
				}

				if err := say(ui.Good, "%s", text); err != nil {
					return err
				}
			}
		case options.dryRun:
			if err := say(ui.Warn, "Dry run: would generate the values of %s, which have none.",
				secretsNoun(missing)); err != nil {
				return err
			}
		default:
			if asks {
				if err := app.confirmChange(cmd, fmt.Sprintf(
					"generate the values of %s of %s, which have none",
					secretsNoun(missing),
					config.Environment,
				)); err != nil {
					return err
				}
			}

			if err := app.storeGenerated(cmd, config, missing, generateOptions{
				skipHint: ", or pass " + skipSecretsOption + " to apply without generating secrets",
			}, nil); err != nil {
				return err
			}
		}
	}

	for _, alias := range prepared.databases {
		db := config.Databases[alias]
		managed := db.Roles.Manager.Managed()

		if options.dryRun {
			users := ""

			if managed {
				users = ", and create or update its users"
			}

			if err := say(ui.Warn, "Dry run: would create database %q unless it exists%s.",
				db.Name, users); err != nil {
				return err
			}

			continue
		}

		// One proxy serves the check and what follows it.
		err := app.throughProxy(ctx, config, alias, func(ctx context.Context) error {
			exists, err := app.databaseExists(ctx, config, alias)

			if err != nil {
				return fmt.Errorf(
					"check whether database %q exists: %w; pass %s to apply without creating databases",
					db.Name,
					err,
					skipDatabasesOption,
				)
			}

			operation, done := "create", fmt.Sprintf("Created database %q.", db.Name)

			switch {
			case exists && !managed:
				return nil
			case exists:
				operation, done = "users", fmt.Sprintf(
					"Database %q exists; created or updated its users.", db.Name)
			case asks:
				host, port := db.ClientEndpoint()

				if err := app.confirmChange(cmd, fmt.Sprintf(
					"create database %q at %s (%s)",
					db.Name,
					net.JoinHostPort(host, strconv.Itoa(port)),
					config.Environment,
				)); err != nil {
					return err
				}
			}

			if err := app.databaseLifecycle(ctx, config, alias, operation); err != nil {
				return err
			}

			return say(ui.Good, "%s", done)
		})

		if err != nil {
			return err
		}
	}

	return nil
}

// secretsNoun names the secrets of items, such as `secret "a"` or
// `secrets "a", "b"`.
func secretsNoun(items []secretMethod) string {
	if len(items) == 1 {
		return fmt.Sprintf("secret %q", items[0].alias)
	}

	return "secrets " + quotedAliases(items)
}

// databaseExists asks the server of the database with the given alias
// whether the database exists, through its proxy.
func (app *App) databaseExists(
	ctx context.Context,
	config project.Effective,
	alias string,
) (bool, error) {
	steps, err := app.providers().DatabaseLifecycle(ctx, config, alias, "exists", true)

	if err != nil {
		return false, err
	}

	var exists bool

	err = app.throughProxy(ctx, config, alias, func(ctx context.Context) error {
		output, err := process.Use(app.Runner).Output(ctx, steps[0], nil)
		exists = strings.TrimSpace(string(output)) == "1"

		return err
	})

	return exists, err
}

// databaseLifecycle runs a lifecycle operation, such as create, on the
// database with the given alias, through its proxy.
func (app *App) databaseLifecycle(
	ctx context.Context,
	config project.Effective,
	alias, operation string,
) error {
	steps, err := app.providers().DatabaseLifecycle(ctx, config, alias, operation, true)

	if err != nil {
		return err
	}

	return app.throughProxy(ctx, config, alias, func(ctx context.Context) error {
		return process.RunAll(ctx, app.Runner, steps, app.streams())
	})
}

// droppedDatabases returns the databases that environment destroy
// --databases drops: those with create that no other environment
// reaches. It names the ones that it keeps on stderr.
func (app *App) droppedDatabases(config project.Effective) ([]string, error) {
	var dropped []string

	for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
		db := config.Databases[alias]

		switch {
		case !db.Created():
			continue
		case db.SharedWith != "":
			if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
				"Kept database %q, which %s reaches too.", db.Name, db.SharedWith,
			))); err != nil {
				return nil, err
			}

			continue
		}

		if _, err := app.checkingProviders().DatabaseConnection(
			context.Background(),
			config,
			alias,
			false,
		); err != nil {
			return nil, err
		}

		dropped = append(dropped, alias)
	}

	return dropped, nil
}

// noteKeptUsers names on stderr the dropped databases whose managed users
// environment destroy --database-users keeps: those that the settings of
// another environment name on the same server, such as a pull request
// environment with a database of its own and the users of dev.
func (app *App) noteKeptUsers(config project.Effective, dropped []string) error {
	for _, alias := range dropped {
		db := config.Databases[alias]

		if !db.Roles.Manager.Managed() || db.UsersSharedWith == "" {
			continue
		}

		if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
			"Kept the users of database %q: %s has them too.", db.Name, db.UsersSharedWith,
		))); err != nil {
			return err
		}
	}

	return nil
}

// dropSteps returns the commands that drop the databases, and with users
// their managed users, for a plan or, with credentials, to run.
func (app *App) dropSteps(
	ctx context.Context,
	config project.Effective,
	alias string,
	users, credentials bool,
) ([]process.Command, error) {
	providers := app.providers()
	steps, err := providers.DatabaseLifecycle(ctx, config, alias, "drop", credentials)

	db := config.Databases[alias]

	// The users that another environment names on the same server stay:
	// see noteKeptUsers.
	if err != nil || !users || !db.Roles.Manager.Managed() || db.UsersSharedWith != "" {
		return steps, err
	}

	more, err := providers.DatabaseLifecycle(ctx, config, alias, "drop-users", credentials)

	return append(steps, more...), err
}

// dropDatabases drops the databases, and with users their managed users.
func (app *App) dropDatabases(
	ctx context.Context,
	config project.Effective,
	aliases []string,
	users bool,
) error {
	for _, alias := range aliases {
		steps, err := app.dropSteps(ctx, config, alias, users, true)

		if err != nil {
			return err
		}

		if err := app.throughProxy(
			destructive(ctx),
			config,
			alias,
			func(ctx context.Context) error {
				return process.RunAll(ctx, app.Runner, steps, app.streams())
			},
		); err != nil {
			return err
		}

		if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
			"Dropped database %q.", config.Databases[alias].Name,
		))); err != nil {
			return err
		}
	}

	return nil
}

// quotedNames lists the names of the databases with the given aliases,
// quoted and comma-separated.
func quotedNames(config project.Effective, aliases []string) string {
	names := make([]string, len(aliases))

	for i, alias := range aliases {
		names[i] = strconv.Quote(config.Databases[alias].Name)
	}

	return strings.Join(names, ", ")
}
