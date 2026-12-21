package project

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// TerraformModule is a Terraform root module that workflows and `taito-go terraform
// module plan` and `apply` run.
type TerraformModule struct {
	// Directory is the module, relative to the project root.
	Directory string `yaml:"directory" schema:"required,pattern=relativePath"`
	// State is a local state file, relative to the project root. When the
	// module declares `backend "local"`, Taito passes it to `terraform
	// init` as the `path` of that backend; otherwise as `-state` to each
	// command, which Terraform has deprecated (add `backend "local" {}` to
	// the module). Remote backends ignore it. A path that exists only
	// relative to the module `directory`, as earlier versions read it, is
	// still used, with a deprecation note.
	State string `yaml:"state" schema:"pattern=relativePath" default:"the backend of the module"`
	// BackendConfigs are backend configuration files, relative to the
	// project root, passed to `terraform init` as `-backend-config`. Paths
	// inside a file, such as the `path` of the local backend, are relative
	// to the module directory, where Terraform runs. A file that exists
	// only relative to the module `directory`, as earlier versions read it,
	// is still used, with a deprecation note.
	BackendConfigs []string `yaml:"backendConfigs" schema:"items=relativePath"`
	// Backend are settings of the backend that the module declares, by
	// name, such as `bucket` and `prefix`, passed to `terraform init` as
	// `-backend-config=NAME=VALUE` after the files of `backendConfigs`, so
	// that a backend whose settings follow the project and the environment
	// needs no file. A value is a string, a number or a boolean. Plans
	// print them: a credential of a backend belongs in the environment of
	// the command, not here.
	Backend map[string]any `yaml:"backend" schema:"keys=backendSetting"`
	// Variables are input variables of the module, by name, passed to
	// Terraform in the environment as `TF_VAR_NAME`. A string, number or
	// boolean is passed as written; a list or a mapping is passed as JSON,
	// which Terraform reads for a variable of a list, set, map or object
	// type. They win over `projectVariables` and over the `taito_*`
	// variables that Taito passes. Plans print them.
	Variables map[string]any `yaml:"variables" schema:"keys=variable"`
	// ProjectVariables names the variables of the `variables` section of
	// taito.yaml that the module gets as `TF_VAR_NAME`, under their own
	// names; `"*"` passes them all. Terraform ignores those that the
	// module does not declare.
	ProjectVariables []string `yaml:"projectVariables" schema:"unique"`
	// SecretVariables maps input variables of the module to names of
	// `secrets`. Taito reads each secret from its store when a command of
	// the module runs and passes it as `TF_VAR_NAME`; plans print `***`.
	// Declare such a variable `sensitive` in the module, and remember that
	// Terraform stores it in the state.
	SecretVariables map[string]string `yaml:"secretVariables" schema:"keys=variable,values=name"`
	// Render merges YAML files into one JSON file of values for the
	// module, with the variables of the project replaced.
	Render *TerraformRender `yaml:"render"`
	// InitOptions are extra options of terraform init, for the commands
	// that apply or destroy: a plan and a read of the outputs leave them
	// out.
	InitOptions []string `yaml:"initOptions"`
	// PlanOptions are extra options of terraform plan.
	PlanOptions []string `yaml:"planOptions"`
	// ApplyOptions are extra options of terraform apply.
	ApplyOptions []string `yaml:"applyOptions"`
	// DestroyOptions are extra options of terraform destroy.
	DestroyOptions []string `yaml:"destroyOptions"`
	// ImportState runs the `import_state` script of the module directory, if
	// there is one, after `terraform init`, except for plan.
	ImportState bool `yaml:"importState"`
	// ImageTagVariable is the Terraform variable that gets the `--image-tag`
	// of `taito-go deploy` and the `taito-go environment` commands.
	ImageTagVariable string `yaml:"imageTagVariable" schema:"pattern=variable"`
}

