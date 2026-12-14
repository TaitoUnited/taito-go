package cli

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// composePrepare runs the checks of preflights before commands, the
// commands of a compose command or workflow, and prepares what they need.
// For each server whose first call among commands is a docker call, it
// checks once that ssh reaches the server without asking: Docker starts ssh
// without BatchMode for each call, which could ask again and again. It
// then interpolates the Compose files of the actions that create
// containers, and refuses variables that are not set on a server, where
// Compose would start the containers with blank values; in local it warns.
// Last, for compose.registry it reads the password secret and writes the
// Docker configuration that the docker calls to the server get as
// DOCKER_CONFIG. The returned prepare adds it to those calls, and cleanup
// removes it; call cleanup when the commands are done.
func (app *App) composePrepare(
	ctx context.Context,
	config project.Effective,
	commands []process.Command,
	preflights []ops.ComposePreflight,
) (func(index int, command *process.Command) error, func(), error) {
	cleanup := func() {}
	checked := map[string]bool{}

	for _, preflight := range preflights {
		if host := preflight.Host; host != nil && !checked[host.URL] {
			checked[host.URL] = true

			if firstCallIsDocker(commands, *host) {
				if err := app.checkComposeSSH(ctx, *host); err != nil {
					return nil, cleanup, err
				}
			}
		}
	}

	for _, preflight := range preflights {
		if preflight.Check == nil {
			continue
		}

		if err := app.checkComposeVariables(ctx, *preflight.Check, preflight.Host); err != nil {
			return nil, cleanup, err
		}
	}

	hosts := map[string]string{}

	for _, preflight := range preflights {
		if preflight.Registry == nil || preflight.Host == nil || hosts[preflight.Host.URL] != "" {
			continue
		}

		password, err := app.providers().ReadSecret(ctx, config, preflight.Registry.PasswordSecret)

		if err != nil {
			return nil, cleanup, fmt.Errorf(
				"read secret %q for compose.registry: %w",
				preflight.Registry.PasswordSecret,
				err,
			)
		}

		directory, remove, err := compose.DockerConfig(compose.Registry{
			Server:   preflight.Registry.Server,
			Username: preflight.Registry.Username,
			Password: password,
		})

		if err != nil {
			return nil, cleanup, err
		}

		previous := cleanup
		cleanup = func() { remove(); previous() }
		hosts[preflight.Host.URL] = directory
	}

	prepare := func(_ int, command *process.Command) error {
		if directory := hosts[dockerHostOf(*command)]; directory != "" {
			command.Environment = append(
				slices.Clip(command.Environment),
				"DOCKER_CONFIG="+directory,
			)
		}

		return nil
	}

	return prepare, cleanup, nil
}

// dockerHostOf returns the --host of a docker call, or "".
func dockerHostOf(command process.Command) string {
	if len(command.Arguments) > 2 && command.Arguments[0] == "docker" &&
		command.Arguments[1] == "--host" {
		return command.Arguments[2]
	}

	return ""
}

// firstCallIsDocker reports whether the first of commands that reaches
// host is a docker call, rather than an ssh of Taito, which runs with
// BatchMode and fails by itself instead of asking.
func firstCallIsDocker(commands []process.Command, host compose.Host) bool {
	for _, command := range commands {
		if dockerHostOf(command) == host.URL {
			return true
		}

		if len(command.Arguments) > 0 && command.Arguments[0] == "ssh" &&
			slices.Contains(command.Arguments, host.Destination) {
			return false
		}
	}

	return false
}

// checkComposeSSH runs the ssh check of host.
func (app *App) checkComposeSSH(ctx context.Context, host compose.Host) error {
	if _, err := process.Use(app.Runner).Output(ctx, host.Check(), nil); err != nil {
		reason := strings.TrimSpace(process.Stderr(err))

		if reason == "" {
			reason = err.Error()
		}

		return fmt.Errorf(
			"ssh cannot reach the Docker server %s without asking for anything, which the docker calls need: %s; "+
				"add your key to ssh-agent with ssh-add, connect once with ssh to accept the host key, "+
				"and check that the SSH user may run docker there",
			host.URL,
			reason,
		)
	}

	return nil
}

// checkComposeVariables interpolates the Compose files with check, and
// refuses variables that are not set when host is a server, or warns
// about them on this computer.
func (app *App) checkComposeVariables(
	ctx context.Context,
	check process.Command,
	host *compose.Host,
) error {
	var stderr bytes.Buffer

	if _, err := process.Use(app.Runner).Output(ctx, check, &stderr); err != nil {
		return fmt.Errorf("docker compose config: %w\n%s", err, strings.TrimSpace(stderr.String()))
	}

	unset := compose.UnsetVariables(stderr.Bytes())

	if len(unset) == 0 {
		return nil
	}

	fix := fmt.Sprintf(
		"set them in %s, such as under legacy.variables, or in the environment of taito, or give each a default "+
			"in the Compose files, such as ${%s:-}",
		project.ConfigName,
		unset[0],
	)

	if host != nil {
		return fmt.Errorf(
			"the Compose files read variables that are not set: %s; Compose would start the containers on %s "+
				"with blank values; %s",
			strings.Join(unset, ", "),
			host.URL,
			fix,
		)
	}

	writeNote(
		app.Stderr,
		ui.Warn,
		"the Compose files read variables that are not set, which Compose leaves blank: %s; %s",
		strings.Join(unset, ", "),
		fix,
	)

	return nil
}

// writeUserConfigNotes warns about the lines of taito-user-config.sh that
// the compose commands did not read.
func (app *App) writeUserConfigNotes(variables ops.ComposeVariables) {
	for _, note := range variables.Notes {
		where := fmt.Sprintf("%s line %d", variables.UserConfig, note.Line)

		if note.Name != "" {
			where += " (" + note.Name + ")"
		}

		writeNote(
			app.Stderr,
			ui.Warn,
			"%s: %s; Docker Compose gets only literal assignments of this file, NAME=value; "+
				"move the setting into %s, or set it in your shell",
			where,
			note.Problem,
			project.ConfigName,
		)
	}
}

// composeRegistryNote describes compose.registry for a plan.
func composeRegistryNote(preflights []ops.ComposePreflight) string {
	for _, preflight := range preflights {
		if registry := preflight.Registry; registry != nil {
			return fmt.Sprintf(
				"%s as %s, password from secret %s (value not shown)",
				registry.Server,
				registry.Username,
				registry.PasswordSecret,
			)
		}
	}

	return ""
}
