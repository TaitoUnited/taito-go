package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// workflowHelp describes the options of the commands that run workflows.
const workflowHelp = "A workflow with a destroy, uninstall or compose down step asks for confirmation first, unless\n" +
	"--yes is given; without a terminal, --yes is required. Terraform itself asks before it applies\n" +
	"changes unless --yes is given or the applyOptions of the module include -auto-approve. --image-tag passes an image\n" +
	"tag to the steps whose module or release sets imageTagVariable or imageTagValue, and to compose\n" +
	"up steps when compose.imageTagVariable is set.\n\n" +
	"--dry-run runs terraform plan instead of apply and renders Helm releases without installing them; it\n" +
	"skips task and compose up steps and refuses workflows with teardown steps. --plan only prints the\n" +
	"commands, and the names and server paths of the secrets that compose up steps copy."

func (app *App) deployCommand() *cobra.Command {
	var options workflowOptions

	return app.command(spec{
		use:   "deploy WORKFLOW",
		short: "Run a deployment workflow",
		long: "Deploy runs the steps of a workflow of deployments.workflows in order, such as Terraform modules,\n" +
			"Helm releases, Docker Compose on a server and tasks, and stops at the first step that fails.\n\n" +
			"A compose up step copies the secrets of compose.secrets to the server of compose.host, then runs\n" +
			"docker compose pull and docker compose up --detach --remove-orphans --no-build there: the images\n" +
			"come from their registry, and the containers that changed are replaced in place.\n\n" +
			"--values and --render add values files to every Helm upgrade step of the workflow, like the values\n" +
			"and render.files settings of a release. --values passes a file to Helm as it is. --render renders\n" +
			"a file with the variables, after the render.files of the release, into its rendered file: ${NAME}\n" +
			"is replaced, $${ is a literal ${, and an unknown name is an error. Helm reads, in order, the values\n" +
			"of the release, the rendered file, and the files of --values, so that the later win, and then\n" +
			"the image tag of imageTagValue. Give an option more than once for several files, which keep their\n" +
			"order. A relative path is relative to the working directory, and the file must exist. A workflow\n" +
			"without a Helm upgrade step refuses both options.\n\n" + workflowHelp,
		example: examples(
			"# Run the app workflow of deployments.workflows in dev",
			rootName+" deploy --env dev app",
			"# Deploy a specific image tag",
			rootName+" deploy --env prod --image-tag 1.4.2 app",
			"# Print the Terraform and Helm commands without running them",
			rootName+" deploy --env dev --plan app",
			"# Override values of the Helm releases with one more values file",
			rootName+" deploy --env pr-12 --values helm/preview.yaml app",
			"# The same with a file that reads variables, such as ${TAITO_PROJECT}",
			rootName+" deploy --env pr-12 --render scripts/helm-preview.yaml app",
			"# Deploy with Docker Compose to the server of compose.host of prod",
			rootName+" deploy --env prod --yes app",
		),
		args:     cobra.ExactArgs(1),
		plan:     true,
		remote:   true,
		ownHooks: true,
		targets:  workflowTargets,
		flags: func(flags *pflag.FlagSet) {
			options.bind(flags)
			flags.StringArrayVar(
				&options.values,
				"values",
				nil,
				"add a values file to every Helm upgrade step, after those of the release; repeatable",
			)
			flags.StringArrayVar(
				&options.render,
				"render",
				nil,
				"render a values file with the variables into the rendered file of every Helm upgrade step; repeatable",
			)
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			values, err := app.valuesFiles(cmd, "--values", options.values)

			if err != nil {
				return err
			}

			rendered, err := app.valuesFiles(cmd, "--render", options.render)

			if err != nil {
				return err
			}

			options.values, options.render = values, rendered

			return app.runWorkflow(cmd, config, args[0], options, false)
		},
	})
}

