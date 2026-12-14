package bridge

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ui"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// planChain finds the hooks and handlers for the command.
func (run *runtime) planChain(extensionSpecs string) error {
	_ = os.Unsetenv("TAITO_GO_CALL_CHAIN")

	// The configuration can replace the extension list.
	if current := os.Getenv(
		"taito_enabled_extensions",
	); current != strings.ReplaceAll(
		extensionSpecs,
		";",
		" ",
	) {
		extensionSpecs = current
	}

	var roots []string

	info, err := os.Stat(extensionSpecs)

	switch {
	case strings.Contains(extensionSpecs, ";") || err == nil && info.IsDir():
		roots = strings.Split(extensionSpecs, ";")
	default:
		roots = strings.Fields(extensionSpecs)
	}

	roots = append(roots, builtinPlugins())

	plugins := strings.Fields(
		os.Getenv("taito_plugins") + " " + os.Getenv("taito_global_plugins") + " basic",
	)
	configured, err := projectPlugins(os.Getenv("taito_project_path"), run.env)

	if err != nil {
		return err
	}

	var manifests []string

	for _, plugin := range configured {
		manifests = append(manifests, plugin.Manifest)
	}

	plan, err := discoverChain(run.command, run.env, plugins, roots, manifests)

	if err != nil {
		return err
	}

	settings, err := encodeSettings(configured)

	if err != nil {
		return err
	}

	chain, err := plan.full()

	if err != nil {
		return err
	}

	run.noteLegacyExtensions(chain)

	handlers := plan.command

	if run.command == "deployment-deploy" {
		dryRun, err := run.deploymentDryRun()

		if err != nil {
			return err
		}

		if dryRun {
			// Only these built-in handlers implement dry-run. Project hooks
			// and other deployment handlers can make changes even when given
			// --dry-run.
			supported := []string{
				workflow.RefPrefix + "terraform/deployment.apply",
				workflow.RefPrefix + "helm/release.deploy",
			}
			handlers = slices.DeleteFunc(slices.Clone(handlers), func(handler string) bool {
				return !slices.Contains(supported, handler)
			})

			if len(handlers) == 0 {
				writeLine(
					run.streams.Stderr,
					"ERROR: deployment dry-run requires the built-in Terraform or Helm plugin.",
				)

				return ExitStatus(1)
			}

			chain = handlers
		}
	}

	setenv("taito_enabled_plugins", strings.Join(plan.plugins, " "))
	// The process environment, like the chain, reaches the steps that run
	// in a child process, without tracing the settings in every command.
	setenv(settingsVariable, settings)
	setenv("TAITO_GO_CALL_CHAIN", strings.Join(chain, "\n"))
	setenv("taito_commands_only_chain", strings.Join(handlers, " "))
	setenv("taito_command_chain", strings.Join(chain, " "))
	setenv("taito_original_command_chain", strings.Join(chain, " "))

	return nil
}

// deploymentDryRun moves --dry-run of deployment deploy to the front of
// the parameters, and the image before it, if any, to taito_target_image.
func (run *runtime) deploymentDryRun() (bool, error) {
	var dryRun bool
	var preview []string

	for _, param := range run.params {
		switch {
		case param == "--dry-run":
			dryRun = true
		case strings.HasPrefix(param, "--dry-run="):
			writeLine(run.streams.Stderr, "ERROR: use --dry-run without a value.")
			return false, ExitStatus(1)
		default:
			preview = append(preview, param)
		}
	}

	if !dryRun {
		return false, nil
	}

	if run.params[0] != "--dry-run" {
		setenv("taito_target_image", preview[0])
		preview = preview[1:]
	}

	run.params = append([]string{"--dry-run"}, preview...)

	return true, nil
}

// builtinPlugins is the directory of the built-in plugins.
func builtinPlugins() string {
	return filepath.Join(os.Getenv("taito_cli_path"), "plugins")
}

// legacyExtensionHandler reports whether a chain entry is a handler file
// of an extension rather than a built-in step or handler.
func legacyExtensionHandler(path string) bool {
	return !strings.HasPrefix(path, workflow.RefPrefix) &&
		!strings.HasPrefix(path, extensionPrefix) &&
		!strings.HasPrefix(path, builtinPlugins()+string(filepath.Separator))
}

