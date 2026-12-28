// Package ops turns a resolved project configuration into provider requests
// and command plans. Command-line parsing and output stay in internal/cli.
package ops

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/helm"
	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/render"
	"github.com/TaitoUnited/taito-go/internal/terraform"
)

var imageTagPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

// ValidImageTag reports whether tag can be passed to deployment steps.
func ValidImageTag(tag string) bool { return imageTagPattern.MatchString(tag) }

// Terraform plans a provider operation for a configured module.
func Terraform(
	config project.Effective,
	alias, operation, imageTag string,
) ([]process.Command, error) {
	switch operation {
	case "apply", "plan", "destroy", "output":
	default:
		return nil, fmt.Errorf("unknown Terraform module action %q", operation)
	}

	module, ok := config.Deployments.Terraform[alias]

	if !ok {
		return nil, fmt.Errorf("configure Terraform module %q in %s", alias, config.Path)
	}

	files := module.Files(config.Directory, alias)
	directory := filepath.Join(config.Directory, module.Directory)

	var backend []string

	for _, path := range files.BackendConfigs {
		backend = append(backend, "-backend-config="+path)
	}

	for _, setting := range module.BackendSettings() {
		backend = append(backend, "-backend-config="+setting)
	}

	initOptions := module.InitOptions

	// A plan and a read of the outputs change nothing: an option of the
	// module for init, such as -upgrade, which rewrites the lock file, is
	// for the commands that apply.
	if operation == "plan" || operation == "output" {
		initOptions = nil
	}

	operationOptions := module.ApplyOptions

	if operation == "destroy" {
		operationOptions = module.DestroyOptions
	}

	request := terraform.Deployment{
		Directory:    directory,
		DataDir:      terraformDataDir(config),
		State:        files.State,
		LocalBackend: files.State != "" && terraform.DeclaresLocalBackend(directory),
		Backend:      backend,
		InitOptions:  initOptions,
		PlanOptions:  module.PlanOptions,
		ApplyOptions: operationOptions,
		ImportState:  module.ImportState && operation == "apply",
	}

	var options []string

	if operation == "output" {
		// terraform output runs without init, so it reads the state file
		// of the environment with -state, which is not deprecated there,
		// rather than the backend of the last init, which may be another
		// environment's.
		if files.State != "" {
			options = []string{"-state=" + files.State}
		}

		command, err := request.Action(operation, options)

		if err != nil || files.State != "" {
			return []process.Command{command}, err
		}

		// Without a state file the outputs are those of the backend that
		// the last init selected in the data directory, which may be none
		// on this computer, or one that taito.yaml has changed since. So
		// the backend of this environment is selected first, as before an
		// apply, also when it is the one that the module declares.
		commands, err := request.Initialize(true, false)

		if err != nil {
			return nil, err
		}

		return append(commands, command), nil
	}

	// A destroy deploys no image, so what reads the tag gets a placeholder,
	// which the plan prints. imageTagVariable gets only a tag that was given:
	// the module may have a default that its destroy needs.
	projectTag, placeholder := imageTag, operation == "destroy" && imageTag == ""

	if placeholder {
		projectTag = project.DestroyImageTag
	}

	environment, err := terraformVariables(config, alias, module, projectTag)

	if err != nil {
		return nil, err
	}

	if placeholder {
		environment.show(project.TaitoImageTag)
	}

	var rendered []process.File

	if settings := module.Render; settings != nil {
		// Without output the module gets the file as -var-file; with it,
		// the module reads the file itself.
		path, parents := renderedPath(config, "terraform", alias, ".tfvars.json"), renderedParents

		if settings.Output != "" {
			path, parents = filepath.Join(config.Directory, settings.Output), 0
		} else {
			options = append(options, "-var-file="+path)
		}

		file, err := renderedFile(config, projectTag, settings.Files, path, parents, render.JSON)

		if err != nil {
			return nil, fmt.Errorf("deployments.terraform.%s.render: %w", alias, err)
		}

		// A path that the project chose is not replaced when it exists.
		file.Exclusive = settings.Output != ""
		rendered = []process.File{file}
	}

	if imageTag != "" && module.ImageTagVariable != "" {
		options = append(options, "-var="+module.ImageTagVariable+"="+imageTag)
	}

	commands, err := request.Commands(operation, options)

	if err != nil {
		return nil, err
	}

	for index := range commands {
		environment.apply(&commands[index])
		commands[index].Files = rendered
	}

	return commands, nil
}

// terraformDataDir is the TF_DATA_DIR of the environment of config,
// relative to the module directory. Terraform keeps the selected backend
// there, and the module directory is one for every environment.
func terraformDataDir(config project.Effective) string {
	name := config.Environment

	if name == "" {
		name = "default"
	}

	return filepath.Join(".terraform", "taito-go", name)
}

