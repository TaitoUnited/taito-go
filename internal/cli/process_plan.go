package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

type processPlan struct {
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	// ToolsImage is the image that the tools among the steps run in; it
	// is empty when they run from PATH.
	ToolsImage string `json:"toolsImage,omitempty"`
	// ToolsVariant is the variant of the taito-tools image in ToolsImage,
	// when the image has one, and ToolsVariantReason why it is that one.
	ToolsVariant       string `json:"toolsVariant,omitempty"`
	ToolsVariantReason string `json:"toolsVariantReason,omitempty"`
	// InheritedVariables names the variables that the steps get without
	// the plan printing their values: the variables section and the
	// TAITO_* values that Docker Compose gets.
	InheritedVariables []string `json:"inheritedVariables,omitempty"`
	// Proxy tells whether a database command starts the proxy of its
	// database around the steps, which do not show it.
	Proxy string `json:"proxy,omitempty"`
	// DockerHost is the Docker engine of a server that the docker steps
	// run against, from compose.host.
	DockerHost string `json:"dockerHost,omitempty"`
	// Registry is the private registry whose credentials the docker steps
	// get, from compose.registry: server, user and secret, never the
	// password.
	Registry string `json:"registry,omitempty"`
	// Secrets are the secrets that steps read on stdin and write to a
	// server: names and paths, never values.
	Secrets []planSecret `json:"secrets,omitempty"`
	// Rendered are the values files that Taito renders for steps from the
	// files of a render setting, and removes after the step.
	Rendered []planRendered `json:"rendered,omitempty"`
	// ComposeServices tell what compose.services adds to each service of
	// the Compose project, in the generated file of Rendered: ports,
	// variables and secrets by name, never a value.
	ComposeServices []string `json:"composeServices,omitempty"`
	// Plugins are the steps that plugins add: hooks, services and steps
	// of the workflow, by the index of the step.
	Plugins []planPlugin `json:"plugins,omitempty"`
	// PluginsFrom names the defaults file that lists the plugins, when
	// taito.yaml does not.
	PluginsFrom string `json:"pluginsFrom,omitempty"`
	// Before is what environment apply does before the steps: the secrets
	// that it generates when they have no value, and the databases that
	// it creates when they do not exist. Workflow names the workflow of
	// the steps.
	Before   []planBefore      `json:"before,omitempty"`
	Workflow string            `json:"workflow,omitempty"`
	Steps    []process.Command `json:"steps"`
	// Tasks are the secrets that the task steps of a workflow get: names
	// and file names, never values.
	Tasks []workflowTask `json:"tasks,omitempty"`
	// After is what the command does after the steps without a process,
	// such as deleting the file of a secret.
	After []string `json:"after,omitempty"`
	// Notes say what the command leaves undone, such as what a dry run
	// skips.
	Notes []string `json:"notes,omitempty"`
	// Command is the command whose hooks the plugins are, for the text
	// plan.
	Command string `json:"-"`
	// StepNotes are notes about single steps, by the index of the step,
	// for a terminal, which shows them below the step. A plan with them
	// has the same in Notes as sentences, which a terminal then leaves
	// out, and in Loose the notes about no step.
	StepNotes map[int][]string `json:"-"`
	Loose     []string         `json:"-"`
}

func newProcessPlan(
	config project.Effective,
	image toolsImageChoice,
	steps []process.Command,
) processPlan {
	return processPlan{
		SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment,
		ToolsImage: image.Image, ToolsVariant: image.Variant, ToolsVariantReason: image.Reason,
		InheritedVariables: inheritedVariables(steps), DockerHost: dockerHost(steps), Steps: steps,
		Rendered: renderedFiles(steps), ComposeServices: composeServiceNotes(config, steps),
	}
}

// composeServiceNotes describes the file of compose.services when a step
// reads it.
func composeServiceNotes(config project.Effective, steps []process.Command) []string {
	additions, err := ops.ComposeGenerated(config)

	if err != nil || additions == nil {
		return nil
	}

	if !slices.ContainsFunc(steps, func(step process.Command) bool {
		return slices.ContainsFunc(step.Files, func(file process.File) bool {
			return file.Path == additions.File.Path
		})
	}) {
		return nil
	}

	return ops.ComposeServiceNotes(additions)
}