// TerraformRender renders values files for a Terraform module. The YAML
// files of `files` are read in order and merged: mappings merge key by
// key, and other values replace earlier ones. In their values and keys,
// `${NAME}` stands for a variable of the `variables` section or a
// `TAITO_*` value, and `$${` for a literal `${`; a name that is neither
// fails the command. An unquoted value is typed after the replacement, so
// that `replicas: ${REPLICAS}` is a number; quote it to keep a string.
type TerraformRender struct {
	// Files are the YAML files, relative to the project root, from the
	// most general to the most specific, such as `scripts/terraform.yaml`
	// and `scripts/terraform-${env.name}.yaml`. A file that does not exist
	// is skipped, but one of them must exist.
	Files []string `yaml:"files" schema:"required,minItems=1,items=relativePath"`
	// Output is where the merged JSON file is written, relative to the
	// project root, for a module that reads the file itself, such as with
	// `jsondecode(file(...))`. Without it the file is written under
	// `.taito/tmp/rendered` in the project and passed to `terraform plan`,
	// `apply` and `destroy` as `-var-file`, so that its top-level keys are
	// input variables of the module. Either way the file exists only
	// while a command of the module runs.
	Output string `yaml:"output" schema:"pattern=relativePath" default:".taito/tmp/rendered/terraform-NAME-ENV.tfvars.json, passed as -var-file"`
}

// HelmRender renders a values file for a Helm release. The YAML files of
// `files` are read in order and merged: mappings merge key by key, and
// other values replace earlier ones. In their values and keys, `${NAME}`
// stands for a variable of the `variables` section or a `TAITO_*` value,
// and `$${` for a literal `${`; a name that is neither fails the command.
// An unquoted value is typed after the replacement, so that
// `replicas: ${REPLICAS}` is a number; quote it to keep a string.
type HelmRender struct {
	// Files are the YAML files, relative to the project root, from the
	// most general to the most specific, such as `scripts/helm.yaml` and
	// `scripts/helm-${env.name}.yaml`. A file that does not exist is
	// skipped, but one of them must exist. The merged file is written
	// under `.taito/tmp/rendered` in the project while the command runs, and
	// passed to Helm after the files of `values`.
	Files []string `yaml:"files" schema:"required,minItems=1,items=relativePath"`
}

// RenderedDirectory is where the rendered values files of Terraform
// modules and Helm releases are written, relative to the project root.
const RenderedDirectory = IgnoredDirectory + "/rendered"

// HelmRelease is a Helm release that workflows and the `taito-go helm` commands
// manage, in the namespace of the `kubernetes` section.
type HelmRelease struct {
	// Name is the release name.
	Name string `yaml:"name" schema:"required,pattern=dnsLabel,maxLength=53"`
	// Chart is the chart directory, relative to the project root.
	Chart string `yaml:"chart" schema:"required,pattern=relativePath"`
	// Values are values files, relative to the project root, in the order
	// Helm reads them.
	Values []string `yaml:"values" schema:"items=relativePath"`
	// Render merges YAML files into one values file for the release, with
	// the variables of the project replaced.
	Render *HelmRender `yaml:"render"`
	// Install installs the release when it does not exist yet, with `helm
	// upgrade --install`.
	Install bool `yaml:"install"`
	// Wait waits until the resources of the release are ready.
	Wait bool `yaml:"wait"`
	// SkipCRDs leaves out the custom resource definitions of the chart.
	SkipCRDs bool `yaml:"skipCRDs"`
	// ForceConflicts lets the chart take over fields that another tool
	// owns, such as `replicas` after `taito-go kubernetes scale`, with `helm
	// upgrade --force-conflicts`. Without it Helm 4 fails on such a field.
	// It also overrides what an autoscaler or another controller has set
	// on those fields. Helm 3 does not have the option.
	ForceConflicts bool `yaml:"forceConflicts"`
	// ImageTagValue is the dot-separated chart value, such as `image.tag`,
	// that gets the `--image-tag` of `taito-go deploy` and the `taito-go
	// environment` commands, or a list of such values, such as
	// `[build.imageTag, global.build.imageTag]` for a chart whose
	// dependencies read the tag from `global`. Each gets the tag with
	// `--set-string`; without a tag none is set.
	ImageTagValue ValuePaths `yaml:"imageTagValue" schema:"pattern=valuePath"`
}