// TerraformNotes are the deprecation notes of the module alias, such as a
// state file that is found relative to the module directory only.
func TerraformNotes(config project.Effective, alias string) []string {
	module, ok := config.Deployments.Terraform[alias]

	if !ok {
		return nil
	}

	return module.Files(config.Directory, alias).Notes
}

func helmRelease(
	config project.Effective,
	alias string,
) (helm.Release, project.HelmRelease, error) {
	// The release comes first: without it, the cluster settings do not
	// matter.
	target, ok := config.Deployments.Helm[alias]

	if !ok {
		configured := ""

		if names := slices.Sorted(maps.Keys(config.Deployments.Helm)); len(names) > 0 {
			configured = " (configured: " + strings.Join(names, ", ") + ")"
		}

		return helm.Release{}, project.HelmRelease{}, fmt.Errorf(
			"configure Helm release %q in %s%s",
			alias,
			config.Path,
			configured,
		)
	}

	if config.Kubernetes == nil {
		return helm.Release{}, project.HelmRelease{}, fmt.Errorf(
			"configure kubernetes.context and kubernetes.namespace in %s",
			config.Path,
		)
	}

	release := helm.Release{
		Context:   config.Kubernetes.Context,
		Namespace: config.Kubernetes.Namespace,
		Directory: config.Directory,
	}

	return release, target, nil
}

// HelmHistory lists the revisions of the release with the given alias.
func HelmHistory(config project.Effective, alias string) ([]process.Command, error) {
	release, target, err := helmRelease(config, alias)

	if err != nil {
		return nil, err
	}

	return release.Commands("history", []string{target.Name})
}

// HelmRollback rolls the release back to revision.
func HelmRollback(config project.Effective, alias, revision string) ([]process.Command, error) {
	release, target, err := helmRelease(config, alias)

	if err != nil {
		return nil, err
	}

	if number, err := strconv.ParseUint(revision, 10, 32); err != nil || number == 0 {
		return nil, fmt.Errorf("invalid Helm revision %q", revision)
	}

	return release.Commands("rollback", []string{target.Name, revision})
}

// HelmExtra are values files that a command adds to those of a release,
// as absolute paths, such as those of deploy --values and --render.
type HelmExtra struct {
	// Values are passed to Helm as they are, after the rendered file.
	Values []string
	// Render are rendered with the files of render.files of the release,
	// after them, into its rendered file; a release without render gets
	// one of these files alone.
	Render []string
}

// HelmUpgrade installs or upgrades the release. A dry run renders the
// release on the client. The values files are, in order, those of values,
// the rendered file, and the Values of extra, so that the later win.
func HelmUpgrade(
	config project.Effective,
	alias string,
	dryRun bool,
	imageTag string,
	extra HelmExtra,
) ([]process.Command, error) {
	release, target, err := helmRelease(config, alias)

	if err != nil {
		return nil, err
	}

	var options []string

	if dryRun {
		options = append(options, "--dry-run=client", "--hide-secret")
	}

	if target.Install {
		options = append(options, "--install")
	}

	if target.Wait {
		options = append(options, "--wait")
	}

	if target.SkipCRDs {
		options = append(options, "--skip-crds")
	}

	// A dry run on the client applies nothing, so it has no conflicts.
	if target.ForceConflicts && !dryRun {
		options = append(options, "--force-conflicts")
	}

	for _, file := range target.Values {
		options = append(options, "--values", filepath.Join(config.Directory, file))
	}

	var rendered []process.File

	if target.Render != nil || len(extra.Render) > 0 {
		var files []string

		if target.Render != nil {
			files = target.Render.Files
		}

		path := renderedPath(config, "helm", alias, ".yaml")
		file, err := renderedFile(
			config,
			imageTag,
			slices.Concat(files, extra.Render),
			path,
			renderedParents,
			render.YAML,
		)

		if err != nil {
			setting := "deployments.helm." + alias + ".render"

			switch {
			case target.Render == nil:
				setting = "--render"
			case len(extra.Render) > 0:
				setting += " and --render"
			}

			return nil, fmt.Errorf("%s: %w", setting, err)
		}

		rendered = []process.File{file}

		options = append(options, "--values", path)
	}

	for _, file := range extra.Values {
		options = append(options, "--values", file)
	}

	if imageTag != "" {
		for _, path := range target.ImageTagValue {
			options = append(options, "--set-string", path+"="+imageTag)
		}
	}

	options = append(options, target.Name, filepath.Join(config.Directory, target.Chart))

	commands, err := release.Commands("upgrade", options)

	if err == nil && len(commands) > 0 {
		commands[len(commands)-1].Files = rendered
	}

	return commands, err
}