// workflowTask is what a task step of a workflow gets of secrets: the
// variables of secretEnv, the references of secretRefs by variable, and
// the files of secretFiles by file name.
type workflowTask struct {
	// Step is the index of the step of the task, from 0.
	Step        int               `json:"step"`
	Task        string            `json:"task"`
	SecretEnv   []string          `json:"secretEnv,omitempty"`
	SecretRefs  map[string]string `json:"secretRefs,omitempty"`
	SecretFiles map[string]string `json:"secretFiles,omitempty"`
}

// workflowTasks lists the secrets of the tasks of a workflow, in the order of
// their steps. A task without secrets is left out.
func workflowTasks(tasks map[int]taskPlan) []workflowTask {
	var planned []workflowTask

	for _, index := range slices.Sorted(maps.Keys(tasks)) {
		task := tasks[index]

		if len(task.secretEnv) == 0 && len(task.secretRefs) == 0 && len(task.secretFiles) == 0 {
			continue
		}

		planned = append(planned, workflowTask{
			Step: index, Task: task.name, SecretEnv: task.secretEnv,
			SecretRefs: task.secretRefs, SecretFiles: task.secretFiles,
		})
	}

	return planned
}

// planRendered is a values file that a plan renders: where it is written
// while its step runs, and the files that it is merged from.
type planRendered struct {
	Path    string   `json:"path"`
	Sources []string `json:"sources"`
	// Skipped are the files of the render setting that do not exist, which
	// the file is made without.
	Skipped []string `json:"skipped,omitempty"`
	// Step is the index of the first step that reads it, from 0.
	Step int `json:"step"`
}

// renderedFiles lists the Files of steps, each once.
func renderedFiles(steps []process.Command) []planRendered {
	var rendered []planRendered

	for index, step := range steps {
		for _, file := range step.Files {
			if !slices.ContainsFunc(rendered, func(known planRendered) bool {
				return known.Path == file.Path
			}) {
				rendered = append(
					rendered,
					planRendered{file.Path, file.Sources, file.Skipped, index},
				)
			}
		}
	}

	return rendered
}

// dockerHost returns the Docker engine that the docker steps select with
// --host, or "" when they use that of this computer.
func dockerHost(steps []process.Command) string {
	for _, step := range steps {
		if len(step.Arguments) > 2 && step.Arguments[0] == "docker" &&
			step.Arguments[1] == "--host" {
			return step.Arguments[2]
		}
	}

	return ""
}