// valuesFiles returns the files of an option of deploy, --values or
// --render, as absolute paths, a relative one from the working directory.
// A file that is missing, or is a directory, is a usage error.
func (app *App) valuesFiles(cmd *cobra.Command, option string, files []string) ([]string, error) {
	if len(files) == 0 {
		return nil, nil
	}

	directory, err := app.workDir()

	if err != nil {
		return nil, err
	}

	paths := make([]string, 0, len(files))

	for _, file := range files {
		if file == "" {
			return nil, usageErrorf(cmd, "%s needs a file", option)
		}

		path := file

		if !filepath.IsAbs(path) {
			path = filepath.Join(directory, path)
		}

		info, err := os.Stat(path)

		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, usageErrorf(cmd, "%s %s: no such file", option, file)
		case err != nil:
			return nil, usageErrorf(cmd, "%s %s: %w", option, file, err)
		case info.IsDir():
			return nil, usageErrorf(cmd, "%s %s is a directory, not a values file", option, file)
		}

		paths = append(paths, path)
	}

	return paths, nil
}

func (app *App) terraformCommand() *cobra.Command {
	action := func(use, short, long, example string) *cobra.Command {
		return app.command(spec{
			use:     use,
			short:   short,
			long:    long,
			example: example,
			args:    cobra.ExactArgs(1),
			targets: terraformTargets,
			remote:  true,
			steps: func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				for _, note := range ops.TerraformNotes(config, args[0]) {
					writeNote(app.Stderr, ui.Warn, "%s", note)
				}

				return ops.Terraform(config, args[0], cmd.Name(), "")
			},
		})
	}

	return app.group("module", "Plan or apply a configured Terraform module",
		action(
			"plan MODULE",
			"Show the changes that Terraform would make to a module",
			"Plan runs terraform init and terraform plan in the directory of a module of deployments.terraform,\n"+
				"with its backend configs, state file and planOptions. Terraform reads the state and calls its\n"+
				"providers, but changes nothing; --plan only prints the commands.",
			examples(
				rootName+" terraform module plan --env dev app",
			),
		),
		action(
			"apply MODULE",
			"Apply the changes of a Terraform module",
			"Apply runs terraform init, the import_state script of the module when importState is set, and\n"+
				"terraform apply in the directory of a module of deployments.terraform. Terraform shows the changes\n"+
				"and asks for confirmation unless the applyOptions of the module include -auto-approve.",
			examples(
				rootName+" terraform module apply --env dev app",
				"# Print the terraform init and apply commands only",
				rootName+" terraform module apply --env dev --plan app",
			),
		),
	)
}

func (app *App) helmCommand() *cobra.Command {
	var dryRun bool

	action := func(use, short string, args cobra.PositionalArgs, flags func(*pflag.FlagSet), example string) *cobra.Command {
		return app.command(spec{
			use:     use,
			short:   short,
			args:    args,
			flags:   flags,
			example: example,
			targets: helmTargets,
			remote:  true,
			steps: func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				switch cmd.Name() {
				case "history":
					return ops.HelmHistory(config, args[0])
				case "rollback":
					return ops.HelmRollback(config, args[0], args[1])
				default:
					return ops.HelmUpgrade(config, args[0], dryRun, "", ops.HelmExtra{})
				}
			},
		})
	}

	return app.group(
		"helm",
		"Manage a configured Helm release",
		described(
			"History lists the revisions of a release of deployments.helm with helm history, in the\n"+
				"Kubernetes namespace of the environment. It changes nothing.",
			action(
				"history RELEASE",
				"List the revisions of a Helm release",
				cobra.ExactArgs(1),
				nil,
				examples(
					rootName+" helm history --env dev app",
				),
			),
		),
		described(
			"Rollback rolls a release of deployments.helm back to an earlier revision with helm rollback.\n"+
				"'"+rootName+" helm history' lists the revisions. It does not ask for confirmation.",
			action(
				"rollback RELEASE REVISION",
				"Roll a Helm release back to a revision",
				cobra.ExactArgs(2),
				nil,
				examples(
					"# Roll back to revision 3 from helm history",
					rootName+" helm rollback --env dev app 3",
				),
			),
		),
		described(
			"Upgrade runs helm upgrade for a release of deployments.helm, with its chart, values files and\n"+
				"options, in the Kubernetes namespace of the environment. With 'install: true', it installs a release\n"+
				"that does not exist yet. --dry-run renders the release on the client without installing it. To\n"+
				"pass an image tag, use '"+rootName+" deploy' with --image-tag.",
			action(
				"upgrade RELEASE",
				"Install or upgrade a Helm release",
				cobra.ExactArgs(1),
				func(flags *pflag.FlagSet) {
					flags.BoolVar(&dryRun, "dry-run", false,
						"render the release on the client without installing it")
				},
				examples(
					rootName+" helm upgrade --env dev app",
					"# Render the release without installing it",
					rootName+" helm upgrade --env dev --dry-run app",
				),
			),
		),
	)
}

