package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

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
	"A Pulumi step runs pulumi up for the stack of the environment, with the backend of the environment\n" +
	"and the policy packs of the program, which it always checks; it fails before anything runs when a\n" +
	"pack is not installed or the environment has no backend. Pulumi shows its preview and asks unless\n" +
	"--yes is given; without a terminal, --yes is required. The program gets --image-tag as\n" +
	"TAITO_IMAGE_TAG, and no tag without it.\n\n" +
	"--dry-run runs terraform plan instead of apply, pulumi preview --diff instead of up, and renders Helm\n" +
	"releases without installing them; it skips task and compose up steps and refuses workflows with\n" +
	"teardown steps. --plan only prints the commands, and the names and server paths of the secrets that\n" +
	"compose up steps copy."

func (app *App) deployCommand() *cobra.Command {
	var options workflowOptions

	return app.command(spec{
		use:   "deploy WORKFLOW",
		short: "Run a deployment workflow",
		long: "Deploy runs the steps of a workflow of deployments.workflows in order, such as Terraform modules,\n" +
			"Helm releases, Pulumi programs, Docker Compose on a server and tasks, and stops at the first step\n" +
			"that fails.\n\n" +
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
			"# Deploy a Pulumi program in a pipeline, with the images of the commit",
			rootName+" deploy --env dev --image-tag \"$GITHUB_SHA\" --yes app",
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
		var (
			imageTag string
			yes      bool
		)

		apply := strings.HasPrefix(use, "apply ")

		return app.command(spec{
			use:     use,
			short:   short,
			long:    long,
			example: example,
			args:    cobra.ExactArgs(1),
			targets: terraformTargets,
			remote:  true,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&imageTag, "image-tag", "",
					"the image tag that the module gets, as a deployment gives it")

				if apply {
					flags.BoolVar(&yes, "yes", false,
						"apply without the confirmation of Terraform (-auto-approve)")
				}
			},
			steps: func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				for _, note := range ops.TerraformNotes(config, args[0]) {
					writeNote(app.Stderr, ui.Warn, "%s", note)
				}

				commands, err := ops.Terraform(config, args[0], cmd.Name(), imageTag)

				if err == nil && yes {
					ops.ApproveTerraform(commands)
				}

				if err == nil {
					err = app.refuseTerraformQuestion(cmd, commands)
				}

				return commands, err
			},
		})
	}

	return app.group("module", "Plan or apply a configured Terraform module",
		action(
			"plan MODULE",
			"Show the changes that Terraform would make to a module",
			"Plan runs terraform init and terraform plan in the directory of a module of deployments.terraform,\n"+
				"with its backend configs, state file and planOptions. Terraform reads the state and calls its\n"+
				"providers, but changes nothing; --plan only prints the commands. --image-tag passes an image\n"+
				"tag to the module as a deployment does.",
			examples(
				rootName+" terraform module plan --env dev app",
			),
		),
		action(
			"apply MODULE",
			"Apply the changes of a Terraform module",
			"Apply runs terraform init, the import_state script of the module when importState is set, and\n"+
				"terraform apply in the directory of a module of deployments.terraform. Terraform shows the changes\n"+
				"and asks for confirmation unless --yes is given or the applyOptions of the module include\n"+
				"-auto-approve. --image-tag passes an image tag to the module as a deployment does: as the\n"+
				"variable that imageTagVariable names, as taito_image_tag, and as the reference of each image\n"+
				"that has a repository.",
			examples(
				rootName+" terraform module apply --env dev app",
				"# Apply one module in a pipeline, with the images of the commit",
				rootName+" terraform module apply --env dev --image-tag \"$COMMIT_SHA\" --yes migrate-job",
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
