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

		variables, err := ops.ComposeEnvironment(config, file.Environments())

		if err != nil {
			continue
		}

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
			files = defaultComposeFile(config.Directory)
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

// defaultComposeFile returns the file that Docker Compose reads in
// directory when compose.files names none: the first of its default
// names that exists.
func defaultComposeFile(directory string) []string {
	for _, name := range []string{
		"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml",
	} {
		if _, err := os.Stat(filepath.Join(directory, name)); err == nil {
			return []string{name}
		}
	}

	return nil
}
