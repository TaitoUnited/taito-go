package bridge

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/render"
	"github.com/TaitoUnited/taito-go/internal/terraform"
)

// The steps of the terraform plugin, which applies the Terraform modules of
// the project in scripts/terraform and of the targets.

func terraformSteps() []commandStep {
	return []commandStep{
		newStep("deployment-deploy", "terraform", "deployment.apply", 10,
			"Apply the deployment modules, or plan them with --dry-run",
			(nativeStep).terraformDeploy),
		newStep(
			"down",
			"terraform",
			"deployment.destroy",
			10,
			"Destroy the deployment module",
			func(step nativeStep) error {
				if err := step.require("taito_target_env"); err != nil {
					return err
				}

				return step.runTerraformModules("destroy", step.getenv("taito_target_env"),
					step.deploymentModule("taito_build_image_tag=destroy"))
			},
		).when(terraformDeploys),
		newStep(
			"env-apply",
			"terraform",
			"providers.apply",
			15,
			"Apply the cloud and auth provider modules",
			func(step nativeStep) error {
				return step.terraformEnvironment("apply", step.providerModules()...)
			},
		),
		newStep(
			"env-apply",
			"terraform",
			"modules.apply",
			40,
			"Apply the environment, target and uptime modules",
			func(step nativeStep) error {
				return step.terraformEnvironment(
					"apply",
					slices.Concat(
						prefixedModules("env"),
						step.targetModules(),
						step.optionalModule("taito_uptime_provider", "-uptime"),
					)...)
			},
		),
		newStep(
			"env-destroy",
			"terraform",
			"modules.destroy",
			55,
			"Destroy the Terraform modules of the environment",
			func(step nativeStep) error {
				return step.terraformEnvironment("destroy", slices.Concat(
					[]terraformModule{
						step.deploymentModule("taito_build_image_tag=dummy"),
					},
					prefixedModules("deploy"),
					step.optionalModule(
						"taito_uptime_provider",
						"-uptime",
					),
					step.targetModules(),
					prefixedModules("env"),
					step.optionalModule(
						"taito_auth_provider",
						"-auth",
					),
					step.optionalModule("taito_provider", ""),
				)...)
			},
		),
		newStep(
			"env-init",
			"terraform",
			"provider.init",
			15,
			"Initialize the cloud provider module",
			func(step nativeStep) error {
				modules := step.optionalModule("taito_provider", "")

				for index := range modules {
					modules[index].environment = []string{
						"terraform_init_options=" + step.getenv(
							"terraform_init_options",
						) + " -upgrade",
					}
				}

				return step.terraformEnvironment("", modules...)
			},
		),
		newStep(
			"env-output",
			"terraform",
			"providers.output",
			15,
			"Show the outputs of the cloud and auth provider modules",
			func(step nativeStep) error {
				return step.terraformEnvironment("output", step.providerModules()...)
			},
		),
		newStep(
			"project-apply",
			"terraform",
			"project.apply",
			10,
			"Apply the project modules",
			func(step nativeStep) error {
				return step.terraformEnvironment("apply", prefixedModules("project")...)
			},
		),
		newStep(
			"project-destroy",
			"terraform",
			"project.destroy",
			90,
			"Destroy the project modules",
			func(step nativeStep) error {
				return step.terraformEnvironment("destroy", prefixedModules("project")...)
			},
		),
		newStep(
			"stop",
			"terraform",
			"stop.unsupported",
			10,
			"Explain that Terraform deployments are destroyed with down",
			func(step nativeStep) error {
				env := step.getenv("taito_target_env")
				step.println(
					"NOTE: '"+commandName()+" stop:"+env+"' is not supported by terraform plugin.",
					"Run '"+commandName()+" down:"+env+"' to destroy the deployments.",
					"",
				)

				return nil
			},
		).when(func(step nativeStep) bool {
			return directoryExists(step.deploymentModule().directory) && terraformDeploys(step)
		}),
	}
}

// terraformDeploys reports whether Terraform deploys the environment: no
// deployment platforms are configured, or terraform is one of them.
func terraformDeploys(step nativeStep) bool {
	platforms := step.getenv("taito_deployment_platforms")
	return platforms == "" || listed(platforms, "terraform")
}

// terraformModule is a Terraform module. Its environment overrides chain
// variables for the module.
type terraformModule struct {
	name, directory string
	environment     []string
}

// projectModule is the module name in scripts/terraform.
func projectModule(name string, environment ...string) terraformModule {
	return terraformModule{
		name:        name,
		directory:   filepath.Join("scripts", "terraform", name),
		environment: environment,
	}
}

// prefixedModules are the modules in scripts/terraform whose names start
// with prefix and a dash, in name order.
func prefixedModules(prefix string) []terraformModule {
	paths, _ := filepath.Glob(filepath.Join("scripts", "terraform", prefix+"-*"))
	modules := make([]terraformModule, len(paths))

	for index, path := range paths {
		modules[index] = projectModule(filepath.Base(path))
	}

	return modules
}

// deploymentModule is the PROVIDER-deploy module, which deploys the
// containers.
func (step nativeStep) deploymentModule(environment ...string) terraformModule {
	return projectModule(step.getenv("taito_provider")+"-deploy", environment...)
}

// optionalModule is the module named by the setting variable and suffix,
// when variable is set.
func (step nativeStep) optionalModule(variable, suffix string) []terraformModule {
	if value := step.getenv(variable); value != "" {
		return []terraformModule{projectModule(value + suffix)}
	}

	return nil
}

// providerModules are the modules of the cloud provider and the auth
// provider.
func (step nativeStep) providerModules() []terraformModule {
	return slices.Concat(
		step.optionalModule("taito_provider", ""),
		step.optionalModule("taito_auth_provider", "-auth"),
	)
}

