package bridge

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// Version 2 extensions add commands, steps, hooks and services to the
// workflows. They appear in the chain variables as references:
// ext:MANIFEST#command, ext:MANIFEST#steps/N and ext:MANIFEST#hooks/N.
const extensionPrefix = "ext:"

// valuesVariable holds the values that extension steps output, as a JSON
// object by EXTENSION.NAME. It is chain state, so it reaches every later
// step and the child process of taito::call_next.
const valuesVariable = "TAITO_EXTENSION_VALUES"

// settingsVariable holds the settings of the plugins of taito.yaml for the
// environment, as a JSON object by plugin name. The planner resolves them
// once per command, and the steps of the chain, also those that a child
// process runs, read them from here instead of taito.yaml.
const settingsVariable = "TAITO_EXTENSION_SETTINGS"

// unanchoredOrder places extension steps without an anchor, and hooks
// after commands, after the built-in steps.
const unanchoredOrder = 100

// manifests caches the manifests that readManifest read, with the file
// information that they were read with.
var manifests = struct {
	sync.Mutex
	byPath map[string]cachedManifest
}{byPath: map[string]cachedManifest{}}

type cachedManifest struct {
	manifest *extension.Manifest
	info     os.FileInfo
}

// readManifest reads a manifest once per process, and again when the file
// has changed since.
func readManifest(path string) (*extension.Manifest, error) {
	info, err := os.Stat(path)

	if err != nil {
		return nil, fmt.Errorf("read extension manifest: %w", err)
	}

	manifests.Lock()
	defer manifests.Unlock()

	if cached, ok := manifests.byPath[path]; ok && os.SameFile(cached.info, info) &&
		cached.info.ModTime().Equal(info.ModTime()) && cached.info.Size() == info.Size() {
		return cached.manifest, nil
	}

	manifest, err := extension.ReadManifest(path)

	if err != nil {
		return nil, err
	}

	manifests.byPath[path] = cachedManifest{manifest, info}

	return manifest, nil
}

// pluginManifest returns the version 2 manifest at path, or nil without
// one. Version 1 manifests only declare tasks.
func pluginManifest(path string) (*extension.Manifest, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}

	manifest, err := readManifest(path)

	if err != nil || manifest.Version < 2 {
		return nil, err
	}

	return manifest, nil
}

// extensionRef identifies an item of a manifest.
func extensionRef(manifest *extension.Manifest, item string) string {
	return extensionPrefix + manifest.Path + "#" + item
}

// placeExtension adds the items of a manifest that apply to command to the
// sorted stages of a chain: services and hooks first and last, a command
// as the main step, steps next to their anchors.
func placeExtension(stages *[3][]planEntry, command string, manifest *extension.Manifest) error {
	if err := placeExtensionItems(stages, command, manifest); err != nil {
		return err
	}

	for _, index := range manifest.StepsOf(command) {
		entry, err := extensionEntry(manifest, "steps/"+strconv.Itoa(index))

		if err != nil {
			return err
		}

		step := manifest.Steps[index]

		if !insertAtAnchor(stages, entry, step.After, step.Before, step.Order) {
			return fmt.Errorf(
				"%s: steps[%d]: %s; see %s --plan %s",
				manifest.Path,
				index,
				missingAnchor(command, step.After+step.Before),
				commandName(),
				command,
			)
		}
	}

	return nil
}

// placeExtensionItems places the items of a manifest other than steps.
func placeExtensionItems(
	stages *[3][]planEntry,
	command string,
	manifest *extension.Manifest,
) error {
	main := &stages[workflow.Main.Rank()]

	for _, index := range manifest.HooksOf(command) {
		entry, err := extensionEntry(manifest, "hooks/"+strconv.Itoa(index))

		if err != nil {
			return err
		}

		stage := &stages[entry.Phase.Rank()]

		switch {
		case manifest.Hooks[index].Order != nil:
			insertByOrder(stage, entry)
		case entry.Phase == workflow.After:
			*stage = append(*stage, entry)
		default:
			// Before the built-in hooks, after those of earlier extensions.
			position := slices.IndexFunc(*stage, func(candidate planEntry) bool {
				return !strings.HasPrefix(candidate.Path, extensionPrefix)
			})

			if position < 0 {
				position = len(*stage)
			}

			*stage = slices.Insert(*stage, position, entry)
		}
	}

	if name, _, ok := manifest.CommandOf(command); ok {
		if len(*main) > 0 {
			return fmt.Errorf(
				"%s: command %q is already implemented by %s",
				manifest.Path,
				name,
				(*main)[0].Ref(),
			)
		}

		entry, err := extensionEntry(manifest, "command")

		if err != nil {
			return err
		}

		*main = append(*main, entry)
	}

	for _, name := range slices.Sorted(maps.Keys(manifest.Providers.SecretStore)) {
		for _, added := range extensionSecretSteps(manifest, name) {
			if added.command != "" && added.command != command {
				continue
			}

			entry := providerEntry(manifest, name, added)
			insertByOrder(&stages[entry.Phase.Rank()], entry)
		}
	}

	return nil
}

