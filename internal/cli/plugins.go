package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/docgen"
	"github.com/TaitoUnited/taito-go/internal/plugins"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// annotationHooks marks the Go commands that run the hooks of plugins:
// "workflow" for those that plugin steps join, "true" for the others.
const annotationHooks = docgen.AnnotationHooks

// markWorkflowCommands marks the commands of workflowCommands, whose
// workflows plugin steps join.
func markWorkflowCommands(root *cobra.Command) {
	for _, name := range workflowCommands {
		if cmd, _, err := root.Find(
			strings.Fields(name),
		); err == nil &&
			cmd.Annotations[annotationHooks] != "" {
			cmd.Annotations[annotationHooks] = "workflow"
		}
	}
}

// workflowCommands are the Go commands that run a deployment workflow,
// which plugin steps join by the name of the command.
var workflowCommands = []string{
	"deploy",
	"environment apply",
	"environment down",
	"environment destroy",
	"environment init",
	"environment output",
	"environment info",
	"zone apply",
	"zone destroy",
	"zone init",
	"zone status",
}

// commandPlugins are the plugin hooks of the Go command that runs, and the
// session that runs them and the plugin steps of its workflow.
type commandPlugins struct {
	session                 *plugins.Session
	loaded                  []plugins.Plugin
	before, after, services []plugins.Item
	// dryRun runs no hooks, only the services.
	dryRun bool
	// started runs begin once, also for the steps of a task that run at
	// the same time: the others wait for the first, and get its error.
	started  sync.Once
	beginErr error
	stop     func()
}

// hookName is the name by which manifests name cmd: its path without
// taito, such as "environment apply".
func hookName(cmd *cobra.Command) string {
	return strings.TrimPrefix(cmd.CommandPath(), rootName+" ")
}

// commandPlugins reads the plugins of the environment and finds the hooks
// of cmd. A command that has a --dry-run option set runs no hooks.
func (app *App) commandPlugins(
	cmd *cobra.Command,
	args []string,
	config project.Effective,
) (*commandPlugins, error) {
	loaded, err := plugins.Load(config)

	if err != nil {
		return nil, err
	}

	name := hookName(cmd)
	before, after, services := plugins.Hooks(loaded, name, config.Environment)
	streams := app.streams()

	// JSON output stays parseable: what executables print goes to stderr.
	if app.jsonOutput() {
		streams.Stdout = app.Stderr
	}

	providers := app.providers()
	session := &plugins.Session{
		Config: config, Command: name, Args: args, Runner: app.Runner, Streams: streams,
		Verbose: app.verbose, CI: ciMode(),
		ReadSecret: func(ctx context.Context, alias string) (string, error) {
			return providers.SecretVariable(ctx, config, alias)
		},
		WriteSecret: func(ctx context.Context, alias string, value []byte) error {
			return providers.WriteSecret(ctx, config, alias, value, true)
		},
	}

	hooks := &commandPlugins{
		session:  session,
		loaded:   loaded,
		before:   before,
		after:    after,
		services: services,
		stop:     func() {},
	}

	if flag := cmd.Flags().Lookup("dry-run"); flag != nil && flag.Value.String() == "true" {
		hooks.dryRun = true
	}

	return hooks, nil
}

// steps returns the plugin steps that join the workflow of the command in
// environment. A command without plugins, whose hooks are nil, has none.
func (hooks *commandPlugins) steps(environment string) []plugins.Item {
	if hooks == nil {
		return nil
	}

	return plugins.Steps(hooks.loaded, hooks.session.Command, environment)
}

// any reports whether the command has hooks.
func (hooks *commandPlugins) any() bool {
	return hooks != nil && len(hooks.before)+len(hooks.after)+len(hooks.services) > 0
}

// begin starts the services and runs the before hooks, once. A dry run
// starts the services only, and notes the hooks that it skips.
func (hooks *commandPlugins) begin(ctx context.Context, stderr io.Writer) error {
	if hooks == nil {
		return nil
	}

	hooks.started.Do(func() {
		stop, err := hooks.session.Start(ctx, hooks.services)
		hooks.stop = stop

		switch {
		case err != nil:
			hooks.beginErr = err
		case hooks.dryRun:
			hooks.skip(stderr, hooks.before)
		default:
			hooks.beginErr = hooks.session.RunAll(ctx, hooks.before)
		}
	})

	return hooks.beginErr
}