// ValuePaths are dot-separated chart values, written as one string or a
// list of strings.
type ValuePaths []string

// UnmarshalYAML reads one value path or a list of them.
func (paths *ValuePaths) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		var path string

		if err := node.Decode(&path); err != nil {
			return err
		}

		*paths = nil

		if path != "" {
			*paths = ValuePaths{path}
		}

		return nil
	}

	var list []string

	if err := node.Decode(&list); err != nil {
		return err
	}

	*paths = list

	return nil
}

// MarshalYAML writes one value path as a string, as it is usually written.
func (paths ValuePaths) MarshalYAML() (any, error) {
	if len(paths) == 1 {
		return paths[0], nil
	}

	return []string(paths), nil
}

// DeploymentStep is a step of a workflow. Set exactly one of `terraform`, `helm`,
// `compose` and `task`.
type DeploymentStep struct {
	// Terraform names a module of deployments.terraform to run.
	Terraform string `yaml:"terraform"`
	// Helm names a release of deployments.helm to run.
	Helm string `yaml:"helm"`
	// Compose runs Docker Compose with the `compose` section of the
	// environment, on the server of `compose.host`: `up` copies the secrets
	// of `compose.secrets`, pulls the images and starts the containers in
	// the background, replacing those that changed; `down` stops and
	// removes the containers, and asks for confirmation; `status` lists
	// them.
	Compose string `yaml:"compose" schema:"enum=up|down|status"`
	// Services limits a `compose: up` step to these services, by target
	// name of `compose.targets` or service name.
	Services []string `yaml:"services" schema:"items=name,unique" default:"every service of the Compose files"`
	// Task names a task to run, from `tasks` or a plugin.
	Task string `yaml:"task"`
	// Action is what the step does: for Terraform `apply` (the default),
	// `plan`, `destroy` or `output`, and for Helm `upgrade` (the default),
	// `uninstall` or `status`. Compose and task steps take no action.
	Action string `yaml:"action" schema:"enum=apply|plan|destroy|output|upgrade|uninstall|status" default:"apply for Terraform, upgrade for Helm"`
}

// Deployments configures what `taito-go deploy` and the `taito-go environment`
// commands run.
type Deployments struct {
	// Terraform configures Terraform modules by name.
	Terraform map[string]TerraformModule `yaml:"terraform" schema:"keys=name"`
	// Helm configures Helm releases by name.
	Helm map[string]HelmRelease `yaml:"helm" schema:"keys=name"`
	// Workflows are ordered lists of steps that `taito-go deploy` and the
	// `taito-go environment` commands run, by name. A workflow stops at the
	// first step that fails.
	Workflows map[string][]DeploymentStep `yaml:"workflows" schema:"keys=name,minItems=1"`
	// Lifecycle maps the `taito-go environment` commands (`apply`, `down`,
	// `destroy`, `init`, `output` and `info`) to the workflows they run.
	Lifecycle map[string]string `yaml:"lifecycle" schema:"keyenum=apply|down|destroy|init|output|info"`
}

// The actions of deployments.lifecycle and of workflow steps. The enum
// and keyenum lists of the schema tags repeat them; a test compares them.
var (
	lifecycleActions = []string{"apply", "down", "destroy", "init", "output", "info"}
	terraformActions = []string{"apply", "plan", "destroy", "output"}
	helmActions      = []string{"upgrade", "uninstall", "status"}
	composeActions   = []string{"up", "down", "status"}
)