// insertAtAnchor puts an extension step after the last or before the first
// step that matches the anchor. Steps anchored after the same step keep
// their manifest order. Without the anchor in the workflow, a step with an
// order is placed by it; other steps run after the main steps. It reports
// false for a step whose anchor is missing and that has no order.
func insertAtAnchor(
	stages *[3][]planEntry,
	entry planEntry,
	after, before string,
	order *int,
) bool {
	anchor := after + before

	for rank := range stages {
		stage := &stages[rank]
		matches := slices.IndexFunc(
			*stage,
			func(candidate planEntry) bool { return anchor != "" && anchorMatches(candidate, anchor) },
		)

		if matches < 0 {
			continue
		}

		position := matches

		if after != "" {
			for index, candidate := range *stage {
				if anchorMatches(candidate, anchor) {
					position = index + 1
				}
			}

			for position < len(*stage) && strings.HasPrefix((*stage)[position].Path, extensionPrefix) {
				position++
			}
		}

		anchored := (*stage)[matches]
		entry.Phase, entry.Order = anchored.Phase, anchored.Order
		*stage = slices.Insert(*stage, position, entry)

		return true
	}

	switch {
	case order != nil:
		entry.Order = *order
		insertByOrder(&stages[workflow.Main.Rank()], entry)
	case anchor == "":
		stages[workflow.Main.Rank()] = append(stages[workflow.Main.Rank()], entry)
	default:
		return false
	}

	return true
}

// insertByOrder puts an entry after the entries of a sorted stage whose
// order is the same or lower.
func insertByOrder(stage *[]planEntry, entry planEntry) {
	position, _ := slices.BinarySearchFunc(
		*stage,
		entry.Order,
		func(candidate planEntry, order int) int {
			return cmp.Compare(candidate.Order, order+1)
		},
	)
	*stage = slices.Insert(*stage, position, entry)
}

// anchorMatches matches a step by NAME or PLUGIN/NAME, where the name of a
// handler file is its file name, such as terraform/env-apply-25.
func anchorMatches(entry planEntry, anchor string) bool {
	name := entryName(entry)
	return anchor == name || anchor == entry.Plugin+"/"+name
}