// finish runs the after hooks, which run only when the command succeeded.
func (hooks *commandPlugins) finish(ctx context.Context, stderr io.Writer) error {
	if hooks == nil {
		return nil
	}

	if hooks.dryRun {
		hooks.skip(stderr, hooks.after)
		return nil
	}

	return hooks.session.RunAll(ctx, hooks.after)
}

func (hooks *commandPlugins) skip(stderr io.Writer, items []plugins.Item) {
	for _, item := range items {
		writeNote(
			stderr,
			ui.Warn,
			"skipping plugin %s %s: plugin hooks and steps do not run in a dry run",
			item.Plugin.Name(),
			item.Name,
		)
	}
}

// close stops the services.
func (hooks *commandPlugins) close() {
	if hooks != nil {
		hooks.stop()
	}
}

// withPlugins runs a command between its hooks: the services and the
// before hooks just before the command runs its first program, so that
// its checks, refusals and confirmations come first, and the after hooks
// when it succeeds, as long as no executable outputs stop. A command that
// runs no program runs its before hooks when it has finished, before the
// after hooks. It does nothing more in plan mode, where the plan lists
// the hooks.
func (app *App) withPlugins(cmd *cobra.Command, run func() error) error {
	hooks := app.hooks

	defer hooks.close()

	if app.plan {
		return run()
	}

	ctx := cmd.Context()

	if hooks.any() {
		original := app.Runner
		app.Runner = &hookedRunner{
			Runner: process.Use(original),
			begin:  func(ctx context.Context) error { return hooks.begin(ctx, app.Stderr) },
		}

		defer func() { app.Runner = original }()
	}

	if err := run(); err != nil {
		return stopped(err)
	}

	if err := hooks.begin(ctx, app.Stderr); err != nil {
		return stopped(err)
	}

	return stopped(hooks.finish(ctx, app.Stderr))
}

// hookedRunner runs begin, the services and before hooks of the command,
// before the first program that the command runs.
type hookedRunner struct {
	process.Runner

	begin func(context.Context) error
}

func (runner *hookedRunner) Run(
	ctx context.Context,
	command process.Command,
	streams process.IO,
) error {
	if err := runner.begin(ctx); err != nil {
		return err
	}

	return runner.Runner.Run(ctx, command, streams)
}

func (runner *hookedRunner) Output(
	ctx context.Context,
	command process.Command,
	stderr io.Writer,
) ([]byte, error) {
	if err := runner.begin(ctx); err != nil {
		return nil, err
	}

	return runner.Runner.Output(ctx, command, stderr)
}

// stopped turns the stop of an executable into success.
func stopped(err error) error {
	if errors.Is(err, plugins.ErrStop) {
		return nil
	}

	return err
}

// pluginsFrom names the defaults file that lists the plugins of config,
// with its kind, such as "org.yaml (organization defaults)", or returns ""
// when taito.yaml lists them.
func pluginsFrom(config project.Effective) string {
	origin := config.Origins["plugins"]

	if origin == "" || origin == config.Path {
		return ""
	}

	for _, layer := range config.Layers {
		if layer.Path == origin {
			return fmt.Sprintf("%s (%s)", origin, layer.Description())
		}
	}

	return origin
}

// planPlugin is a step of a plan that a plugin adds: a hook, service or
// step, by the index of the step, from 0, or -1 for a step that does not
// run because its anchor is not in the workflow.
type planPlugin struct {
	Step   int    `json:"step"`
	Plugin string `json:"plugin"`
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	// Placement is before or after for a hook, and the anchor of a step.
	Placement string `json:"placement,omitempty"`
	// Description is what the plan command of the manifest prints.
	Description string `json:"description,omitempty"`
}

func (app *App) planPlugin(
	ctx context.Context,
	session *plugins.Session,
	step int,
	item plugins.Item,
) planPlugin {
	placement := item.Phase

	if item.Kind == plugins.KindStep {
		placement = item.Anchor()
	}

	return planPlugin{
		Step:        step,
		Plugin:      item.Plugin.Name(),
		Kind:        string(item.Kind),
		Name:        item.Name,
		Placement:   placement,
		Description: session.Describe(ctx, item),
	}
}

