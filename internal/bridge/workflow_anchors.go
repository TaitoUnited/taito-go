package bridge

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/extension"
)

// AnchorProblem is a step of a version 2 extension that does not run where
// its manifest places it. Errors fail the command or skip the step;
// warnings describe a fallback.
type AnchorProblem struct {
	Manifest string `json:"manifest"`
	// Step is the index of the step, or -1 for a problem of the manifest
	// as a whole.
	Step    int    `json:"step"`
	Error   bool   `json:"error,omitempty"`
	Message string `json:"message"`
}

func (problem AnchorProblem) String() string {
	if problem.Step < 0 && problem.Manifest == "" {
		return problem.Message
	}

	if problem.Step < 0 {
		return problem.Manifest + ": " + problem.Message
	}

	return fmt.Sprintf("%s: steps[%d]: %s", problem.Manifest, problem.Step, problem.Message)
}

// missingAnchor is the problem of a step whose anchor is not in the
// workflow of command.
func missingAnchor(command, anchor string) string {
	return fmt.Sprintf("no step %q in the %s workflow", anchor, command)
}

// CheckAnchors checks the steps of the version 2 extensions that plugins
// enable, placing them like the planner does with plugins from roots, the
// last of which is the built-in plugin directory, and the plugins of
// taito.yaml by manifest. A plugin enabled only in some environments counts
// as enabled. It also reports the extensions that plugins enable although
// they require settings, which only the plugins of taito.yaml can give.
func CheckAnchors(plugins, roots, files []string) ([]AnchorProblem, error) {
	return CheckAnchorsWith(plugins, roots, files, nil)
}

// CheckAnchorsWith is CheckAnchors for a project whose Go commands run the
// workflows of goWorkflows, such as deploy: the steps that join them are
// checked by the Go commands, not here.
func CheckAnchorsWith(plugins, roots, files, goWorkflows []string) ([]AnchorProblem, error) {
	names := make([]string, len(plugins))

	for index, spec := range plugins {
		names[index], _, _ = strings.Cut(spec, ":")
	}

	enabled, err := enabledPlugins("", names, roots)

	if err != nil {
		return nil, err
	}

	enabled = withProjectPlugins(enabled, files)

	// Every plugin of the roots tells an anchor to a plugin that the
	// project does not enable from a typo.
	every, err := enabledPlugins("", allPlugins(roots), roots)

	if err != nil {
		return nil, err
	}

	known := map[string]bool{}

	for _, command := range builtinSteps.Commands() {
		known[command] = true
	}

	var manifests []*extension.Manifest
	var problems []AnchorProblem

	for _, plugin := range enabled {
		manifest, err := plugin.manifest()

		if err != nil {
			return nil, err
		}

		if manifest == nil {
			continue
		}

		if problem := missingSettings(plugin, manifest, files); problem != "" {
			problems = append(problems, AnchorProblem{manifest.Path, -1, true, problem})
		}

		manifests = append(manifests, manifest)

		for name := range manifest.Commands {
			known[extension.CommandName(name)] = true
		}
	}

	for _, plugin := range every {
		if plugin.directory == "" {
			continue
		}

		files, _ := filepath.Glob(filepath.Join(plugin.directory, "*-[0-9][0-9]"))

		for _, file := range files {
			name := filepath.Base(file)
			known[name[:len(name)-3]] = true
		}
	}

	workflows := map[string]bool{}

	for _, manifest := range manifests {
		for index, step := range manifest.Steps {
			command := extension.CommandName(step.Workflow)

			if slices.ContainsFunc(
				goWorkflows,
				func(name string) bool { return extension.CommandName(name) == command },
			) {
				continue
			}

			if !known[command] {
				problems = append(problems, AnchorProblem{
					manifest.Path,
					index,
					true,
					fmt.Sprintf(
						"workflow %q is not a built-in command or a command of an enabled extension, so the step never runs",
						step.Workflow,
					),
				})

				continue
			}

			workflows[command] = true
		}
	}

	for _, command := range slices.Sorted(maps.Keys(workflows)) {
		found, err := checkWorkflowAnchors(command, enabled, every, manifests)

		if err != nil {
			return nil, err
		}

		problems = append(problems, found...)
	}

	slices.SortStableFunc(problems, func(a, b AnchorProblem) int {
		return cmp.Or(strings.Compare(a.Manifest, b.Manifest), cmp.Compare(a.Step, b.Step))
	})

	return problems, nil
}

