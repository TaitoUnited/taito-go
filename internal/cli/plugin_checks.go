package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/plugins"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// pluginProblems are the problems of the plugins of taito.yaml with the Go
// commands: errors fail config validate, warnings describe what does not
// run.
type pluginProblems struct {
	errors, warnings []string
}

func (problems *pluginProblems) fail(format string, args ...any) {
	problems.errors = append(problems.errors, fmt.Sprintf(format, args...))
}

func (problems *pluginProblems) warn(format string, args ...any) {
	problems.warnings = append(problems.warnings, fmt.Sprintf(format, args...))
}

// hookedCommands lists the names of the Go commands that run the hooks of
// plugins, such as "environment apply".
func hookedCommands(root *cobra.Command) []string {
	var names []string

	var walk func(cmd *cobra.Command)

	walk = func(cmd *cobra.Command) {
		if cmd.Annotations[annotationHooks] != "" {
			names = append(names, hookName(cmd))
		}

		for _, child := range cmd.Commands() {
			walk(child)
		}
	}

	walk(root)
	slices.Sort(names)

	return names
}

// deploymentStepName names a step of deployments.workflows for the anchors
// of plugin steps, as workflowStepNames does for a planned workflow.
func deploymentStepName(step project.DeploymentStep) string {
	switch {
	case step.Terraform != "":
		return plugins.StepName("terraform", step.Terraform)
	case step.Helm != "":
		return plugins.StepName("helm", step.Helm)
	case step.Pulumi != "":
		return plugins.StepName("pulumi", step.Pulumi)
	case step.Compose != "":
		return plugins.StepName("compose", step.Compose)
	default:
		return plugins.StepName("task", step.Task)
	}
}

// joinedWorkflows returns the workflows of deployments.workflows that the
// Go command runs: every one for deploy, the one of
// deployments.lifecycle for an environment command in a project, and for a
// zone command in a zone.
func joinedWorkflows(config project.Effective, command string) []string {
	zone := config.Zone != nil

	if command == "deploy" {
		if zone {
			return nil
		}

		return slices.Sorted(maps.Keys(config.Deployments.Workflows))
	}

	action, found := strings.CutPrefix(command, "environment ")

	if zoneAction, isZone := strings.CutPrefix(command, "zone "); isZone {
		action, found = zoneLifecycle[zoneAction], zone
	} else if zone {
		found = false
	}

	if workflow := config.Deployments.Lifecycle[action]; found && workflow != "" {
		return []string{workflow}
	}

	return nil
}

// checkGoPlugins checks the version 2 plugins of each configuration with
// the Go commands: commands that a built-in command takes, hooks of
// commands that do not exist, steps whose anchor matches no step of the
// workflows that they join, and secrets of a plugin store that no plugin
// has.
func checkGoPlugins(configs []project.Effective) (pluginProblems, error) {
	var problems pluginProblems

	root := newRoot(&App{Stdout: io.Discard, Stderr: io.Discard})
	commands := hookedCommands(root)

	reported := map[string]bool{}
	report := func(add func(string, ...any), format string, args ...any) {
		if key := fmt.Sprintf(format, args...); !reported[key] {
			reported[key] = true

			add("%s", key)
		}
	}

	// placed tells, by manifest and step, whether a step runs in some
	// workflow, and joined whether it joins any.
	placed, joined := map[string]bool{}, map[string]bool{}

	var steps []plugins.Item

	for _, config := range configs {
		loaded, err := plugins.Load(config)

		if err != nil {
			return problems, err
		}

		for _, err := range pluginCommandClashes(root, loaded) {
			report(problems.fail, "%v", err)
		}

		if _, err := plugins.Commands(loaded); err != nil {
			report(problems.fail, "%v", err)
		}

		known := slices.Clone(commands)

		for _, plugin := range loaded {
			known = append(known, slices.Collect(maps.Keys(plugin.Manifest.Commands))...)
		}

		for _, plugin := range loaded {
			for index, hook := range plugin.Manifest.Hooks {
				for _, name := range hook.Commands {
					if !slices.Contains(known, name) {
						report(
							problems.warn,
							"%s: hooks[%d]: %q is not a command of Taito or of a plugin, so the hook never runs; see %s --help",
							plugin.Manifest.Path,
							index,
							name,
							rootName,
						)
					}
				}
			}
		}

		// A step joins the workflow of a workflow command, or the steps of
		// a command that a plugin adds.
		for _, plugin := range loaded {
			for index, step := range plugin.Manifest.Steps {
				name := strings.Join(
					strings.Fields(strings.ReplaceAll(step.Workflow, "-", " ")),
					" ",
				)

				if !slices.Contains(workflowCommands, name) && !slices.ContainsFunc(
					known[len(commands):],
					func(command string) bool { return extension.CommandName(command) == extension.CommandName(name) },
				) {
					report(
						problems.warn,
						"%s: steps[%d]: %q is not a command that runs a workflow, nor a command of a plugin, "+
							"so the step never runs; the workflow commands are %s",
						plugin.Manifest.Path,
						index,
						step.Workflow,
						strings.Join(workflowCommands, ", "),
					)
				}
			}
		}

		for _, command := range workflowCommands {
			items := plugins.Steps(loaded, command, config.Environment)

			for _, workflow := range joinedWorkflows(config, command) {
				var names []string

				for _, step := range config.Deployments.Workflows[workflow] {
					names = append(names, deploymentStepName(step))
				}

				entries, _ := plugins.Place(names, items)

				for _, item := range items {
					joined[stepKey(item)] = true
				}

				for _, entry := range entries {
					if entry.Plugin() {
						placed[stepKey(entry.Item)] = true
					}
				}
			}

			steps = append(steps, items...)
		}

		for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
			if config.Secrets[alias].Plugin == nil {
				continue
			}

			if err := ops.CheckPluginStore(config, alias); err != nil {
				report(problems.fail, "%v", err)
			}
		}
	}

	for _, item := range steps {
		key := stepKey(item)

		switch {
		case !joined[key]:
			report(
				problems.warn,
				"%s: steps[%d]: no environment has a workflow that %q runs, so the step never runs",
				item.Plugin.Manifest.Path,
				item.Index,
				item.Plugin.Manifest.Steps[item.Index].Workflow,
			)
		case !placed[key]:
			report(
				problems.warn,
				"%s: steps[%d]: %q matches no step of the workflows that %q runs, so the step never runs; "+
					"anchor it to terraform, helm, pulumi, compose or task, or KIND.NAME such as helm.app",
				item.Plugin.Manifest.Path,
				item.Index,
				item.After+item.Before,
				item.Plugin.Manifest.Steps[item.Index].Workflow,
			)
		}
	}

	return problems, nil
}

func stepKey(item plugins.Item) string {
	return fmt.Sprintf("%s#%d", item.Plugin.Manifest.Path, item.Index)
}
