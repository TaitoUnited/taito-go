// Package plugins runs what version 2 plugin manifests add to the Go
// commands: commands, hooks around commands, steps in the deployment
// workflows and secret stores. The compatibility runtime (internal/bridge)
// runs the same manifests in the workflows of Taito CLI 1.x commands.
package plugins

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// Plugin is a version 2 plugin of taito.yaml that applies to the resolved
// environment, with its settings for the environment.
type Plugin struct {
	Manifest *extension.Manifest
	Settings map[string]any
}

// Name is the name of the manifest, which labels the items of the plugin.
func (plugin Plugin) Name() string { return plugin.Manifest.Name }

// Load reads the version 2 manifests of the plugins that apply to the
// environment of config, in the order of plugins. Version 1 manifests
// declare only tasks, which the project package reads.
func Load(config project.Effective) ([]Plugin, error) {
	var plugins []Plugin

	for _, entry := range config.Plugins {
		manifest, err := extension.ReadManifest(entry.Manifest)

		if err != nil {
			return nil, err
		}

		if manifest.Version < 2 {
			continue
		}

		plugins = append(plugins, Plugin{Manifest: manifest, Settings: entry.Settings})
	}

	return plugins, nil
}

// Kind is what an item of a manifest is.
type Kind string

const (
	// KindHook runs before or after a command.
	KindHook Kind = "hook"
	// KindService runs in the background while a command runs.
	KindService Kind = "service"
	// KindStep runs in the deployment workflow of a command.
	KindStep Kind = "step"
	// KindCommand is a command that the plugin adds.
	KindCommand Kind = "command"
)

// Item is a hook, service, step or command of a plugin.
type Item struct {
	Plugin Plugin
	Kind   Kind
	// Name names the item in plans, in the context of the executable and
	// in the anchors of steps: the name of a step, hook.EXECUTABLE,
	// service.EXECUTABLE or the name of a command.
	Name string
	// Phase is before or after, for a hook.
	Phase string
	// After and Before are the anchor of a step.
	After, Before string
	// Index is the index of the step or hook in its manifest.
	Index      int
	Executable extension.Executable
	// Service and Ready are those of a service.
	Service []string
	Ready   *extension.Ready
}

// Ref is PLUGIN/NAME, by which steps are anchored to the item.
func (item Item) Ref() string { return item.Plugin.Name() + "/" + item.Name }

// Anchor describes where a step goes, such as "after helm", or "" for a
// step without an anchor.
func (item Item) Anchor() string {
	switch {
	case item.After != "":
		return "after " + item.After
	case item.Before != "":
		return "before " + item.Before
	}

	return ""
}

// Label describes the item for plans, such as "hook before deploy".
func (item Item) Label(command string) string {
	switch item.Kind {
	case KindHook:
		return fmt.Sprintf("hook %s, %s %s", item.Name, item.Phase, command)
	case KindService:
		return fmt.Sprintf("%s, runs until %s ends", item.Name, command)
	case KindStep:
		if anchor := item.Anchor(); anchor != "" {
			return fmt.Sprintf("step %s, %s", item.Name, anchor)
		}

		return "step " + item.Name
	default:
		return "command " + item.Name
	}
}

// Hooks returns the hooks of plugins that run around command, such as
// "environment apply", in environment: the before and after hooks, in the
// order of the plugins and of their manifests, and the services.
func Hooks(plugins []Plugin, command, environment string) (before, after, services []Item) {
	for _, plugin := range plugins {
		manifest := plugin.Manifest

		for _, index := range manifest.HooksOf(extension.CommandName(command)) {
			hook := manifest.Hooks[index]

			if !hook.When.Applies(environment) {
				continue
			}

			item := Item{
				Plugin:     plugin,
				Kind:       KindHook,
				Index:      index,
				Executable: hook.Executable,
				Phase:      "before",
			}

			switch {
			case len(hook.Service) > 0:
				item.Kind, item.Name, item.Phase = KindService, "service."+filepath.Base(
					hook.Service[0],
				), ""
				item.Service, item.Ready = hook.Service, hook.Ready
				services = append(services, item)
			case hook.Phase == "after":
				item.Name, item.Phase = "hook."+filepath.Base(hook.Run[0]), "after"
				after = append(after, item)
			default:
				item.Name = "hook." + filepath.Base(hook.Run[0])
				before = append(before, item)
			}
		}
	}

	return before, after, services
}

// Steps returns the steps of plugins that join the workflow of command,
// such as "deploy", in environment, in the order of the plugins and of
// their manifests.
func Steps(plugins []Plugin, command, environment string) []Item {
	var items []Item

	for _, plugin := range plugins {
		manifest := plugin.Manifest

		for _, index := range manifest.StepsOf(extension.CommandName(command)) {
			step := manifest.Steps[index]

			if !step.When.Applies(environment) {
				continue
			}

			items = append(items, Item{
				Plugin: plugin, Kind: KindStep, Name: step.StepName(), Index: index,
				After: step.After, Before: step.Before, Executable: step.Executable,
			})
		}
	}

	return items
}

// Command returns the command of plugins whose words start args, with
// the number of words that it takes, the longest one first.
func Command(plugins []Plugin, args []string) (Item, int, bool) {
	var (
		found Item
		size  int
	)

	for _, plugin := range plugins {
		for _, name := range slices.Sorted(maps.Keys(plugin.Manifest.Commands)) {
			words := strings.Fields(name)

			if len(words) > size && len(words) <= len(args) &&
				slices.Equal(words, args[:len(words)]) {
				command := plugin.Manifest.Commands[name]
				found, size = Item{
					Plugin:     plugin,
					Kind:       KindCommand,
					Name:       name,
					Executable: command.Executable,
				}, len(
					words,
				)
			}
		}
	}

	return found, size, size > 0
}

// Commands lists the commands of plugins, by name, with the manifest
// that declares each. Two plugins that declare the same command are an
// error.
func Commands(plugins []Plugin) (map[string]Item, error) {
	commands := map[string]Item{}

	var problems []error

	for _, plugin := range plugins {
		for _, name := range slices.Sorted(maps.Keys(plugin.Manifest.Commands)) {
			if previous, found := commands[name]; found {
				problems = append(
					problems,
					fmt.Errorf(
						"%s: command %q is already declared by %s",
						plugin.Manifest.Path,
						name,
						previous.Plugin.Manifest.Path,
					),
				)

				continue
			}

			commands[name] = Item{
				Plugin:     plugin,
				Kind:       KindCommand,
				Name:       name,
				Executable: plugin.Manifest.Commands[name].Executable,
			}
		}
	}

	return commands, errors.Join(problems...)
}