// targetModules are the modules in the terraform directory of each target.
func (step nativeStep) targetModules() []terraformModule {
	var modules []terraformModule

	for _, target := range strings.Fields(step.getenv("taito_targets")) {
		modules = append(
			modules,
			terraformModule{name: target, directory: filepath.Join(target, "terraform")},
		)
	}

	return modules
}

// terraformEnvironment runs operation in modules for taito_env.
func (step nativeStep) terraformEnvironment(operation string, modules ...terraformModule) error {
	if err := step.require("taito_env"); err != nil {
		return err
	}

	return step.runTerraformModules(operation, step.getenv("taito_env"), modules...)
}

// runTerraformModules runs operation in each module for env, with the
// arguments of the step for output. It stops at the first failure.
func (step nativeStep) runTerraformModules(
	operation, env string,
	modules ...terraformModule,
) error {
	var args []string

	if operation == "output" {
		args = step.args
	}

	for _, module := range modules {
		if err := step.runTerraform(operation, module, env, args...); err != nil {
			return err
		}
	}

	return nil
}

// terraformDeploy applies the deployment module with the image to deploy,
// and the modules whose names start with deploy-. With --dry-run it plans
// them instead.
func (step nativeStep) terraformDeploy() error {
	operation := "apply"

	if step.first() == "--dry-run" {
		operation = "plan"
	}

	env := cmp.Or(step.getenv("taito_target_env"), step.getenv("taito_env"))

	if terraformDeploys(step) {
		image := cmp.Or(step.first(), step.getenv("taito_target_image"))

		switch {
		case image == "":
			return step.fail("image tag not given")
		case operation == "plan":
			image = cmp.Or(step.getenv("taito_target_image"), "DRY_RUN")
		default:
			image = step.untestedImage(image)
		}

		err := step.runTerraform(
			operation,
			step.deploymentModule("taito_build_image_tag="+image),
			env,
		)

		if err != nil {
			if operation == "apply" && step.ci() {
				line := "----------------------------------------------------------------------------"
				step.note(
					"",
					line,
					"Your CI/CD might not have necessary rights to execute all the changes that",
					"were required this time. Try to execute the changes manually by running the",
					"following command, and then retry the CI/CD build.",
					"",
					commandName()+" deployment deploy:"+step.getenv(
						"taito_target_env",
					)+" "+cmp.Or(
						step.first(),
						step.getenv("taito_target_image"),
					),
					"",
					line,
					"",
				)
			}

			return err
		}
	}

	return step.runTerraformModules(operation, env, prefixedModules("deploy")...)
}

// runTerraform initializes module and runs operation in it with args. An
// empty operation only initializes the module. The
// variables of scripts/terraform.yaml and scripts/terraform-ENV.yaml are
// rendered to scripts/terraform-merged.json.tmp for the module, and env
// selects the local state and the backend settings.
func (step nativeStep) runTerraform(
	operation string,
	module terraformModule,
	env string,
	args ...string,
) error {
	step = step.exporting(module.environment...)
	initOptions, options := step.getenv(
		"terraform_init_options",
	), step.getenv(
		"terraform_apply_options",
	)

	switch {
	case operation == "plan":
		initOptions, options = "", step.getenv("terraform_plan_options")
	case operation == "apply" && step.ci():
		options += " -auto-approve"
	}

	if !directoryExists(module.directory) ||
		!step.confirmed("Run terraform scripts for "+module.name, defaultYes) {
		return nil
	}

	root, err := os.Getwd()

	if err != nil {
		return err
	}

	variables := step.terraformVariables(module.directory, "./"+env+"/terraform.log")
	workspace := terraformWorkspace{
		Directory:   module.directory,
		ProjectRoot: root,
		Module:      module.name,
		Provider:    step.getenv("taito_provider"),
		Lookup:      environLookup(slices.Concat(step.environ(), variables)),
	}
	lock, err := workspace.lock()

	if err != nil {
		return err
	}

	defer lock.Close()

	merged := filepath.Join("scripts", "terraform-merged.json.tmp")

	defer os.Remove(merged)

	err = render.TerraformVariables(
		step.stderr(),
		workspace.Lookup,
		merged,
		filepath.Join("scripts", "terraform.yaml"),
		filepath.Join("scripts", "terraform-"+step.getenv("taito_target_env")+".yaml"),
	)

	if err != nil {
		return err
	}

	deployment := terraform.Deployment{
		Directory:    module.directory,
		State:        env + "/terraform.tfstate",
		InitOptions:  strings.Fields(initOptions),
		PlanOptions:  strings.Fields(options),
		ApplyOptions: strings.Fields(options),
		// Only operations that change resources import existing ones.
		ImportState: operation != "",
	}
	backend, err := workspace.backendConfig(env)

	if err != nil {
		return err
	}

	if backend != "" {
		deployment.Backend = []string{"-backend-config=" + backend}
	}

	commands, err := deployment.Commands(operation, args)

	if err != nil {
		return err
	}

	for _, command := range commands {
		command.Inherited = slices.Concat(command.Inherited, variables)

		if err := step.run(command); err != nil {
			return err
		}
	}

	return nil
}

// terraformVariables returns the variables that the Terraform commands of
// the module in directory get, like taito::export_terraform_env after
// exporting TF_LOG_PATH as logPath.
func (step nativeStep) terraformVariables(directory, logPath string) []string {
	log := "TF_LOG_PATH=" + logPath

	return append(
		[]string{log},
		terraform.LegacyEnvironment(append(step.environ(), log), directory)...)
}
