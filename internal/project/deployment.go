package project

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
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

// PulumiProgram is a Pulumi program that workflows and `taito-go pulumi
// stack preview`, `up`, `output` and `destroy` run, with the Pulumi CLI
// and the Node.js of the computer or the CI runner. Every command names
// its stack and its backend, so that it never depends on the stack that
// was selected or the backend that was logged in to earlier, and every
// preview and update checks the policy packs.
type PulumiProgram struct {
	// Directory is the directory of the program, which has its
	// `Pulumi.yaml`, relative to the project root.
	Directory string `yaml:"directory" schema:"required,pattern=relativePath"`
	// Stack is the stack of the program that the environment deploys to.
	Stack string `yaml:"stack" schema:"pattern=pulumiStack" default:"the name of the environment"`
	// Backend is where Pulumi keeps the state of the stack, such as
	// `gs://acme-dev-pulumi-state`. Taito passes it to every command as
	// `PULUMI_BACKEND_URL`. Set it for each environment: a command fails
	// without it. An environment that `extends` another gets its backend,
	// so write the name of the bucket out and not with `${env.name}`. It
	// cannot hold a password.
	Backend string `yaml:"backend"`
	// ConfigFile is the settings file of the stack, relative to
	// `directory`. Taito passes it to `pulumi preview`, `up` and `destroy`
	// as `--config-file`. An environment whose stack has no file in Git,
	// such as that of a pull request, reads the file of another stack with
	// it. Write the `stackConfigDir` of the program in the path, as in
	// `config/Pulumi.dev.yaml`.
	ConfigFile string `yaml:"configFile" schema:"pattern=relativePath" default:"Pulumi.STACK.yaml, which Pulumi finds itself"`
	// CreateStack makes Taito create the stack when it does not exist,
	// before an update or a destroy, and remove it after a destroy, for an
	// environment that comes and goes, such as that of a pull request. A
	// preview creates no stack, so it fails until the first update. The
	// stack needs a settings file that has an encryption key
	// (`encryptedkey`, or `encryptionsalt` with a passphrase): the
	// `configFile`, or its own `Pulumi.STACK.yaml`. Taito neither writes
	// nor removes a settings file. A destroy of a part of the stack, with
	// an option such as `--target`, keeps the stack. Without `createStack`
	// a missing stack is an error of Pulumi, and a destroy keeps the empty
	// stack.
	CreateStack bool `yaml:"createStack"`
	// SecretsProvider is what encrypts the secret values of a stack that
	// `createStack` creates, such as
	// `gcpkms://projects/acme-dev/locations/europe-north1/keyRings/pulumi/cryptoKeys/state`
	// or `passphrase`. It must be that of the settings file when the file
	// names one.
	SecretsProvider string `yaml:"secretsProvider" default:"the secretsprovider of the settings file of the stack"`
	// PolicyPacks are the policy packs that every `pulumi preview` and
	// `pulumi up` checks with `--policy-pack`. A name is that of an
	// npm package, which is found as Node.js finds it: in the
	// `node_modules` of the directory of the program or of a directory
	// above it. A value that starts with `./` is a directory relative to
	// the project root. A pack that is not found fails the command, and
	// the list cannot be empty. The list replaces the default, so name
	// `@taito/infra-policies` in it to keep those rules; `config validate`
	// warns about a list without it.
	PolicyPacks []string `yaml:"policyPacks" schema:"minItems=1,unique" default:"[\"@taito/infra-policies\"]"`
	// PreviewOptions are extra options of pulumi preview. A word that is
	// no option may only follow an option that takes it as its value, such
	// as `--exclude`.
	PreviewOptions []string `yaml:"previewOptions"`
	// UpOptions are extra options of pulumi up.
	UpOptions []string `yaml:"upOptions"`
	// DestroyOptions are extra options of pulumi destroy. With
	// `createStack`, an option that destroys a part of the stack or only
	// previews keeps the stack.
	DestroyOptions []string `yaml:"destroyOptions"`
}

// DefaultPolicyPack is the policy pack of a Pulumi program that names
// none.
const DefaultPolicyPack = "@taito/infra-policies"

// Packs returns the policy packs of the program.
func (program PulumiProgram) Packs() []string {
	if program.PolicyPacks == nil {
		return []string{DefaultPolicyPack}
	}

	return program.PolicyPacks
}