// inheritedVariables returns the sorted names of the Inherited entries of
// steps.
func inheritedVariables(steps []process.Command) []string {
	var names []string

	for _, step := range steps {
		for _, entry := range step.Inherited {
			name, _, _ := strings.Cut(entry, "=")
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}

// planToolsImage returns the tools image that steps run in, and why it is
// that one: no image when none of them is a tool of the image, or the
// tools run from PATH.
func (app *App) planToolsImage(steps []process.Command) toolsImageChoice {
	container, ok := app.Runner.(process.Container)
	tool := func(step process.Command) bool {
		return len(step.Arguments) > 0 && process.ContainerTool(step.Arguments[0])
	}

	if !ok || !slices.ContainsFunc(steps, tool) || !container.Active() {
		return toolsImageChoice{}
	}

	image, _ := container.Image()

	if choice, err := app.chooseToolsImage(); err == nil && choice.Image == image {
		return choice
	}

	return toolsImageChoice{Image: image}
}

// writeProcessPlan prints the configuration, the environment, the tools
// image, if the tools of the steps run in one, and the proxy of a database
// command as comments, followed by one shell-quoted line per step.
func writeProcessPlan(out io.Writer, plan processPlan) error {
	// In a terminal the plan is made to read: the settings as the
	// branches of a heading, and the steps numbered. Elsewhere it is
	// valid shell, with the rest in comments.
	header := newPlanHeader(out)
	terminal := header.terminal

	header.line("# Configuration", plan.ConfigPath)
	header.line("# Environment", plan.Environment)

	// A terminal names the directory of the steps once, when they share
	// it, in place of a cd before each.
	shared := ""

	if terminal {
		if shared = sharedDirectory(plan.Steps); shared != "" {
			header.line("# Directory", shared)
		}
	}

	if plan.ToolsImage != "" {
		header.line(
			"# Tools image",
			variantNote(plan.ToolsImage, plan.ToolsVariant, plan.ToolsVariantReason),
		)
	}

	// The values may hold a password: the plan counts them, and the JSON
	// plan names them.
	if names := plan.InheritedVariables; len(names) > 0 {
		source := project.ConfigName

		// "more" when the command lines below show other variables.
		count := strconv.Itoa(len(names))

		if slices.ContainsFunc(plan.Steps, func(step process.Command) bool {
			return len(step.Environment) > 0 || len(step.SecretRefs) > 0
		}) {
			count += " more"
		}

		header.line(
			"# Variables",
			fmt.Sprintf(
				"%s from %s, values not shown (names with --output json, values with config explain)",
				count,
				source,
			),
		)
	}

	for _, file := range plan.Rendered {
		header.line(
			"# Rendered",
			fmt.Sprintf(
				"%s ← %s (from step %d, removed afterwards)",
				file.Path,
				strings.Join(file.Sources, ", "),
				file.Step+1,
			),
		)

		if len(file.Skipped) > 0 {
			header.line(
				"# Skipped",
				strings.Join(file.Skipped, ", ")+" (not found, left out of "+file.Path+")",
			)
		}
	}

	for _, note := range plan.ComposeServices {
		header.line("# Compose service", note)
	}

	if plan.Proxy != "" {
		header.line("# Proxy", plan.Proxy)
	}

	if plan.DockerHost != "" {
		header.line("# Docker host", plan.DockerHost)
	}

	if plan.Registry != "" {
		header.line("# Registry", plan.Registry)
	}

	if plan.PluginsFrom != "" {
		header.line("# Plugins from", plan.PluginsFrom)
	}

	for _, plugin := range plan.Plugins {
		header.line("# Plugin", plugin.line(plan.Command))
	}

	// The values are read when the steps run, and never shown.
	for _, secret := range plan.Secrets {
		header.line(
			"# Secret",
			fmt.Sprintf(
				"%s → %s (step %d, value not shown)",
				secret.Name,
				secret.Path,
				secret.Step+1,
			),
		)
	}

	for _, task := range plan.Tasks {
		label := fmt.Sprintf("# Task %s (step %d)", task.Task, task.Step+1)

		for _, name := range task.SecretEnv {
			header.line(label, "secret variable "+name+" (value not shown)")
		}

		for _, name := range sortedKeys(task.SecretRefs) {
			header.line(label, "secret ref "+name+" → "+task.SecretRefs[name])
		}

		for _, name := range sortedKeys(task.SecretFiles) {
			header.line(label, "secret file "+name+" ← "+task.SecretFiles[name])
		}
	}

	if err := header.flush(); err != nil {
		return err
	}

	if terminal && len(plan.Steps) > 0 {
		if err := ui.Write(out, ui.Text("")); err != nil {
			return err
		}
	}

	if err := writePlanBefore(out, plan); err != nil {
		return err
	}

	notes := plan.Notes

	for index, step := range plan.Steps {
		block := planStep(step)

		if terminal {
			block.Number, block.Notes = index+1, plan.StepNotes[index]

			if shared != "" {
				block.Directory = ""
			}
		}

		if err := ui.Write(out, block); err != nil {
			return err
		}
	}

	if terminal && plan.StepNotes != nil {
		notes = plan.Loose
	}

	notes = slices.Concat(notes, afterSteps(plan.After))

	if terminal && len(notes) > 0 {
		return ui.Write(out, ui.Text(""), ui.Bullets(notes...))
	}

	for _, line := range notes {
		text := newReport(out)
		text.text("# " + line)

		if err := text.flush(); err != nil {
			return err
		}
	}

	return nil
}

// sharedDirectory returns the directory that every one of steps runs in,
// or "" when they differ or there is none.
func sharedDirectory(steps []process.Command) string {
	if len(steps) == 0 || steps[0].Directory == "" {
		return ""
	}

	for _, step := range steps {
		if step.Directory != steps[0].Directory ||
			!strings.HasPrefix(step.String(), "cd "+process.Quote(step.Directory)+" && ") {
			return ""
		}
	}

	return steps[0].Directory
}

// planHeader writes the settings of a plan: as comments, and in a
// terminal as the fields of the heading.
type planHeader struct {
	report
	terminal bool
}

// newPlanHeader returns the header of a plan that is written to out.
func newPlanHeader(out io.Writer) planHeader {
	header := planHeader{report: newReport(out), terminal: ui.Terminal(out)}

	if header.terminal {
		header.fields.Tree = true
		header.text("Plan")
	}

	return header
}

// step writes the only step of a plan after the header.
func (header planHeader) step(step process.Command) error {
	block := planStep(step)

	if header.terminal {
		block.Number = 1

		if shared := sharedDirectory([]process.Command{step}); shared != "" {
			header.line("# Directory", shared)

			block.Directory = ""
		}
	}

	if err := header.flush(); err != nil {
		return err
	}

	if header.terminal {
		return ui.Write(header.out, ui.Text(""), block)
	}

	return ui.Write(header.out, block)
}

func (header planHeader) line(label string, value any) {
	if header.terminal {
		label = strings.TrimPrefix(label, "# ")
	}

	header.report.line(label, value)
}

// writePlanStep prints step as a shell-quoted line. In a terminal the
// change of directory before the command is dimmed, so that the command
// stands out, and a step that removes data ends in a comment that says
// so (ui.PlanStep).
func writePlanStep(out io.Writer, step process.Command) error {
	return ui.Write(out, planStep(step))
}

// planStep is the block of step in a plan.
func planStep(step process.Command) ui.PlanStep {
	line := step.String()
	prefix := "cd " + process.Quote(step.Directory) + " && "
	block := ui.PlanStep{Command: line, Destructive: process.Destructive(step)}

	if command, found := strings.CutPrefix(line, prefix); found && step.Directory != "" {
		block.Directory, block.Command = prefix, command
	}

	return block
}

// variantNote is image, with the variant of the taito-tools image and why
// it is that one when the image has a variant.
func variantNote(image, variant, reason string) string {
	if variant == "" {
		return image
	}

	return toolsImageChoice{Image: image, Variant: variant, Reason: reason}.String()
}

// writePlanBefore prints what environment apply does before its workflow,
// as comments in the order that it happens, with the commands of each
// database: the check, and what runs when the database is missing and
// when it exists.
func writePlanBefore(out io.Writer, plan processPlan) error {
	if len(plan.Before) == 0 {
		return nil
	}

	comment := func(format string, args ...any) error {
		text := newReport(out)
		text.text(fmt.Sprintf("# "+format, args...))

		return text.flush()
	}

	steps := func(commands []process.Command) error {
		for _, step := range commands {
			if err := writePlanStep(out, step); err != nil {
				return err
			}
		}

		return nil
	}

	for index, before := range plan.Before {
		if err := comment(
			"Before the workflow, %d: %s (leave out with %s)",
			index+1,
			before.Description,
			before.Skip,
		); err != nil {
			return err
		}

		if before.Kind == "secrets" {
			table := &ui.Table{Indent: "#   ", Tones: []ui.Tone{ui.Accent}}

			for _, entry := range before.Secrets {
				store := entry.Store

				if entry.File != "" {
					store = "file " + entry.File
				}

				table.Row(entry.Secret, entry.Method, store)
			}

			if err := ui.Write(out, table); err != nil {
				return err
			}

			continue
		}

		if before.Proxy != "" {
			if err := comment("proxy: %s", before.Proxy); err != nil {
				return err
			}
		}

		if err := comment("the check, which prints 1 when the database exists"); err != nil {
			return err
		}

		if err := steps([]process.Command{*before.Check}); err != nil {
			return err
		}

		if err := comment("when it does not exist"); err != nil {
			return err
		}

		if err := steps(before.Create); err != nil {
			return err
		}

		if len(before.Update) > 0 {
			if err := comment("when it exists"); err != nil {
				return err
			}

			if err := steps(before.Update); err != nil {
				return err
			}
		}
	}

	if plan.Workflow == "" {
		return comment("No workflow: deployments.lifecycle.apply is not set")
	}

	return comment("Workflow %s", plan.Workflow)
}

// afterSteps words what a command does after its steps, for a plan.
func afterSteps(after []string) []string {
	lines := make([]string, len(after))

	for i, line := range after {
		lines[i] = "After the steps: " + line
	}

	return lines
}
