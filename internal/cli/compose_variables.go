package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// composeVariableWarnings lists, for each Compose file of compose.files,
// the variables that the file reads without a default and that taito.yaml
// does not set in an environment where Docker Compose runs: neither the
// variables section nor a TAITO_* value. It reads the files without
// Docker, so config validate finds them before a command warns about
// blank values. Variables that cannot be project variables, such as
// DOCKER_HOST and HOME, come from the shell and are left out.
func composeVariableWarnings(file project.File) []string {
	names := []string{project.LocalEnvironment}

	for _, sample := range file.Samples("") {
		if sample.Name != project.LocalEnvironment {
			names = append(names, sample.Name)
		}
	}

	// missing holds the environments of each file and list of names.
	type finding struct{ file, variables string }

	missing := map[finding][]string{}

	var order []finding

	for _, environment := range names {
		config, err := file.Resolve(environment)

		if err != nil || config.Compose == nil || !ops.ComposeRuns(config) {
			continue
		}

		variables := ops.ComposeEnvironment(config)

		defined := map[string]bool{project.TaitoImageTag: true}

		if config.Compose.ImageTagVariable != "" {
			defined[config.Compose.ImageTagVariable] = true
		}

		for _, entry := range slices.Concat(variables.Shown, variables.Inherited) {
			name, _, _ := strings.Cut(entry, "=")
			defined[name] = true
		}

		files := config.Compose.Files

		if len(files) == 0 {
			files = ops.DefaultComposeFiles(config.Directory)
		}

		for _, path := range files {
			data, err := os.ReadFile(filepath.Join(config.Directory, path))

			if err != nil {
				continue
			}

			required, err := compose.RequiredVariables(data)

			if err != nil {
				continue
			}

			required = slices.DeleteFunc(required, func(name string) bool {
				return defined[name] || project.VariableNameProblem(name) != ""
			})

			if len(required) == 0 {
				continue
			}

			key := finding{path, strings.Join(required, ", ")}

			if _, known := missing[key]; !known {
				order = append(order, key)
			}

			missing[key] = append(missing[key], environment)
		}
	}

	var warnings []string

	for _, key := range order {
		first, _, _ := strings.Cut(key.variables, ", ")

		warnings = append(
			warnings,
			fmt.Sprintf(
				"%s reads %s, which %s does not set for %s: define each under variables, or give it a default "+
					"in the file, such as ${%s:-}; otherwise Docker Compose takes it from the environment of "+
					"the command, or leaves it blank",
				key.file,
				key.variables,
				project.ConfigName,
				strings.Join(missing[key], ", "),
				first,
			),
		)
	}

	return warnings
}

// composeServiceProblems checks compose.services of local against the
// Compose files, as the compose commands do: a service that the files
// lack, and a port, variable or secret that both set.
func composeServiceProblems(file project.File) error {
	// Validation has reported a local that does not resolve.
	if config, resolveErr := file.Resolve(project.LocalEnvironment); resolveErr == nil {
		_, err := ops.ComposeGenerated(config)

		return err
	}

	return nil
}

// composeServiceWarnings names the environments that run Docker Compose
// on a server and have compose.services, which applies in local only.
func composeServiceWarnings(file project.File) []string {
	var environments []string

	for _, sample := range file.Samples("") {
		config, err := file.Resolve(sample.Name)

		if err == nil && config.Compose != nil && config.Compose.Host != "" &&
			len(config.Compose.Services) > 0 {
			environments = append(environments, sample.Name)
		}
	}

	if len(environments) == 0 {
		return nil
	}

	return []string{
		fmt.Sprintf(
			"compose.services is not used in %s, where Docker Compose runs on the server of compose.host: "+
				"the Compose files of a server set their secrets, ports and variables themselves",
			strings.Join(environments, ", "),
		),
	}
}