// pulumiStackName is a stack name that Pulumi accepts with any backend.
var pulumiStackName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`)

// pulumiManaged are the options of Pulumi that Taito sets itself, or
// that no command of Taito passes, without their dashes.
var pulumiManaged = []string{
	"s", "stack", "C", "cwd", "config-file", "policy-pack", "policy-pack-config", "y", "yes",
	"show-secrets", "remove", "secrets-provider", "non-interactive", "f", "skip-preview",
	// Pulumi saves a value of --config in the settings file, also in a
	// preview, and that file may be the one of another stack.
	"c", "config", "config-path",
	// A destroy that runs the program would need the image tag, which a
	// destroy does not get.
	"run-program",
}

// pulumiShortValues are the short options of Pulumi that take a value,
// which may follow the letter at once, as in -mfix.
const pulumiShortValues = "mptvx"

// pulumiValues are the long options of pulumi preview, up and destroy
// whose value may be the next word. Any other takes its value after =.
var pulumiValues = []string{
	"exclude", "target", "replace", "target-replace", "message", "parallel", "plan", "save-plan",
	"import-file", "color", "exec-kind", "exec-agent", "verbose", "tracing",
}

// PulumiOptions tells why a command of Taito does not take options as the
// extra options of pulumi action, or nothing. An update takes a word
// that is no option as the template of a new project, which it would
// deploy in place of the program: a word may only follow an option that
// takes it as its value.
func PulumiOptions(action string, options []string) error {
	for index, option := range options {
		if err := PulumiOption(option); err != nil {
			return err
		}

		if action == "output" || strings.HasPrefix(option, "-") && option != "--" {
			continue
		}

		if option == "--" || index == 0 || !pulumiTakesValue(options[index-1]) {
			return fmt.Errorf(
				"%q follows no option that takes it as its value: pulumi %s gets options only, "+
					"and the value of another option is written as --option=value",
				option, action,
			)
		}
	}

	return nil
}

// pulumiTakesValue tells whether the next word is the value of option.
func pulumiTakesValue(option string) bool {
	switch {
	case strings.Contains(option, "="):
		return false
	case strings.HasPrefix(option, "--"):
		return slices.Contains(pulumiValues, option[2:])
	case !strings.HasPrefix(option, "-") || len(option) < 2:
		return false
	}

	// A value that follows its letter at once, as in -mfix, ends the
	// option.
	at := strings.IndexAny(option[1:], pulumiShortValues)

	return at == len(option)-2
}

// PulumiOptionsHave tells whether options has one of the options names,
// which are written without their dashes, as itself or among the short
// options of a word such as -dt.
func PulumiOptionsHave(options []string, names ...string) bool {
	for _, option := range options {
		flag, _, _ := strings.Cut(option, "=")

		if strings.HasPrefix(flag, "--") {
			if slices.Contains(names, flag[2:]) {
				return true
			}

			continue
		}

		if !strings.HasPrefix(flag, "-") {
			continue
		}

		for _, letter := range flag[1:] {
			if slices.Contains(names, string(letter)) {
				return true
			}

			if strings.ContainsRune(pulumiShortValues, letter) {
				break
			}
		}
	}

	return false
}

// PulumiOption tells why a command of Taito does not take option as an
// extra option of Pulumi, or nothing.
func PulumiOption(option string) error {
	flag, _, _ := strings.Cut(option, "=")
	name := strings.TrimLeft(flag, "-")

	switch {
	case strings.ContainsRune(option, 0):
		return errors.New("an option contains a null byte")
	case !strings.HasPrefix(option, "-") || name == "":
		return nil
	case slices.Contains(pulumiManaged, name):
		return fmt.Errorf("the option %s is managed by Taito", flag)
	}

	if strings.HasPrefix(option, "--") {
		return nil
	}

	// Short options can be written together, as in -yf, up to one that
	// takes what follows as its value.
	for _, letter := range name {
		if slices.Contains(pulumiManaged, string(letter)) {
			return fmt.Errorf("the option %s holds one that is managed by Taito", flag)
		}

		if strings.ContainsRune(pulumiShortValues, letter) {
			break
		}
	}

	return nil
}

func (program PulumiProgram) validate(name string) error {
	entry := fmt.Sprintf("deployments.pulumi entry %q", name)

	switch {
	case !localPath(program.Directory):
		return fmt.Errorf("%s needs a directory relative to the project root", entry)
	case program.Stack != "" && !pulumiStackName.MatchString(program.Stack):
		return fmt.Errorf("%s has an invalid stack name %q", entry, program.Stack)
	case program.ConfigFile != "" && !localPath(program.ConfigFile):
		return fmt.Errorf("%s needs a configFile relative to the directory of the program", entry)
	case program.PolicyPacks != nil && len(program.PolicyPacks) == 0:
		return fmt.Errorf(
			"%s has an empty policyPacks: every preview and update checks a policy pack", entry,
		)
	case strings.ContainsAny(program.Backend, "\x00 \t\n") ||
		program.Backend != "" && !strings.Contains(program.Backend, "://"):
		return fmt.Errorf(
			"%s needs a backend that is a URL, such as gs://acme-dev-pulumi-state", entry,
		)
	case strings.ContainsAny(program.SecretsProvider, "\x00 \t\n"):
		return fmt.Errorf("%s has an invalid secretsProvider", entry)
	}

	for index, pack := range program.PolicyPacks {
		if pack == "" || strings.ContainsRune(pack, 0) || strings.HasPrefix(pack, "-") ||
			filepath.IsAbs(pack) || strings.Contains(pack, "..") ||
			slices.Contains(program.PolicyPacks[:index], pack) {
			return fmt.Errorf(
				"%s has an invalid policy pack %q: name an npm package once, or a directory "+
					"of the project as ./PATH",
				entry, pack,
			)
		}
	}

	options := map[string][]string{
		"preview": program.PreviewOptions,
		"up":      program.UpOptions,
		"destroy": program.DestroyOptions,
	}

	for _, action := range []string{"preview", "up", "destroy"} {
		if err := PulumiOptions(action, options[action]); err != nil {
			return fmt.Errorf("%s: %sOptions: %w", entry, action, err)
		}
	}

	if parsed, err := url.Parse(program.Backend); err == nil && parsed.User != nil {
		if _, secret := parsed.User.Password(); secret {
			return fmt.Errorf(
				"%s has a password in its backend, which Taito would print: leave it out of "+
					"taito.yaml",
				entry,
			)
		}
	}

	return nil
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
// `pulumi`, `compose` and `task`.
type DeploymentStep struct {
	// Terraform names a module of deployments.terraform to run.
	Terraform string `yaml:"terraform"`
	// Helm names a release of deployments.helm to run.
	Helm string `yaml:"helm"`
	// Pulumi names a program of deployments.pulumi to run.
	Pulumi string `yaml:"pulumi"`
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
	// `plan`, `destroy` or `output`, for Helm `upgrade` (the default),
	// `uninstall` or `status`, and for Pulumi `up` (the default),
	// `preview`, `destroy` or `output`. Compose and task steps take no
	// action.
	Action string `yaml:"action" schema:"enum=apply|plan|destroy|output|upgrade|uninstall|status|up|preview" default:"apply for Terraform, upgrade for Helm, up for Pulumi"`
}

// Deployments configures what `taito-go deploy` and the `taito-go environment`
// commands run.
type Deployments struct {
	// Terraform configures Terraform modules by name.
	Terraform map[string]TerraformModule `yaml:"terraform" schema:"keys=name"`
	// Helm configures Helm releases by name.
	Helm map[string]HelmRelease `yaml:"helm" schema:"keys=name"`
	// Pulumi configures Pulumi programs by name.
	Pulumi map[string]PulumiProgram `yaml:"pulumi" schema:"keys=name"`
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
	pulumiActions    = []string{"up", "preview", "destroy", "output"}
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
			config.Pulumi,
			"Pulumi program",
			[]string{"deployments", "pulumi"},
			PulumiProgram.validate,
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

		for _, target := range []string{step.Terraform, step.Helm, step.Pulumi, step.Compose, step.Task} {
			if target != "" {
				selected++
			}
		}

		if selected != 1 {
			return fmt.Errorf(
				"deployments.workflows entry %q step %d must select one Terraform module, Helm release, Pulumi program, Compose action or task",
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
		case step.Pulumi != "":
			if _, ok := config.Pulumi[step.Pulumi]; !ok {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d refers to unknown Pulumi program %q",
					name,
					index+1,
					step.Pulumi,
				)
			}

			if step.Action != "" && !slices.Contains(pulumiActions, step.Action) {
				return fmt.Errorf(
					"deployments.workflows entry %q step %d has invalid Pulumi action %q",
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

// PulumiWarnings returns a warning for each Pulumi program of an
// environment whose policyPacks leaves out the default pack: the list
// replaces the default, so that a project which adds a pack of its own
// drops the shared rules without a word.
func (file File) PulumiWarnings() []string {
	var warnings []string

	// A pattern, such as pr-*, is checked with a name that it matches.
	for _, sample := range file.Samples("") {
		config, err := file.Resolve(sample.Name)

		if err != nil {
			continue
		}

		for _, alias := range slices.Sorted(maps.Keys(config.Deployments.Pulumi)) {
			packs := config.Deployments.Pulumi[alias].Packs()

			if slices.Contains(packs, DefaultPolicyPack) {
				continue
			}

			warning := fmt.Sprintf(
				"deployments.pulumi.%s.policyPacks does not have %s, so its rules are not "+
					"checked: the list replaces the default; add the pack unless that is meant",
				alias, DefaultPolicyPack,
			)

			if sample.Entry != "" && len(file.Samples("")) > 1 {
				warning = "environment " + sample.Entry + ": " + warning
			}

			if !slices.Contains(warnings, warning) {
				warnings = append(warnings, warning)
			}
		}
	}

	return warnings
}