// checkWorkflowAnchors places the steps of the manifests in the workflow
// of command in turn, so steps can be anchored to steps of extensions
// placed before them, as in the planner.
func checkWorkflowAnchors(
	command string,
	enabled, every []enabledPlugin,
	manifests []*extension.Manifest,
) ([]AnchorProblem, error) {
	stages, err := workflowStages(command, enabled)

	if err != nil {
		return nil, err
	}

	all, err := workflowStages(command, every)

	if err != nil {
		return nil, err
	}

	var problems []AnchorProblem

	for _, manifest := range manifests {
		// Problems of the other items are found when a command runs.
		_ = placeExtensionItems(&stages, command, manifest)

		for _, index := range manifest.StepsOf(command) {
			step := manifest.Steps[index]
			entry, err := extensionEntry(manifest, "steps/"+strconv.Itoa(index))

			if err != nil {
				return nil, err
			}

			anchor := step.After + step.Before
			placed := slices.Concat(stages[0], stages[1], stages[2])
			// Later steps can be anchored to this one.
			insertAtAnchor(&stages, entry, step.After, step.Before, step.Order)

			if anchor == "" ||
				slices.ContainsFunc(
					placed,
					func(entry planEntry) bool { return anchorMatches(entry, anchor) },
				) {
				continue
			}

			problem := AnchorProblem{manifest.Path, index, true, missingAnchor(command, anchor)}
			candidates := slices.Concat(all[0], all[1], all[2])
			var disabled []string

			for _, entry := range candidates {
				if anchorMatches(entry, anchor) && !slices.Contains(disabled, entry.Plugin) {
					disabled = append(disabled, entry.Plugin)
				}
			}

			switch {
			case len(disabled) > 0 && step.Order != nil:
				problem.Error = false
				problem.Message += fmt.Sprintf(
					": plugin %s is not enabled, so the step runs at order %d",
					strings.Join(disabled, ", "),
					*step.Order,
				)
			case len(disabled) > 0:
				problem.Message += fmt.Sprintf(
					": plugin %s is not enabled, so %s fails; enable the plugin or set order",
					strings.Join(disabled, ", "),
					command,
				)
			default:
				problem.Message += suggestAnchor(command, anchor, slices.Concat(placed, candidates))
			}

			problems = append(problems, problem)
		}
	}

	return problems, nil
}

// suggestAnchor names the step whose NAME, or PLUGIN/NAME for an anchor
// with a plugin, is closest to anchor, or starts with it.
func suggestAnchor(command, anchor string, entries []planEntry) string {
	best, distance := "", len(anchor)/3+1

	for _, entry := range entries {
		ref := entryName(entry)

		if strings.Contains(anchor, "/") {
			ref = entry.Plugin + "/" + ref
		}

		if candidate := extension.EditDistance(
			anchor,
			ref,
		); candidate < distance ||
			best == "" && strings.HasPrefix(ref, anchor) {
			best, distance = ref, min(candidate, distance)
		}
	}

	if best == "" {
		return "; see " + commandName() + " --plan " + command
	}

	return fmt.Sprintf("; did you mean %q?", best)
}

// allPlugins lists the plugin directories of the roots and the built-in
// plugins with Go steps.
func allPlugins(roots []string) []string {
	var names []string

	for _, root := range roots {
		items, _ := os.ReadDir(root)

		for _, item := range items {
			if item.IsDir() && !strings.HasPrefix(item.Name(), ".") {
				names = append(names, item.Name())
			}
		}
	}

	builtinSteps.Each(func(_ string, step goStep) { names = append(names, step.Plugin) })
	slices.Sort(names)

	return slices.Compact(names)
}