func (app *App) imageCommand() *cobra.Command {
	action := func(use, short, example string) *cobra.Command {
		return app.command(spec{
			use:     use,
			short:   short,
			example: example,
			args:    cobra.ExactArgs(1),
			targets: imageTargets,
			// Promote changes a registry; bake (below) builds locally, and
			// the Bake file decides whether it pushes.
			remote: true,
			steps: func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				step, err := ops.Image(config, cmd.Name(), args[0])

				if err != nil {
					return nil, err
				}

				return []process.Command{step}, nil
			},
		})
	}

	var imageTag string

	return app.group(
		"image",
		"Build or promote a configured container image",
		app.command(spec{
			use:   "bake TARGET",
			short: "Build an image with Docker Bake",
			long: "Bake builds an image with docker buildx bake: the bakeTarget of its bakeFile, with its builder\n" +
				"when it sets one. The Bake file decides the tags and whether the image is pushed.\n\n" +
				"--image-tag passes a tag in the environment variable that imageTagVariable of the image names,\n" +
				"such as TAG. Docker Bake reads it only for a variable that the Bake file declares, as in\n" +
				"variable \"TAG\" {}, so bake refuses a file that does not declare it.",
			example: examples(
				rootName+" image bake app",
				"# Build with the tag 1.4.2 in the variable that imageTagVariable names",
				rootName+" image bake --image-tag 1.4.2 app",
				"# Print the docker buildx bake command",
				rootName+" image bake --plan app",
			),
			args:    cobra.ExactArgs(1),
			targets: imageTargets,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&imageTag, "image-tag", "",
					"pass an image tag in the Bake variable that imageTagVariable names")
			},
			steps: func(_ *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				step, err := ops.ImageBake(config, args[0], imageTag)

				if err != nil {
					return nil, err
				}

				return []process.Command{step}, nil
			},
		}),
		described(
			"Promote copies the image at promote.from to promote.to with docker buildx imagetools create,\n"+
				"without pulling or rebuilding it, such as to release an image that was tested in another\n"+
				"environment. It changes the registry and does not ask for confirmation.",
			action("promote TARGET", "Copy a built image to its release reference", examples(
				rootName+" image promote --env prod app",
				"# Print the docker buildx imagetools command",
				rootName+" image promote --env prod --plan app",
			)),
		),
		app.command(spec{
			use:   "load FILE [FILE ...]",
			short: "Load image archives into the local Docker engine",
			long: "Load loads image archives, such as ones that docker save wrote, into the local Docker engine with\n" +
				"docker load. The paths are relative to the project root.",
			example: examples(
				rootName + " image load dist/app.tar dist/worker.tar",
			),
			args: cobra.MinimumNArgs(1),
			steps: func(_ *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				return image.LoadArchives(config.Directory, args)
			},
		}),
	)
}