// noteLegacyExtensions tells once per invocation that the chain runs
// handler files of extensions, which version 2 manifests replace.
func (run *runtime) noteLegacyExtensions(chain []string) {
	if run.quiet || os.Getenv("TAITO_GO_EXTENSION_NOTICE") != "" {
		return
	}

	directories := map[string]bool{}

	for _, handler := range chain {
		if legacyExtensionHandler(handler) {
			plugin, _ := chainPlugin(handler)
			directories[filepath.Dir(plugin)] = true
		}
	}

	if len(directories) == 0 {
		return
	}

	setenv("TAITO_GO_EXTENSION_NOTICE", "shown")

	for _, directory := range slices.Sorted(maps.Keys(directories)) {
		_, _ = fmt.Fprintf(
			run.streams.Stderr,
			"NOTE: extension %s uses legacy handler files; convert it with '"+commandName()+" extension migrate %s'.\n",
			directory,
			directory,
		)
	}
}

// writePlan lists the planned steps of the command, leaving out the Go
// steps that do not apply.
func (run *runtime) writePlan() error {
	var entries []planEntry

	planned := run.step()
	hasArg := func(arg string) bool { return slices.Contains(run.params, arg) }
	// A command is implemented by a handler, by a step that runs a project
	// script for it, or by command.finish itself.
	implemented := os.Getenv("taito_commands_only_chain") != "" ||
		finishesWithoutHandler(run.command, hasArg)

	if chain := os.Getenv("TAITO_GO_CALL_CHAIN"); chain != "" {
		resolved, err := resolveChain(run.command, strings.Split(chain, "\n"))

		if err != nil {
			return err
		}

		for _, entry := range resolved {
			switch {
			case entry.Step != nil && !entry.Step.Applies(planned):
				continue
			case entry.Step != nil:
				implemented = implemented ||
					slices.Contains(implementingSteps, entry.Step.Plugin+"/"+entry.Step.Name)
				step := *entry.Step
				step.Description = step.Describe(planned)
				entry.Step = &step
			case legacyExtensionHandler(entry.Path):
				// A handler file of the command implements it; a pre or
				// post hook only runs around it.
				implemented = implemented || entry.Phase == workflow.Main
				entry.Label = "legacy extension handler"
			}

			entries = append(entries, entry)
		}
	}

	if !implemented {
		// The run would end in command.finish with the same report.
		planned.streams.Stdout = ui.Writer(planned.streams.Stdout)

		return planned.reportUnknown()
	}

	return workflow.WritePlan(run.streams.Stdout, run.command, entries)
}

// implementingSteps are the middleware steps, as PLUGIN/NAME, that can
// implement a command that no handler implements, by running a project
// script or command, or by opening a link.
var implementingSteps = []string{
	"npm/script",
	"run/commands.before",
	"run/commands.after",
	"links-global/links.open",
}

// exportRequirements tells the handlers which shared resources the chain
// needs.
func (run *runtime) exportRequirements(mode string) {
	command := run.command
	handlers := os.Getenv("taito_commands_only_chain")
	chain := os.Getenv("taito_command_chain")
	env := os.Getenv("taito_env")

	database := usesDatabase(handlers)
	setenv("taito_command_requires_database", fmt.Sprint(database))
	setenv(
		"taito_command_requires_db_proxy",
		fmt.Sprint(database && (mode != "ci" || os.Getenv("ci_disable_db_proxy") != "true")),
	)

	secrets := database || testingSecrets(command, env) ||
		slices.Contains(
			[]string{"db-proxy", "db-details", "build-prepare", "build-release"},
			command,
		)
	setenv("taito_command_requires_secrets", fmt.Sprint(secrets))

	directory := "/tmp/secrets/" + cmp.Or(os.Getenv("taito_project"), "zone") + "/" + env

	if slices.Contains([]string{"test", "util-test", "secret-export"}, command) {
		// Save secrets in the project directory for running tests.
		directory = os.Getenv("taito_project_path") + "/tmp/secrets/" + env
	}

	setenv("taito_tmp_secrets_dir", directory)

	kubernetes := strings.Contains(handlers, "kubectl/") || strings.Contains(handlers, "helm/") ||
		secrets && strings.Contains(chain, "kubectl/") ||
		os.Getenv("kubernetes_db_proxy_enabled") == "true" && strings.Contains(chain, "kubectl/") &&
			database
	setenv("taito_command_requires_kubernetes", fmt.Sprint(kubernetes))
	setenv(
		"taito_command_requires_container_registry",
		fmt.Sprint(strings.Contains(handlers, "docker/")),
	)
}
