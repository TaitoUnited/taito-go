package cli

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// composeSecretsCommand copies the secrets of compose.secrets to the
// server of the environment.
func (app *App) composeSecretsCommand() *cobra.Command {
	return app.command(spec{
		use:    "copy-secrets",
		short:  "Copy the secrets of an environment to its Compose server",
		args:   cobra.NoArgs,
		plan:   true,
		remote: true,
		long: "Copy-secrets reads each secret of compose.secrets from its store and writes it to\n" +
			"compose.secrets.directory on the server of compose.host, over one SSH connection, as a file named\n" +
			"after the secret, readable by the SSH user only, or also by compose.secrets.group. It removes the\n" +
			"files of secrets that it copied before and that are no longer configured. The values go to ssh on\n" +
			"its stdin: they never appear in arguments, plans or --verbose output. A compose up step of\n" +
			"'" + rootName + " deploy' copies the secrets too, before it starts the containers; run this command to\n" +
			"change a secret without deploying, and then '" + rootName + " compose restart --env ENV' for the\n" +
			"containers to read it.",
		example: examples(
			rootName+" compose copy-secrets --env prod",
			"# List the secrets and the files on the server without reading them",
			rootName+" compose copy-secrets --env prod --plan",
		),
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			if err := composeEnvironment(cmd, config); err != nil {
				return err
			}

			if config.Compose == nil || config.Compose.Secrets == nil {
				return fmt.Errorf(
					"configure environments.%s.compose.secrets in %s to copy secrets to the server",
					config.Environment,
					config.Path,
				)
			}

			commands, inputs, err := ops.ComposeSecrets(config)

			if err != nil {
				return err
			}

			if app.plan {
				plan := newProcessPlan(config, toolsImageChoice{}, commands)
				plan.Secrets = planSecrets(inputs, 0)

				return app.writePlan(plan)
			}

			return process.RunEach(
				cmd.Context(),
				app.Runner,
				commands,
				app.streams(),
				func(index int, command *process.Command) error {
					return app.secretInput(cmd.Context(), config, inputs, index, command)
				},
			)
		},
	})
}

// secretInput gives command the values of the secrets that inputs list
// for index, if any, on its stdin, as compose.SecretStream. The values are
// read just before the command runs, and never reach its arguments or a
// trace.
func (app *App) secretInput(
	ctx context.Context,
	config project.Effective,
	inputs map[int][]ops.SecretInput,
	index int,
	command *process.Command,
) error {
	secrets, found := inputs[index]

	if !found {
		return nil
	}

	values := make([][]byte, 0, len(secrets))

	for _, input := range secrets {
		value, err := app.providers().ReadSecret(ctx, config, input.Name)

		if err != nil {
			return fmt.Errorf("read secret %q for %s: %w", input.Name, input.Path, err)
		}

		values = append(values, value)
	}

	command.Stdin = bytes.NewReader(compose.SecretStream(values))
	*command = command.WithSecretValues(values...)

	return nil
}

// planSecret is a secret that a plan copies to a server: its name and the
// file that it goes to, never its value.
type planSecret struct {
	Name string `json:"name"`
	Path string `json:"path"`
	// Step is the index of the step that writes it, from 0.
	Step int `json:"step"`
}

// planSecrets lists inputs for a plan whose steps start at offset.
func planSecrets(inputs map[int][]ops.SecretInput, offset int) []planSecret {
	var secrets []planSecret

	for _, index := range slices.Sorted(maps.Keys(inputs)) {
		for _, input := range inputs[index] {
			secrets = append(
				secrets,
				planSecret{Name: input.Name, Path: input.Path, Step: offset + index},
			)
		}
	}

	return secrets
}