// line describes the entry in the header of a text plan.
func (entry planPlugin) line(command string) string {
	var text string

	switch plugins.Kind(entry.Kind) {
	case plugins.KindHook:
		text = fmt.Sprintf("%s hook %s, %s %s", entry.Plugin, entry.Name, entry.Placement, command)
	case plugins.KindService:
		text = fmt.Sprintf(
			"%s %s, runs in the background until %s ends",
			entry.Plugin,
			entry.Name,
			command,
		)
	case plugins.KindCommand:
		text = fmt.Sprintf("%s command %s", entry.Plugin, entry.Name)
	default:
		text = fmt.Sprintf("%s step %s", entry.Plugin, entry.Name)

		if entry.Placement != "" {
			text += ", " + entry.Placement
		}
	}

	if entry.Step >= 0 {
		text += fmt.Sprintf(" (step %d)", entry.Step+1)
	}

	if entry.Description != "" {
		text += ": " + entry.Description
	}

	return text
}

// hookCommands returns the commands of the services and before hooks, and
// of the after hooks, with their plan entries, numbered from first.
func (app *App) hookCommands(
	ctx context.Context,
	first int,
) (before, after []process.Command, entries []planPlugin, err error) {
	hooks := app.hooks

	if !hooks.any() {
		return nil, nil, nil, nil
	}

	add := func(items []plugins.Item, commands *[]process.Command, offset int) error {
		for _, item := range items {
			command, err := hooks.session.PlanCommand(item)

			if err != nil {
				return err
			}

			entries = append(
				entries,
				app.planPlugin(ctx, hooks.session, offset+len(*commands), item),
			)
			*commands = append(*commands, command)
		}

		return nil
	}

	if err := add(slices.Concat(hooks.services, hooks.before), &before, 0); err != nil {
		return nil, nil, nil, err
	}

	if err := add(hooks.after, &after, first+len(before)); err != nil {
		return nil, nil, nil, err
	}

	return before, after, entries, nil
}

// withHookSteps adds the hooks of the command to a process plan: the
// services and before hooks first, the after hooks last.
func (app *App) withHookSteps(ctx context.Context, plan processPlan) (processPlan, error) {
	before, after, entries, err := app.hookCommands(ctx, len(plan.Steps))

	if err != nil || len(before)+len(after) == 0 {
		return plan, err
	}

	for index := range plan.Secrets {
		plan.Secrets[index].Step += len(before)
	}

	for index := range plan.Plugins {
		if plan.Plugins[index].Step >= 0 {
			plan.Plugins[index].Step += len(before)
		}
	}

	plan.Plugins = append(entries, plan.Plugins...)
	slices.SortStableFunc(plan.Plugins, func(a, b planPlugin) int { return a.Step - b.Step })
	plan.Steps = slices.Concat(before, plan.Steps, after)
	plan.InheritedVariables = inheritedVariables(plan.Steps)

	return plan, nil
}

// hookPlanStep is a hook in the JSON form of a plan that is not a list of
// commands, such as that of a Kubernetes command.
type hookPlanStep struct {
	planPlugin

	Command process.Command `json:"command"`
}

// writeHookedPlan prints a plan that is not a process plan with the hooks
// of the command: in text, their commands before and after it; in JSON, a
// plugins list added to it.
func (app *App) writeHookedPlan(value any, text func(io.Writer) error) error {
	ctx := context.Background()
	before, after, entries, err := app.hookCommands(ctx, 0)

	if err != nil {
		return err
	}

	if app.jsonOutput() {
		data, err := json.Marshal(value)

		if err != nil {
			return err
		}

		var document map[string]json.RawMessage

		if err := json.Unmarshal(data, &document); err != nil {
			return err
		}

		steps := make([]hookPlanStep, len(entries))
		commands := slices.Concat(before, after)

		for index, entry := range entries {
			steps[index] = hookPlanStep{entry, commands[index]}
		}

		if document["plugins"], err = json.Marshal(steps); err != nil {
			return err
		}

		if from := pluginsFrom(app.hooks.session.Config); from != "" && len(entries) > 0 {
			if document["pluginsFrom"], err = json.Marshal(from); err != nil {
				return err
			}
		}

		return json.NewEncoder(app.Stdout).Encode(document)
	}

	command := app.hooks.session.Command
	header := newReport(app.Stdout)

	if from := pluginsFrom(app.hooks.session.Config); from != "" && len(entries) > 0 {
		header.line("# Plugins from", from)
	}

	for _, entry := range entries {
		entry.Step = -1
		header.line("# Plugin", entry.line(command))
	}

	if err := header.flush(); err != nil {
		return err
	}

	for _, step := range before {
		if err := writePlanStep(app.Stdout, step); err != nil {
			return err
		}
	}

	if err := text(app.Stdout); err != nil {
		return err
	}

	for _, step := range after {
		if err := writePlanStep(app.Stdout, step); err != nil {
			return err
		}
	}

	return nil
}
