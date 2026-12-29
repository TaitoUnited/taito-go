package cli

import (
	"cmp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// effectWeight orders the effects that the policy for agents tells apart.
var effectWeight = map[string]int{
	effectRead: 0, effectLocal: 1, effectChange: 2, effectDestructive: 3,
}

// strongerEffect returns the heavier of two effects.
func strongerEffect(first, second string) string {
	if effectWeight[second] > effectWeight[first] {
		return second
	}

	return first
}

// refinedEffect is the effect of cmd as it runs with config: the one of
// its name, or a heavier one that its options, its workflow or its tasks
// give it. The name alone does not tell what an environment command runs,
// which is a workflow of taito.yaml.
func refinedEffect(
	cmd *cobra.Command,
	args []string,
	config project.Effective,
	words, effect string,
) string {
	set := func(name string) bool {
		value, err := cmd.Flags().GetBool(name)

		return err == nil && value
	}

	lifecycle := config.Deployments.Lifecycle

	switch group, _, _ := strings.Cut(words, " "); {
	case words == "task run" && len(args) > 0:
		return taskGraphEffect(config, args[0], true, nil)
	case words == "database users" && set("drop"), words == "compose start" && set("clean"):
		return effectDestructive
	case words == "image bake" && set("push"):
		// A push changes a registry, and may replace a tag.
		return effectChange
	case words == "deploy" && len(args) > 0:
		return strongerEffect(effect, workflowEffect(config, args[0]))
	case group == "environment":
		return strongerEffect(effect, workflowEffect(config, lifecycle[cmd.Name()]))
	case group == "zone":
		return strongerEffect(effect, workflowEffect(config, lifecycle[zoneLifecycle[cmd.Name()]]))
	case strings.HasPrefix(words, "database migrate ") && len(args) > 0:
		// A task of taito.yaml may run the migrations of the database.
		if task := config.Databases[args[0]].Migrate[cmd.Name()]; task != "" {
			return strongerEffect(effect, taskGraphEffect(config, task, false, nil))
		}
	}

	return effect
}

// workflowEffect is the heaviest effect of the steps of the workflow
// name: a step that only reads, such as terraform output, one that
// changes, and one that tears down.
func workflowEffect(config project.Effective, name string) string {
	effect := effectRead

	for _, step := range config.Deployments.Workflows[name] {
		switch {
		case step.Action == "destroy" || step.Action == "uninstall" || step.Compose == "down":
			return effectDestructive
		case step.Task != "":
			effect = strongerEffect(effect, taskGraphEffect(config, step.Task, true, nil))
		case step.Action == "plan" || step.Action == "output" || step.Action == "status" ||
			step.Compose == "status":
		default:
			effect = strongerEffect(effect, effectChange)
		}
	}

	return effect
}

// taskGraphEffect is the effect of the task name with the tasks that it
// runs. The task itself counts as change when it declares no effect and
// assume is set; a task that it runs raises the effect only with the
// effect that it declares, so that a task that reads may run others that
// say nothing.
func taskGraphEffect(config project.Effective, name string, assume bool, seen []string) string {
	name, _, _ = strings.Cut(strings.TrimSpace(name), " ")
	task, name, err := findTask(config, name)

	if err != nil {
		return effectChange
	}

	effect := task.Effect

	if effect == "" && assume {
		effect = effectChange
	}

	effect = cmp.Or(effect, effectRead)

	for _, previous := range seen {
		if previous == name {
			return effect
		}
	}

	seen = append(seen, name)

	for _, dependency := range task.Deps {
		effect = strongerEffect(effect, taskGraphEffect(config, dependency, false, seen))
	}

	for _, step := range task.Commands {
		if step.Task != "" {
			effect = strongerEffect(effect, taskGraphEffect(config, step.Task, false, seen))
		}

		for _, action := range step.Parallel {
			if action.Task != "" {
				effect = strongerEffect(effect, taskGraphEffect(config, action.Task, false, seen))
			}
		}
	}

	return effect
}