type WorkflowPlan struct {
	Steps       []WorkflowStep
	Destructive bool
	// Skipped are the numbers of the compose up steps that a dry run
	// leaves out, from 1.
	Skipped []int
	// Notes are deprecation notes of the configuration of the steps, such
	// as a Terraform state file found relative to its module directory.
	Notes []string
}

type WorkflowStep struct {
	Commands []process.Command
	// Secrets are the secrets that commands of the step read on stdin, by
	// the index of the command: the caller reads each value just before
	// its command runs.
	Secrets map[int][]SecretInput
	Task    string
	// Terraform or Helm is the alias of the module or release of a provider
	// step, and Action what the step does with it, such as "apply",
	// "plan", "output", "upgrade" or "status".
	Terraform string
	Helm      string
	// Compose is set for a compose step, whose Action is up, down or
	// status.
	Compose bool
	Action  string
	// Preflight is what the caller checks and prepares before the commands
	// of a compose step run, or nil for other steps.
	Preflight *ComposePreflight
}

// WorkflowOptions are the options of a workflow run.
type WorkflowOptions struct {
	// DryRun plans Terraform and renders Helm releases instead of applying
	// them.
	DryRun   bool
	ImageTag string
	// Compose are the variables of Docker Compose for compose steps; see
	// ComposeEnvironment.
	Compose ComposeVariables
	// Approve passes -auto-approve to terraform apply and destroy, so that
	// Terraform does not ask for the confirmation that the caller has
	// given already, such as with --yes.
	Approve bool
	// Helm are values files that every Helm upgrade step reads with those
	// of its release, such as those of deploy --values and --render.
	Helm HelmExtra
}

// approveTerraform adds -auto-approve to the terraform apply and destroy
// commands that do not have it.
func approveTerraform(commands []process.Command) {
	for index, command := range commands {
		arguments := command.Arguments

		if len(arguments) < 2 || arguments[0] != "terraform" ||
			(arguments[1] != "apply" && arguments[1] != "destroy") ||
			slices.Contains(arguments, "-auto-approve") {
			continue
		}

		commands[index].Arguments = slices.Insert(slices.Clone(arguments), 2, "-auto-approve")
	}
}

// Workflow resolves every provider step before execution begins.
func Workflow(
	config project.Effective,
	name string,
	dryRun bool,
	imageTag string,
) (WorkflowPlan, error) {
	return WorkflowWith(config, name, WorkflowOptions{DryRun: dryRun, ImageTag: imageTag})
}

// WorkflowWith is Workflow with options. A dry run leaves out the compose
// up steps, which have no preview.
func WorkflowWith(
	config project.Effective,
	name string,
	options WorkflowOptions,
) (WorkflowPlan, error) {
	dryRun, imageTag := options.DryRun, options.ImageTag
	workflow, ok := config.Deployments.Workflows[name]

	if !ok {
		return WorkflowPlan{}, fmt.Errorf(
			"configure deployment workflow %q in %s",
			name,
			config.Path,
		)
	}

	var plan WorkflowPlan

	bound, upgrades := false, false

	for i, step := range workflow {
		destructive := step.Action == "destroy" || step.Action == "uninstall" ||
			step.Compose == "down"
		plan.Destructive = plan.Destructive || destructive

		if dryRun && destructive {
			return WorkflowPlan{}, fmt.Errorf(
				"use --plan to preview workflow %q with a teardown step",
				name,
			)
		}

		var steps []process.Command
		var err error

		var (
			inputs    map[int][]SecretInput
			preflight *ComposePreflight
		)

		action := step.Action

		switch {
		case step.Terraform != "":
			if action == "" {
				action = "apply"
			}

			if dryRun && action == "apply" {
				action = "plan"
			}

			// A module gets the tag as var.taito_image_tag too.
			bound = bound || action != "output"
			steps, err = Terraform(config, step.Terraform, action, imageTag)

			if options.Approve {
				approveTerraform(steps)
			}

			for _, note := range TerraformNotes(config, step.Terraform) {
				if !slices.Contains(plan.Notes, note) {
					plan.Notes = append(plan.Notes, note)
				}
			}
		case step.Helm != "" && (step.Action == "" || step.Action == "upgrade"):
			action = "upgrade"
			bound = bound || len(config.Deployments.Helm[step.Helm].ImageTagValue) > 0 ||
				config.Deployments.Helm[step.Helm].Render != nil || len(options.Helm.Render) > 0
			upgrades = true
			steps, err = HelmUpgrade(config, step.Helm, dryRun, imageTag, options.Helm)
		case step.Helm != "":
			steps, err = helmWorkflowStep(config, step.Helm, step.Action)
		case step.Task != "":
			bound = true
		case step.Compose != "":
			action = step.Compose
			// Compose files read the tag as ${TAITO_IMAGE_TAG} too.
			bound = bound || action == "up"

			// Compose has no preview of up that changes nothing on the
			// server, such as the secrets.
			if dryRun && action == "up" {
				plan.Skipped = append(plan.Skipped, i+1)
				continue
			}

			var checks ComposePreflight

			steps, inputs, checks, err = ComposeStep(
				config,
				action,
				step.Services,
				imageTag,
				options.Compose,
			)
			preflight = &checks
		}

		if err != nil {
			return WorkflowPlan{}, fmt.Errorf("workflow %q step %d: %w", name, i+1, err)
		}

		plan.Steps = append(plan.Steps, WorkflowStep{
			Commands:  steps,
			Secrets:   inputs,
			Task:      step.Task,
			Terraform: step.Terraform,
			Helm:      step.Helm,
			Compose:   step.Compose != "",
			Action:    action,
			Preflight: preflight,
		})
	}

	if imageTag != "" && !bound {
		return WorkflowPlan{}, errors.New(
			"no step of the workflow takes an image tag: Terraform apply, plan and destroy steps, " +
				"compose up steps, tasks and rendered Helm values get it as TAITO_IMAGE_TAG, and a Helm " +
				"release in the value of imageTagValue",
		)
	}

	if len(options.Helm.Values)+len(options.Helm.Render) > 0 && !upgrades {
		return WorkflowPlan{}, fmt.Errorf(
			"workflow %q has no Helm upgrade step to read the values files",
			name,
		)
	}

	return plan, nil
}

