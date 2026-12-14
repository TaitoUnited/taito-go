package bridge

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// RunChain runs the remaining steps in the caller's working directory and
// environment. A Bash handler can continue synchronously so its exit traps,
// redirections and inherited state behave as they do with the old dispatcher.
func RunChain(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	lookupenv func(string) (string, bool),
	args []string,
) error {
	getenv := valueOf(lookupenv)
	entries, err := resolveChain(
		getenv("taito_command"),
		remainingChain(getenv("TAITO_GO_CALL_CHAIN"), getenv("taito_command_chain")),
	)

	if err != nil {
		return err
	}

	return chainExecutor(ctx, process.Use(runner), streams, lookupenv).Run(ctx, entries, args)
}

// chainExecutor runs the steps of a chain like the Bash dispatcher did:
// each step sees the remaining chain, and a handler file takes over the rest
// of the chain, continuing it with taito::call_next.
func chainExecutor(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	lookupenv func(string) (string, bool),
) *workflow.Executor[nativeStep] {
	getenv := valueOf(lookupenv)
	cli := getenv("taito_cli_path")
	state := newChainState()
	showTitle := func(entry planEntry) bool {
		return getenv("taito_quiet") != "true" &&
			(entry.Phase == workflow.Main || getenv("taito_debug") == "true")
	}
	// variables are the chain variables of a step.
	variables := func(call *workflow.Call[nativeStep]) map[string]string {
		plugin := filepath.Join(cli, "plugins", call.Entry.Plugin)

		if call.Entry.Step == nil {
			plugin, _ = chainPlugin(call.Entry.Path)
		}

		rest := workflow.Refs(call.Rest)

		return map[string]string{
			"taito_plugin_path":   plugin,
			"taito_command_chain": strings.Join(rest, " "),
			"TAITO_GO_CALL_CHAIN": strings.Join(rest, "\n"),
		}
	}
	bind := func(call *workflow.Call[nativeStep]) nativeStep {
		overrides := variables(call)
		lookup := func(name string) (string, bool) {
			if value, ok := overrides[name]; ok {
				return value, true
			}

			if value, ok := state.lookup(name); ok {
				return value, true
			}

			return lookupenv(name)
		}

		return nativeStep{
			ctx:     ctx,
			runner:  runner,
			streams: streams,
			getenv:  valueOf(lookup),
			lookup:  lookup,
			environment: environEntries(
				overrides,
			),
			args:  call.Args,
			next:  call.Continue,
			state: state,
		}
	}

	return &workflow.Executor[nativeStep]{
		Bind: bind,
		Start: func(call *workflow.Call[nativeStep], step nativeStep) {
			if showTitle(call.Entry) {
				step.title()
			}
		},
		External: func(call *workflow.Call[nativeStep]) error {
			step := bind(call)

			if showTitle(call.Entry) {
				step.title()
			}

			command := process.Bash(`exec "$@"`, call.Entry.Path).With(call.Args...)
			command.Inherited = step.variables()

			return runner.Run(ctx, command, streams)
		},
	}
}

func remainingChain(paths, display string) []string {
	if paths != "" && strings.ReplaceAll(paths, "\n", " ") == display {
		return strings.Split(paths, "\n")
	}

	// Compatibility plugins can clear or replace the flattened chain.
	return strings.Fields(display)
}

func chainPlugin(path string) (string, bool) {
	plugin := filepath.Dir(path)

	if filepath.Base(plugin) == "hooks" {
		return filepath.Dir(plugin), true
	}

	return plugin, false
}

// refPlugin returns the plugin of a chain reference: go:/PLUGIN/STEP or a
// handler file in a plugin directory. Extension items have none.
func refPlugin(ref string) string {
	if rest, ok := strings.CutPrefix(ref, workflow.RefPrefix); ok {
		plugin, _, _ := strings.Cut(rest, "/")
		return plugin
	}

	if strings.HasPrefix(ref, extensionPrefix) {
		return ""
	}

	plugin, _ := chainPlugin(ref)

	return filepath.Base(plugin)
}

// chainPlugins returns the plugins of handlers, such as the value of
// taito_commands_only_chain.
func chainPlugins(handlers string) []string {
	var plugins []string

	for _, ref := range strings.Fields(handlers) {
		if plugin := refPlugin(ref); plugin != "" {
			plugins = append(plugins, plugin)
		}
	}

	return plugins
}

// chainHasPlugin reports whether a handler of the command belongs to one
// of plugins. Names must match exactly: run is not gcp-run.
func (step nativeStep) chainHasPlugin(plugins ...string) bool {
	return slices.ContainsFunc(
		chainPlugins(step.getenv("taito_commands_only_chain")),
		func(plugin string) bool {
			return slices.Contains(plugins, plugin)
		},
	)
}

// chainHasPluginSuffix reports whether a handler of the command belongs
// to plugin suffix or to a plugin whose name ends with -suffix, as the
// PREFIX_SUFFIX settings of the run and ssh plugins select them: db is
// postgres-db and mysql-db, but not mongodb.
func (step nativeStep) chainHasPluginSuffix(suffix string) bool {
	return slices.ContainsFunc(
		chainPlugins(step.getenv("taito_commands_only_chain")),
		func(plugin string) bool {
			return pluginHasSuffix(plugin, suffix)
		},
	)
}

func pluginHasSuffix(plugin, suffix string) bool {
	return plugin == suffix || strings.HasSuffix(plugin, "-"+suffix)
}

// valueOf returns the getenv of lookupenv, where unset variables are empty.
func valueOf(lookupenv func(string) (string, bool)) func(string) string {
	return func(name string) string {
		value, _ := lookupenv(name)
		return value
	}
}
