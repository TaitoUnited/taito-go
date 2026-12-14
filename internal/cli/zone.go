package cli

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// zoneLifecycle maps each zone action that runs a workflow to the key of
// deployments.lifecycle that names it: a zone is a directory whose
// lifecycle workflows provision shared infrastructure, in the environment
// zone.
var zoneLifecycle = map[string]string{
	"apply":   "apply",
	"destroy": "destroy",
	"init":    "init",
	"status":  "info",
}

// zoneHelp ends the help of the zone actions.
const zoneHelp = "A zone directory has no environments: the zone commands take no --env, and run with the settings\n" +
	"of taito.yaml as they are, in the environment zone, where ${env.name} is zone. In a zone that sets\n" +
	"no deployments.lifecycle entry for the action but lists Taito CLI 1.x zone plugins in\n" +
	"legacy.plugins, the command is the 1.x command of the compatibility runtime instead."

func (app *App) zoneCommands() []*cobra.Command {
	action := func(name, short, long string, destructive bool, example string) *cobra.Command {
		var options workflowOptions

		reads := name == "status"
		flags := options.bindRead

		switch {
		case name == "apply":
			flags = func(set *pflag.FlagSet) {
				set.BoolVar(&options.dryRun, "dry-run", false,
					"plan Terraform changes and render Helm releases without applying them")
				options.bindRead(set)
			}
		case destructive:
			long += "\n\nIt always asks for confirmation first, naming the zone, unless --yes is given; without a\n" +
				"terminal, --yes is required."
		}

		return app.command(spec{
			use:      name,
			short:    short,
			args:     cobra.NoArgs,
			plan:     true,
			json:     reads,
			flags:    flags,
			ownHooks: true,
			long:     long + "\n\n" + zoneHelp,
			example:  example,
			run: func(cmd *cobra.Command, _ []string) error {
				config, err := app.resolveZone(cmd)

				if err != nil {
					return err
				}

				key := zoneLifecycle[name]
				workflow := config.Deployments.Lifecycle[key]

				if workflow == "" {
					return fmt.Errorf(
						"configure deployments.lifecycle.%s in %s, the workflow that '"+rootName+" zone %s' runs",
						key,
						config.Path,
						name,
					)
				}

				options.target = "zone " + config.Zone.Name

				// The hooks and plugin steps of a zone command run as those
				// of the environment commands, in the environment zone.
				if app.hooks, err = app.commandPlugins(cmd, nil, config); err != nil {
					return err
				}

				defer app.hooks.close()

				return app.runWorkflow(cmd, config, workflow, options, destructive)
			},
		})
	}

	var strict bool

	doctor := app.command(spec{
		use:   "doctor",
		short: "Check the zone configuration and the tools it needs",
		long: "Doctor checks the zone directory as '" + rootName + " doctor' checks a project: that taito.yaml loads in the\n" +
			"environment zone, and where each tool that the zone needs is installed, such as terraform, helm\n" +
			"or kubectl. It changes nothing. With --strict it also checks tool versions and exits with status 1\n" +
			"on a problem.\n\n" + zoneHelp,
		example: examples(
			rootName+" zone doctor",
			rootName+" zone doctor --strict",
		),
		args: cobra.NoArgs,
		json: true,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&strict, "strict", false, "check tool versions and fail on problems")
		},
		run: func(cmd *cobra.Command, _ []string) error {
			app.cachedPlugins = true

			if _, err := app.resolveZone(cmd); err != nil {
				return err
			}

			return app.doctor(cmd.Context(), strict)
		},
	})

	return []*cobra.Command{
		action(
			"apply",
			"Create or update the infrastructure of the zone",
			"Apply runs the workflow that deployments.lifecycle.apply names, usually the Terraform modules\n"+
				"and Helm releases of the shared infrastructure: the cloud project or account, the cluster, the\n"+
				"database servers and monitoring. Terraform itself asks before it changes anything unless --yes is\n"+
				"given or the applyOptions of the module include -auto-approve.",
			false,
			examples(
				rootName+" zone apply",
				"# Preview the changes without applying them",
				rootName+" zone apply --dry-run",
				"# Show the commands",
				rootName+" zone apply --plan",
			),
		),
		action(
			"destroy",
			"Remove the infrastructure of the zone",
			"Destroy runs the workflow that deployments.lifecycle.destroy names, usually steps that uninstall\n"+
				"the Helm releases and destroy the Terraform resources of the zone. The environments of the\n"+
				"projects that run in the zone stop working.",
			true,
			examples(
				rootName+" zone destroy",
				rootName+" zone destroy --yes",
			),
		),
		action(
			"init",
			"Prepare the zone",
			"Init runs the workflow that deployments.lifecycle.init names, for one-time setup that apply\n"+
				"needs, such as a Terraform module that creates the state bucket of the zone.",
			false,
			examples(
				rootName+" zone init",
			),
		),
		action(
			"status",
			"Show the state of the zone",
			"Status runs the workflow that deployments.lifecycle.info names, usually steps that change\n"+
				"nothing, such as Terraform output and Helm status.\n\n"+workflowJSONHelp,
			false,
			examples(
				rootName+" zone status",
				rootName+" zone status --output json",
			),
		),
		doctor,
	}
}