func helmWorkflowStep(config project.Effective, alias, action string) ([]process.Command, error) {
	release, target, err := helmRelease(config, alias)

	if err != nil {
		return nil, err
	}

	if action == "uninstall" {
		return release.UninstallIfPresent(target.Name)
	}

	return release.Commands(action, []string{target.Name})
}

// Image builds (bake) or promotes the image target with the given alias.
func Image(config project.Effective, operation, alias string) (process.Command, error) {
	target, ok := config.Images[alias]

	if !ok {
		return process.Command{}, fmt.Errorf("configure image target %q in %s", alias, config.Path)
	}

	switch operation {
	case "bake":
		if target.BakeFile == "" {
			return process.Command{}, fmt.Errorf("configure a Bake file for image target %q", alias)
		}

		return ImageBake(config, alias, "")
	case "promote":
		if target.Promote == nil {
			return process.Command{}, fmt.Errorf("configure a promotion for image target %q", alias)
		}

		return image.Promotion(config.Directory, target.Promote.From, target.Promote.To)
	default:
		return process.Command{}, fmt.Errorf("unknown image operation %q", operation)
	}
}

// ImageBake builds the image target alias with docker buildx bake. A
// non-empty imageTag is passed in the environment variable that
// imageTagVariable names, which Bake reads only for a variable that the
// Bake file declares; ImageBake checks the declaration, so that the tag
// is never silently left out.
func ImageBake(config project.Effective, alias, imageTag string) (process.Command, error) {
	target, ok := config.Images[alias]

	switch {
	case !ok:
		return process.Command{}, fmt.Errorf("configure image target %q in %s", alias, config.Path)
	case target.BakeFile == "":
		return process.Command{}, fmt.Errorf("configure a Bake file for image target %q", alias)
	}

	file := filepath.Join(config.Directory, target.BakeFile)
	step := image.BakeFile(config.Directory, file, target.Builder, target.BakeTarget)

	if imageTag == "" {
		return step, nil
	}

	if !ValidImageTag(imageTag) {
		return process.Command{}, fmt.Errorf(
			"invalid image tag %q: use letters, digits, '_', '.' and '-', at most 128 characters",
			imageTag,
		)
	}

	if target.ImageTagVariable == "" {
		return process.Command{}, fmt.Errorf(
			"set images.%s.imageTagVariable to the variable of %s that holds the tag, such as TAG, "+
				"to pass --image-tag",
			alias,
			target.BakeFile,
		)
	}

	declared, err := image.BakeDeclares(file, target.ImageTagVariable)

	if err != nil {
		return process.Command{}, err
	}

	if !declared {
		return process.Command{}, fmt.Errorf(
			"%s does not declare variable %s, so Docker Bake would ignore --image-tag; "+
				"add variable \"%s\" {} to it, or change images.%s.imageTagVariable",
			target.BakeFile,
			target.ImageTagVariable,
			target.ImageTagVariable,
			alias,
		)
	}

	step.Environment = append(step.Environment, target.ImageTagVariable+"="+imageTag)

	return step, nil
}
