package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

func (app *App) authCommand() *cobra.Command {
	var reset bool

	return app.command(spec{
		use:    "auth",
		short:  "Sign in to the cloud, cluster and registries of an environment",
		args:   cobra.NoArgs,
		plan:   true,
		remote: true,
		long: "Auth signs you in for the selected environment with the provider's own tools. It reads from\n" +
			"taito.yaml what the environment uses, and runs the sign-in of the cloud CLI of Google Cloud,\n" +
			"AWS or Azure, the sign-in for the application default credentials of Google Cloud when the\n" +
			"environment has Terraform modules or a Cloud SQL proxy, the command that adds\n" +
			"kubernetes.context to your kubeconfig for a GKE or EKS cluster, and the sign-in of Docker to\n" +
			"the registries of images.NAME.promote. --plan prints the commands.\n\n" +
			"A step that is in order already is skipped; --reset runs every step again. Taito stores no\n" +
			"credentials: each tool keeps its own, where it always does.\n\n" +
			"With the tools in a container the cloud CLI cannot open your browser, so it prints an\n" +
			"address to open. In CI/CD the command fails: sign in there with the sign-in action or\n" +
			"step of the provider.",
		example: examples(
			rootName+" auth --env dev",
			"# Print the commands instead of running them",
			rootName+" auth --env dev --plan",
			"# Sign in again, also where a sign-in is still valid",
			rootName+" auth --env prod --reset",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&reset, "reset", false, "run every step, also the ones that are in order")
		},
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			return app.signIn(cmd, config, reset)
		},
	})
}

// signInSteps returns the steps that sign a person in for config.
func (app *App) signInSteps(config project.Effective) []ops.SignInStep {
	container, ok := process.Use(app.Runner).(process.Container)

	return ops.SignIn(config, ops.SignInOptions{Container: ok && container.Active()})
}

func (app *App) signIn(cmd *cobra.Command, config project.Effective, reset bool) error {
	steps := app.signInSteps(config)

	if app.plan {
		return app.writePlan(app.signInPlan(config, steps, reset))
	}

	if ciMode() {
		return usageErrorf(
			cmd,
			"auth signs a person in. In CI/CD, sign in with the sign-in action or step of the provider "+
				"before the %s commands",
			rootName,
		)
	}

	if len(steps) == 0 {
		return ui.Write(app.Stdout, ui.Text(fmt.Sprintf(
			"Nothing to sign in to: the %s environment names no cloud, cluster or registry in %s.",
			config.Environment,
			config.Path,
		)))
	}

	var manual []string

	for _, step := range steps {
		done, err := app.signInStep(cmd.Context(), config, step, reset)

		if err != nil {
			return err
		}

		if !done {
			manual = append(manual, step.Title+": "+step.Manual)
		}
	}

	if len(manual) > 0 {
		return errors.New(strings.Join(manual, "\n"))
	}

	return nil
}

// signInStep runs step unless it is in order. It returns false for a step
// that is not in order and that only the person can do.
func (app *App) signInStep(
	ctx context.Context,
	config project.Effective,
	step ops.SignInStep,
	reset bool,
) (bool, error) {
	if step.Check != nil && (!reset || step.Run == nil) {
		_, err := app.Runner.Output(ctx, process.New(config.Directory, step.Check...), io.Discard)

		switch {
		case err == nil:
			return true, ui.Write(
				app.Stdout,
				ui.Status{Tone: ui.Good, Text: step.Title + ": in order"},
			)
		case process.IsInterrupted(ctx, err):
			return false, err
		}
	}

	if step.Run == nil {
		return false, ui.Write(app.Stdout, ui.Status{Tone: ui.Bad, Text: step.Title + ": missing"})
	}

	if err := ui.Write(app.Stdout, ui.Text(ui.Accent.Render(ui.Pointer())+" "+
		ui.Strong.Render(step.Title))); err != nil {
		return false, err
	}

	command := process.New(config.Directory, step.Run...)

	if step.Password != nil {
		password, err := app.Runner.Output(
			ctx,
			process.New(config.Directory, step.Password...),
			app.Stderr,
		)

		if err != nil {
			return false, fmt.Errorf("%s: %w", step.Title, err)
		}

		if password = bytes.TrimSpace(password); len(password) == 0 {
			return false, fmt.Errorf(
				"%s: %s printed no password",
				step.Title,
				process.QuoteArgs(step.Password),
			)
		}

		command = command.WithSecretInput(password)
	}

	if err := app.Runner.Run(ctx, command, app.streams()); err != nil {
		return false, fmt.Errorf("%s: %w", step.Title, err)
	}

	for _, then := range step.Then {
		err := app.Runner.Run(ctx, process.New(config.Directory, then...), app.streams())

		if process.IsInterrupted(ctx, err) {
			return false, err
		}

		if err != nil {
			_ = ui.Write(app.Stderr, ui.Note(ui.Warn, "Warning:", fmt.Sprintf(
				"%s failed; the sign-in itself is in order: %v", process.QuoteArgs(then), err)))
		}
	}

	return true, ui.Write(app.Stdout, ui.Status{Tone: ui.Good, Text: step.Title + ": done"})
}

// signInPlan is the plan of auth: every command that it may run, and
// what decides whether it does.
func (app *App) signInPlan(
	config project.Effective,
	steps []ops.SignInStep,
	reset bool,
) processPlan {
	var commands []process.Command

	var notes, loose []string

	stepNotes := map[int][]string{}

	for _, step := range steps {
		if step.Run == nil {
			loose = append(loose, fmt.Sprintf(
				"%s is checked with %s. Taito cannot add it: %s.",
				step.Title, process.QuoteArgs(step.Check), step.Manual,
			))

			continue
		}

		index := len(commands)
		commands = append(commands, process.New(config.Directory, step.Run...))

		for _, then := range step.Then {
			commands = append(commands, process.New(config.Directory, then...))
			stepNotes[len(commands)-1] = []string{"after the sign-in above; a failure is a warning"}
		}

		switch {
		case step.Password != nil:
			password := process.QuoteArgs(step.Password)
			stepNotes[index] = []string{"reads its password from the output of " + password}
			notes = append(notes, fmt.Sprintf(
				"%s reads its password from the output of %s.",
				process.QuoteArgs(step.Run), password,
			))
		case step.Check != nil && !reset:
			check := process.QuoteArgs(step.Check)
			stepNotes[index] = []string{
				"skipped when " + check + " succeeds; --reset runs it anyway",
			}
			notes = append(notes, fmt.Sprintf(
				"%s is skipped when %s succeeds; --reset runs it anyway.",
				process.QuoteArgs(step.Run), check,
			))
		}
	}

	if len(steps) == 0 {
		loose = []string{fmt.Sprintf(
			"Nothing to sign in to: the %s environment names no cloud, cluster or registry.",
			config.Environment,
		)}
	}

	plan := newProcessPlan(config, app.planToolsImage(commands), commands)
	plan.Notes, plan.StepNotes, plan.Loose = slices.Concat(notes, loose), stepNotes, loose

	return plan
}