// resolveZone resolves the zone of the working directory for a zone
// command, which takes no --env: its settings as they are, in the
// environment zone. It also makes app.resolve return them, for the checks
// of doctor.
func (app *App) resolveZone(cmd *cobra.Command) (project.Effective, error) {
	if app.env != "" {
		return project.Effective{}, usageErrorf(
			cmd,
			"a zone has no environments: run %s without --env",
			cmd.CommandPath(),
		)
	}

	file, err := app.load()

	if err != nil {
		return project.Effective{}, err
	}

	if !file.IsZone() {
		return project.Effective{}, fmt.Errorf(
			"%s is not a zone: run the zone commands in a zone directory, whose taito.yaml has a zone section",
			file.Path,
		)
	}

	config, err := file.ResolveBase(project.ZoneEnvironment)

	if err != nil {
		return project.Effective{}, err
	}

	config.Environment = project.ZoneEnvironment
	app.zone = &config

	return config, nil
}

// legacyZone reports whether args, after the global options, are a zone
// action that the zone of the working directory runs with the Taito CLI
// 1.x zone plugins: it sets no deployments.lifecycle entry for the action
// and lists plugins in legacy.plugins, or it has only taito-config.sh.
// Help and the zone doctor stay Go commands.
func (app *App) legacyZone(root *cobra.Command, args []string) bool {
	words := withoutGlobals(root, args)

	if len(words) < 2 || words[0] != "zone" ||
		slices.ContainsFunc(
			words[1:],
			func(word string) bool { return word == "-h" || word == "--help" },
		) {
		return false
	}

	key, found := zoneLifecycle[words[1]]

	if !found {
		return false
	}

	file, err := app.load()

	if errors.Is(err, project.ErrConfigNotFound) {
		directory, err := app.workDir()

		if err != nil {
			return false
		}

		_, err = os.Stat(filepath.Join(directory, project.LegacyConfigName))

		return err == nil
	}

	if err != nil || !file.IsZone() {
		return false
	}

	config, err := file.ResolveBase(project.ZoneEnvironment)

	return err == nil && config.Deployments.Lifecycle[key] == "" && config.Legacy != nil &&
		len(config.Legacy.Plugins) > 0
}

// zoneDirectoryError is the error of an environment command in a zone
// directory, whose workflows the zone command runs.
// The action of the zone command is the environment action, or zone when
// it is empty.
func zoneDirectoryError(config project.Effective, zone, action string) error {
	return fmt.Errorf(
		"%s is a zone directory, which has no environments: run '"+rootName+" zone %s' instead",
		filepath.Dir(config.Path),
		cmp.Or(zone, action),
	)
}
