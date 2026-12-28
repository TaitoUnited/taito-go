package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// deleteOptions are the options of secret remove.
type deleteOptions struct {
	all, yes bool
}

// deleteSecrets deletes the secrets with the given aliases, or with --all
// every secret of the environment that no other environment shares, from
// their stores.
func (app *App) deleteSecrets(cmd *cobra.Command, aliases []string, options deleteOptions) error {
	switch {
	case options.all && len(aliases) > 0:
		return usageErrorf(cmd, "name the secrets to delete, or pass --all, not both")
	case !options.all && len(aliases) == 0:
		return usageErrorf(
			cmd,
			"name the secrets to delete, or pass --all for every secret of the environment",
		)
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	var selected []secretMethod

	if options.all {
		selected, err = app.environmentSecrets(config)
	} else {
		selected, err = namedSecrets(config, aliases)
	}

	if err != nil {
		return err
	}

	if app.plan {
		return app.writeSecretListPlan(config, "delete", selected, false)
	}

	if len(selected) == 0 {
		return ui.Write(app.Stderr, ui.Text("No secret to delete."))
	}

	if !options.yes {
		change := fmt.Sprintf(
			"delete secrets %s of %s from their stores",
			quotedAliases(selected),
			config.Environment,
		)

		if len(selected) == 1 {
			change = fmt.Sprintf(
				"delete secret %q of %s from %s",
				selected[0].alias,
				config.Environment,
				selected[0].ref.Store(),
			)
		}

		if err := app.confirmChange(cmd, change); err != nil {
			return err
		}
	}

	return app.removeSecrets(cmd.Context(), config, selected)
}

// namedSecrets returns the secrets that names stand for, in alias order.
func namedSecrets(config project.Effective, names []string) ([]secretMethod, error) {
	aliases, err := ops.SecretNames(config, names)

	if err != nil {
		return nil, err
	}

	var selected []secretMethod

	for _, alias := range aliases {
		if err := ops.CheckSecretFor(config, alias, "delete it"); err != nil {
			return nil, err
		}

		selected = append(selected, secretMethod{alias: alias, ref: config.Secrets[alias]})
	}

	return selected, nil
}

// environmentSecrets returns the secrets of the environment of config in
// alias order, except those that another environment has in the same
// store and those of another Kubernetes namespace, which Taito only reads;
// it names them on stderr.
func (app *App) environmentSecrets(config project.Effective) ([]secretMethod, error) {
	var selected []secretMethod

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		ref := config.Secrets[alias]
		note := ""

		switch namespace := ops.ReadOnlyNamespace(config, ref); {
		case ref.SharedWith != "":
			note = fmt.Sprintf(
				"Kept secret %q, which %s has in the same store.",
				alias,
				ref.SharedWith,
			)
		case namespace != "":
			note = fmt.Sprintf(
				"Kept secret %q, which Taito only reads in Kubernetes namespace %q.",
				alias,
				namespace,
			)
		}

		if note != "" {
			if err := ui.Write(app.Stderr, ui.Text(note)); err != nil {
				return nil, err
			}

			continue
		}

		if err := ops.CheckSecretFor(config, alias, "delete it"); err != nil {
			return nil, err
		}

		selected = append(selected, secretMethod{alias: alias, ref: ref})
	}

	return selected, nil
}

// removeSecrets deletes the selected secrets from their stores.
func (app *App) removeSecrets(
	ctx context.Context,
	config project.Effective,
	selected []secretMethod,
) error {
	providers := app.providers()

	for _, item := range selected {
		if err := providers.DeleteSecret(ctx, config, item.alias); err != nil {
			return err
		}

		if err := ui.Write(
			app.Stderr,
			ui.Text(fmt.Sprintf("Deleted secret %q.", item.alias)),
		); err != nil {
			return err
		}
	}

	return nil
}

// secretDeleteSteps returns the provider commands that delete the selected
// secrets, for a plan. A secret in a file has none.
func (app *App) secretDeleteSteps(
	config project.Effective,
	selected []secretMethod,
) ([]process.Command, error) {
	var steps []process.Command

	for _, item := range selected {
		command, ok, err := app.providers().DeleteSecretCommand(config, item.alias)

		if err != nil {
			return nil, err
		}

		if ok {
			steps = append(steps, command)
		}
	}

	return steps, nil
}