func (config Deployments) validate() error {
	problems := []error{
		validateEach(
			config.Terraform,
			"Terraform module",
			[]string{"deployments", "terraform"},
			TerraformModule.validate,
		),
		validateEach(
			config.Helm,
			"Helm release",
			[]string{"deployments", "helm"},
			HelmRelease.validate,
		),
		validateEach(
			config.Workflows,
			"workflow",
			[]string{"deployments", "workflows"},
			config.validateWorkflow,
		),
	}

	for _, action := range slices.Sorted(maps.Keys(config.Lifecycle)) {
		path := []string{"deployments", "lifecycle", action}

		if !slices.Contains(lifecycleActions, action) {
			problems = append(
				problems,
				entry(fmt.Errorf("unknown environment action %q", action), path...),
			)
		} else if _, found := config.Workflows[config.Lifecycle[action]]; !found {
			problems = append(
				problems,
				entry(fmt.Errorf("unknown workflow %q", config.Lifecycle[action]), path...),
			)
		}
	}

	return errors.Join(problems...)
}

func (module TerraformModule) validate(name string) error {
	if !localPath(module.Directory) || module.State != "" && !localPath(module.State) {
		return fmt.Errorf(
			"deployments.terraform entry %q needs a relative directory, and a relative state path if it sets one",
			name,
		)
	}

	for _, path := range module.BackendConfigs {
		if !localPath(path) {
			return fmt.Errorf(
				"deployments.terraform entry %q has an invalid backend config path %q",
				name,
				path,
			)
		}
	}

	if module.ImageTagVariable != "" &&
		!environmentVariableName.MatchString(module.ImageTagVariable) {
		return fmt.Errorf("deployments.terraform entry %q has an invalid imageTagVariable", name)
	}

	if err := module.validateVariables(name); err != nil {
		return err
	}

	if render := module.Render; render != nil {
		if err := validateRenderFiles("deployments.terraform", name, render.Files); err != nil {
			return err
		}

		if render.Output != "" && !localPath(render.Output) {
			return fmt.Errorf(
				"deployments.terraform entry %q needs a render.output relative to the project root",
				name,
			)
		}
	}

	for _, option := range slices.Concat(module.InitOptions, module.PlanOptions, module.ApplyOptions, module.DestroyOptions) {
		flag, _, _ := strings.Cut(option, "=")

		switch strings.TrimLeft(flag, "-") {
		case "", "chdir", "state", "state-out", "backend-config":
			return fmt.Errorf(
				"deployments.terraform entry %q uses a flag managed by Taito: %s",
				name,
				flag,
			)
		}

		// A destroy is a step with action destroy, which asks first and
		// shows in a plan as what it is.
		if strings.TrimLeft(flag, "-") == "destroy" {
			return fmt.Errorf(
				"deployments.terraform entry %q has the option %s; "+
					"destroy with a workflow step that has action: destroy",
				name,
				flag,
			)
		}

		if strings.ContainsRune(option, 0) {
			return fmt.Errorf(
				"deployments.terraform entry %q has an option containing a null byte",
				name,
			)
		}
	}

	return nil
}

func (release HelmRelease) validate(name string) error {
	if !localPath(release.Chart) {
		return fmt.Errorf("deployments.helm entry %q needs a relative chart path", name)
	}

	if !validDNSLabel(release.Name, 53) {
		return fmt.Errorf(
			"deployments.helm entry %q needs a release name that is a lowercase DNS label of up to 53 characters",
			name,
		)
	}

	for _, path := range release.Values {
		if !localPath(path) {
			return fmt.Errorf("deployments.helm entry %q has an invalid values path %q", name, path)
		}
	}

	if release.Render != nil {
		if err := validateRenderFiles("deployments.helm", name, release.Render.Files); err != nil {
			return err
		}
	}

	for index, path := range release.ImageTagValue {
		for key := range strings.SplitSeq(path, ".") {
			if !ValidName(key) {
				return fmt.Errorf(
					"deployments.helm entry %q needs a dot-separated imageTagValue, not %q",
					name, path,
				)
			}
		}

		if slices.Contains(release.ImageTagValue[:index], path) {
			return fmt.Errorf("deployments.helm entry %q lists imageTagValue %q twice", name, path)
		}
	}

	return nil
}

