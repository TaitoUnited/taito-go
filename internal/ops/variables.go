package ops

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/render"
)

// ProjectEnvironment returns what Taito gives the files and commands of
// the project in their environment, as sorted NAME=value entries: the
// variables section of the environment and the TAITO_* values, with
// TAITO_IMAGE_TAG when imageTag is not empty. Commands take them as
// Inherited entries: plans list their names, and config explain prints
// their values.
func ProjectEnvironment(config project.Effective, imageTag string) []string {
	values := config.ProjectValues(imageTag)
	entries := make([]string, 0, len(values))

	for _, name := range slices.Sorted(maps.Keys(values)) {
		entries = append(entries, name+"="+values[name])
	}

	return entries
}

// terraformEnvironment is what the commands of a Terraform module get in
// their environment.
type terraformEnvironment struct {
	// shown are the entries that plans print: the variables setting of
	// the module as TF_VAR_ variables.
	shown []string
	// inherited are the entries whose names plans list: the project
	// environment, its TAITO_* values as lower-case TF_VAR_ variables, and
	// the variables of projectVariables.
	inherited []string
	// secrets are TF_VAR_NAME=SECRET entries of secretVariables.
	secrets []string
}

// terraformVariables returns the environment of the commands of module.
// An input variable gets its value from the first of: variables,
// secretVariables, projectVariables, and the TAITO_* values, which the
// module reads in lower case, such as var.taito_env.
func terraformVariables(
	config project.Effective,
	alias string,
	module project.TerraformModule,
	imageTag string,
) (terraformEnvironment, error) {
	var result terraformEnvironment

	set := map[string]bool{}

	for _, name := range slices.Sorted(maps.Keys(module.Variables)) {
		value, err := project.TerraformValue(module.Variables[name])

		if err != nil {
			return result, fmt.Errorf("deployments.terraform.%s.variables.%s: %w", alias, name, err)
		}

		set[name] = true

		result.shown = append(result.shown, "TF_VAR_"+name+"="+value)
	}

	for _, name := range slices.Sorted(maps.Keys(module.SecretVariables)) {
		secret := module.SecretVariables[name]

		if err := CheckSecret(config, secret); err != nil {
			return result, fmt.Errorf(
				"deployments.terraform.%s.secretVariables.%s: %w",
				alias,
				name,
				err,
			)
		}

		set[name] = true

		result.secrets = append(result.secrets, "TF_VAR_"+name+"="+secret)
	}

	result.inherited = ProjectEnvironment(config, imageTag)
	selected := module.ProjectVariables

	if slices.Contains(selected, project.AllVariables) {
		selected = slices.Sorted(maps.Keys(config.Variables))
	}

	for _, name := range selected {
		value, defined := config.Variables[name]

		if !defined {
			return result, fmt.Errorf(
				"deployments.terraform.%s.projectVariables names %s, which is not under variables",
				alias,
				name,
			)
		}

		if !set[name] {
			set[name] = true

			result.inherited = append(result.inherited, "TF_VAR_"+name+"="+value)
		}
	}

	taito := config.TaitoValues()

	if imageTag != "" {
		taito[project.TaitoImageTag] = imageTag

		for _, entry := range imageReferences(config, imageTag) {
			name, reference, _ := strings.Cut(entry, "=")
			taito[name] = reference
		}
	}

	for _, name := range slices.Sorted(maps.Keys(taito)) {
		if variable := strings.ToLower(name); !set[variable] {
			result.inherited = append(result.inherited, "TF_VAR_"+variable+"="+taito[name])
		}
	}

	return result, nil
}

// show makes plans print the value of the inherited variable name.
func (environment *terraformEnvironment) show(name string) {
	for index, entry := range environment.inherited {
		if strings.HasPrefix(entry, name+"=") {
			environment.inherited = slices.Delete(environment.inherited, index, index+1)
			environment.shown = append(environment.shown, entry)

			return
		}
	}
}

// apply adds the environment to command.
func (environment terraformEnvironment) apply(command *process.Command) {
	command.Environment = slices.Concat(command.Environment, environment.shown)
	command.Inherited = slices.Concat(command.Inherited, environment.inherited)
	command.SecretRefs = slices.Concat(command.SecretRefs, environment.secrets)
}

// renderedFile reads and merges the files of a render setting with the
// project values of config, and returns the file to write at path while
// a command runs. encode writes the merged values.
func renderedFile(
	config project.Effective,
	imageTag string,
	files []string,
	path string,
	parents int,
	encode func(map[string]any) ([]byte, error),
) (process.File, error) {
	values := config.ProjectValues(imageTag)
	sources := make([]string, len(files))

	// The files of the configuration are relative to the project, and
	// those of a command line, such as deploy --render, absolute.
	for index, file := range files {
		sources[index] = file

		if !filepath.IsAbs(file) {
			sources[index] = filepath.Join(config.Directory, file)
		}
	}

	// The value that the files read and only --image-tag sets.
	needsTag := ""
	merged, read, err := render.Values(func(name string) (string, bool) {
		value, found := values[name]

		if !found && needsTag == "" &&
			(name == project.TaitoImageTag || isImageReference(config, name)) {
			needsTag = name
		}

		return value, found
	}, sources...)

	if needsTag != "" {
		return process.File{}, fmt.Errorf(
			"the files read %s, which is set only with --image-tag: pass --image-tag TAG, the tag "+
				"of the images to deploy, to the deploy or environment command",
			needsTag,
		)
	}

	if err != nil {
		return process.File{}, err
	}

	data, err := encode(merged)

	if err != nil {
		return process.File{}, err
	}

	var skipped []string

	for _, source := range sources {
		if !slices.Contains(read, source) {
			skipped = append(skipped, source)
		}
	}

	return process.File{
		Path: path, Data: data, Sources: read, Skipped: skipped, Parents: parents,
		Root: config.Directory,
	}, nil
}

// renderedParents is the number of directories of RenderedDirectory, which
// are removed with a rendered file when they are empty: a project with
// parts of the configuration in the first of them keeps it.
var renderedParents = strings.Count(project.RenderedDirectory, "/") + 1

// renderedPath is where the rendered values of the module or release
// alias of kind are written for the environment of config.
func renderedPath(config project.Effective, kind, alias, extension string) string {
	return filepath.Join(
		config.Directory,
		filepath.FromSlash(project.RenderedDirectory),
		// One name for a module and an environment, so that a plan names
		// the file that the run writes. Two runs at once share it: each
		// removes it only while it is still the file that it wrote.
		kind+"-"+alias+"-"+config.Environment+extension,
	)
}

// TerraformVariableValues returns the input variables that the commands
// of the Terraform module alias get for config, by variable name, with
// *** for the value of a secret: what terraformVariables passes as TF_VAR_
// variables.
func TerraformVariableValues(
	config project.Effective,
	alias string,
	module project.TerraformModule,
	imageTag string,
) (map[string]string, error) {
	environment, err := terraformVariables(config, alias, module, imageTag)

	if err != nil {
		return nil, err
	}

	values := map[string]string{}

	for _, entry := range slices.Concat(environment.inherited, environment.shown) {
		if name, value, found := strings.Cut(entry, "="); found {
			if variable, passed := strings.CutPrefix(name, "TF_VAR_"); passed {
				values[variable] = value
			}
		}
	}

	for _, entry := range environment.secrets {
		if name, _, found := strings.Cut(entry, "="); found {
			values[strings.TrimPrefix(name, "TF_VAR_")] = "***"
		}
	}

	return values, nil
}
