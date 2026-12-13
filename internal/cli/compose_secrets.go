package cli

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// composeSecretsCommand copies the secrets of compose.secrets to the
// server of the environment.
func (app *App) composeSecretsCommand() *cobra.Command {
	return app.command(spec{
		use: "copy-secrets", short: "Copy the secrets of an environment to its Compose server", args: cobra.NoArgs,
		plan: true, remote: true,
		long: "Copy-secrets reads each secret of compose.secrets from its store and writes it to\n" +
			"compose.secrets.directory on the server of compose.host, over SSH, as a file named after the\n" +
			"secret, readable by the SSH user only. It removes the files of secrets that it copied before and\n" +
			"that are no longer configured. The values go to ssh on its stdin: they never appear in arguments,\n" +
			"plans or --verbose output. A compose up step of 'taito deploy' copies the secrets too, before it\n" +
			"starts the containers; run this command to change a secret without deploying, and then 'taito\n" +
			"compose restart --env ENV' for the containers to read it.",
		example: examples(
			"taito compose copy-secrets --env prod",
			"# List the secrets and the files on the server without reading them",
			"taito compose copy-secrets --env prod --plan",
		),
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			if err := composeEnvironment(cmd, config); err != nil {
				return err
			}

			if config.Compose == nil || config.Compose.Secrets == nil {
				return fmt.Errorf("configure environments.%s.compose.secrets in %s to copy secrets to the server", config.Environment, config.Path)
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

			return process.RunEach(cmd.Context(), app.Runner, commands, app.streams(), func(index int, command *process.Command) error {
				return app.secretInput(cmd.Context(), config, inputs, index, command)
			})
		},
	})
}

// secretInput gives command the value of the secret that inputs list for
// index, if any, on its stdin. The value is read just before the command
// runs, and never reaches its arguments or a trace.
func (app *App) secretInput(ctx context.Context, config project.Effective, inputs map[int]ops.SecretInput, index int, command *process.Command) error {
	input, found := inputs[index]

	if !found {
		return nil
	}

	value, err := app.providers().ReadSecret(ctx, config, input.Name)

	if err != nil {
		return fmt.Errorf("read secret %q for %s: %w", input.Name, input.Path, err)
	}

	command.Stdin = bytes.NewReader(value)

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
func planSecrets(inputs map[int]ops.SecretInput, offset int) []planSecret {
	var secrets []planSecret

	for _, index := range slices.Sorted(maps.Keys(inputs)) {
		secrets = append(secrets, planSecret{Name: inputs[index].Name, Path: inputs[index].Path, Step: offset + index})
	}

	return secrets
}