func (config Deployments) validateWorkflow(steps []DeploymentStep, name string) error {
	if len(steps) == 0 {
		return fmt.Errorf("deployments.workflows entry %q needs at least one step", name)
	}

	for index, step := range steps {
		selected := 0

		for _, target := range []string{step.Terraform, step.Helm, step.Compose, step.Task} {
			if target != "" {
				selected++
			}
		}

		if selected != 1 {
			return fmt.Errorf(
				"deployments.workflows entry %q step %d must select one Terraform module, Helm release, Compose action or task",
				name,
				index+1,
			)
		}

		if len(step.Services) > 0 && step.Compose != "up" {
			return fmt.Errorf(
				"deployments.workflows entry %q step %d lists services, which only a compose: up step takes",
				name,
				index+1,
			)
		}

		for position, service := range step.Services {
			if !ValidName(service) || slices.Index(step.Services, service) != position {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d needs unique service names of letters, digits, dots, underscores, or hyphens",
					name,
					index+1,
				)
			}
		}

		switch {
		case step.Terraform != "":
			if _, ok := config.Terraform[step.Terraform]; !ok {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d refers to unknown Terraform module %q",
					name,
					index+1,
					step.Terraform,
				)
			}

			if step.Action != "" && !slices.Contains(terraformActions, step.Action) {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d has invalid Terraform action %q",
					name,
					index+1,
					step.Action,
				)
			}
		case step.Helm != "":
			if _, ok := config.Helm[step.Helm]; !ok {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d refers to unknown Helm release %q",
					name,
					index+1,
					step.Helm,
				)
			}

			if step.Action != "" && !slices.Contains(helmActions, step.Action) {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d has invalid Helm action %q",
					name,
					index+1,
					step.Action,
				)
			}
		case step.Compose != "":
			if !slices.Contains(composeActions, step.Compose) {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d has invalid Compose action %q (use up, down or status)",
					name,
					index+1,
					step.Compose,
				)
			}

			if step.Action != "" {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d sets action for a Compose step, which names its action in compose",
					name,
					index+1,
				)
			}
		case step.Action != "":
			return fmt.Errorf(
				"deployments.workflows entry %q step %d configures an action for a task",
				name,
				index+1,
			)
		}
	}

	return nil
}

// TerraformFiles are the state file and backend configuration files of a
// module as Terraform gets them: absolute paths, so that they do not
// depend on the module directory where Terraform runs.
type TerraformFiles struct {
	State          string
	BackendConfigs []string
	// Notes tell about paths that were found only relative to the module
	// directory, as earlier versions read them.
	Notes []string
}

// Files resolves the state and backend configuration files of the module
// named alias against projectDir, the project root. A path that does not
// exist there but exists relative to the module directory is the file of
// an older configuration, which resolved them that way: it is used, with
// a note. Otherwise, also for a state file that does not exist yet, the
// path is relative to the project root.
func (module TerraformModule) Files(projectDir, alias string) TerraformFiles {
	var files TerraformFiles

	resolve := func(setting, path string) string {
		fromRoot := filepath.Join(projectDir, path)
		fromModule := filepath.Join(projectDir, module.Directory, path)

		if fromModule == fromRoot || exists(fromRoot) || !exists(fromModule) {
			return fromRoot
		}

		files.Notes = append(
			files.Notes,
			fmt.Sprintf(
				"deployments.terraform.%s: %s %s is read relative to the module directory, "+
					"which is deprecated; write it relative to the project root, as %s",
				alias,
				setting,
				path,
				filepath.ToSlash(filepath.Join(module.Directory, path)),
			),
		)

		return fromModule
	}

	if module.State != "" {
		files.State = resolve("state", module.State)
	}

	for _, path := range module.BackendConfigs {
		files.BackendConfigs = append(files.BackendConfigs, resolve("backend config", path))
	}

	return files
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func localPath(path string) bool { return filepath.IsLocal(path) && !strings.ContainsRune(path, 0) }