// extensionEntry plans an item of a manifest by its reference suffix.
func extensionEntry(manifest *extension.Manifest, item string) (planEntry, error) {
	if rest, ok := strings.CutPrefix(item, secretStoreItem); ok {
		name, _, _ := strings.Cut(rest, "/")

		for _, added := range extensionSecretSteps(manifest, name) {
			if entry := providerEntry(
				manifest,
				name,
				added,
			); entry.Path == extensionRef(
				manifest,
				item,
			) {
				return entry, nil
			}
		}

		return planEntry{}, fmt.Errorf("unknown extension item %s of %s", item, manifest.Path)
	}

	kind, number, _ := strings.Cut(item, "/")
	index, err := strconv.Atoi(number)

	if err != nil {
		// A malformed number matches no item.
		index = -1
	}

	// Extension items are labelled, and anchored to, by the name of the
	// manifest, which can differ from the directory that enables it.
	plugin := manifest.Name
	step := goStep{Plugin: plugin}

	switch {
	case item == "command":
		step.Name = manifest.Name
		step.Description = "Run the command of extension " + manifest.Name
		step.Plan = extensionPlan(manifest, func(run nativeStep) extension.Executable {
			_, command, _ := manifest.CommandOf(run.getenv("taito_command"))
			return command.Executable
		})
		step.Run = func(run nativeStep) error {
			_, command, ok := manifest.CommandOf(run.getenv("taito_command"))

			if !ok {
				return fmt.Errorf(
					"%s does not implement command %s",
					manifest.Path,
					run.getenv("taito_command"),
				)
			}

			return run.runExtension(manifest, step.Name, command.Executable)
		}
	case kind == "steps" && index >= 0 && index < len(manifest.Steps):
		spec := manifest.Steps[index]
		step.Name, step.Order = spec.StepName(), unanchoredOrder
		step.When = func(run nativeStep) bool { return spec.When.Applies(run.getenv("taito_env")) }
		step.Plan = extensionPlan(
			manifest,
			func(nativeStep) extension.Executable { return spec.Executable },
		)
		step.Run = func(run nativeStep) error { return run.runExtension(manifest, step.Name, spec.Executable) }
	case kind == "hooks" && index >= 0 && index < len(manifest.Hooks):
		hook := manifest.Hooks[index]
		step.When = func(run nativeStep) bool { return hook.When.Applies(run.getenv("taito_env")) }
		step.Phase = workflow.Before

		if hook.Phase == "after" {
			step.Phase, step.Order = workflow.After, unanchoredOrder
		}

		if hook.Order != nil {
			step.Order = *hook.Order
		}

		if len(hook.Service) > 0 {
			step.Name = "service." + filepath.Base(hook.Service[0])
			step.Description = "Run " + process.QuoteArgs(hook.Service) + " until the command ends"
			step.Run = func(run nativeStep) error { return run.runService(manifest, hook) }

			break
		}

		step.Name = "hook." + filepath.Base(hook.Run[0])
		step.Plan = extensionPlan(
			manifest,
			func(nativeStep) extension.Executable { return hook.Executable },
		)
		step.Run = func(run nativeStep) error { return run.runExtension(manifest, step.Name, hook.Executable) }
	default:
		return planEntry{}, fmt.Errorf("unknown extension item %s of %s", item, manifest.Path)
	}

	ref := extensionRef(manifest, item)

	return planEntry{
		Step:   &step,
		Path:   ref,
		Plugin: plugin,
		Phase:  step.Phase,
		Order:  step.Order,
		Key:    ref,
	}, nil
}

// resolveExtension resolves a reference to an extension item.
func resolveExtension(ref string) (planEntry, error) {
	manifest, item, err := readExtensionRef(ref)

	if err != nil {
		return planEntry{}, err
	}

	return extensionEntry(manifest, item)
}

// readExtensionRef reads the manifest of a reference and returns the item
// it refers to.
func readExtensionRef(ref string) (*extension.Manifest, string, error) {
	path, item, ok := strings.Cut(strings.TrimPrefix(ref, extensionPrefix), "#")

	if !ok {
		return nil, "", fmt.Errorf("invalid extension reference %s", ref)
	}

	manifest, err := readManifest(path)

	return manifest, item, err
}

// entryName is the step name of an entry, or the file name of a handler.
func entryName(entry planEntry) string {
	if entry.Step != nil {
		return entry.Step.Name
	}

	return filepath.Base(entry.Path)
}

// BuiltinAnchors lists the main steps of a built-in command, from every
// built-in plugin, in workflow order: the steps that extension steps can be
// anchored to. plugins is the built-in plugin directory.
func BuiltinAnchors(plugins, command string) ([]extension.Anchor, error) {
	var entries []planEntry

	replaced := map[string]bool{}

	builtinSteps.Each(func(name string, step goStep) {
		if name != command || step.Phase != workflow.Main {
			return
		}

		key := filepath.Join(plugins, step.Plugin, legacyFile(command, step))
		replaced[key] = true
		entries = append(entries, workflow.Go(step, key))
	})

	files, err := filepath.Glob(filepath.Join(plugins, "*", command+"-[0-9][0-9]"))

	if err != nil {
		return nil, err
	}

	for _, file := range files {
		if !replaced[file] {
			entries = append(entries, externalEntry(file))
		}
	}

	workflow.Sort(entries)
	anchors := make([]extension.Anchor, len(entries))

	for index, entry := range entries {
		anchors[index] = extension.Anchor{
			Ref:   entry.Plugin + "/" + entryName(entry),
			Order: entry.Order,
		}
	}

	return anchors, nil
}

// BuiltinCommands lists the Taito CLI 1.x commands that the built-in
// plugins implement with Go steps, such as env-apply.
func BuiltinCommands() []string { return builtinSteps.Commands() }
