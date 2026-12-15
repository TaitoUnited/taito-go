package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// legacyComposeFile is the Compose file of the docker-compose plugin of
// the Bash version, which runs `docker compose -f docker-compose.yaml` whatever other
// Compose files the project has.
const legacyComposeFile = "docker-compose.yaml"

// compose converts what the docker-compose plugin of the Bash version uses in local,
// the environment that it runs Compose in, to a compose section: the file
// of the plugin, and the targets of taito_containers, which the plugin
// runs as the service PROJECT-TARGET. A target whose service the file
// lacks is left out. variables are the settings of local.
func (m *migrator) compose(variables map[string]string) section {
	var plugins []any

	for _, plugin := range strings.Fields(variables["taito_plugins"]) {
		plugins = append(plugins, plugin)
	}

	if !pluginEnabled(plugins, "docker-compose", LocalEnvironment) {
		return nil
	}

	if strings.TrimSpace(variables["docker_compose_local_services"]) != "" {
		m.noteWith(
			noteDetail{guide: guideCompose},
			NoteReview,
			"compose",
			"docker_compose_local_services makes the docker-compose plugin of the Bash version run a copy of "+
				legacyComposeFile+" without those services, which the compose section cannot express; add compose by hand",
			LocalEnvironment,
		)

		return nil
	}

	data, err := os.ReadFile(filepath.Join(m.directory, legacyComposeFile))

	var document struct {
		Services map[string]any `yaml:"services"`
	}

	if err == nil {
		err = yaml.Unmarshal(data, &document)
	}

	if err != nil || len(document.Services) == 0 {
		m.noteWith(
			noteDetail{guide: guideCompose},
			NoteReview,
			"compose",
			"the docker-compose plugin of the Bash version runs "+legacyComposeFile+", which is missing or has no services; "+
				"add compose by hand",
			LocalEnvironment,
		)

		return nil
	}

	project := variables["taito_project"]
	targets := map[string]any{}

	var missing []string

	for _, target := range strings.Fields(variables["taito_containers"]) {
		service := target

		if !strings.HasPrefix(target, project+"-") {
			service = project + "-" + target
		}

		if _, found := document.Services[service]; !found || !ValidName(target) ||
			!ValidName(service) ||
			project == "" {
			missing = append(missing, target)
			continue
		}

		if service != target {
			targets[target] = service
		}
	}

	m.noteWith(
		noteDetail{
			summary: "files and targets from the docker-compose plugin",
			guide:   guideCompose,
		},
		NoteMapped,
		"compose",
		"files from the docker-compose plugin of the Bash version, which runs "+legacyComposeFile+
			", and targets from taito_containers, which it runs as the services PROJECT-TARGET of that file; the compose "+
			"commands give Docker Compose the variables section and the TAITO_* values: "+guideComposeVariables,
		LocalEnvironment,
	)

	if len(missing) > 0 {
		slices.Sort(missing)
		m.noteWith(
			noteDetail{guide: guideCompose},
			NoteReview,
			"compose.targets",
			"taito_containers lists "+joinAnd(missing)+", whose services "+legacyComposeFile+
				" lacks under the name PROJECT-TARGET; add their targets by hand",
			LocalEnvironment,
		)
	}

	if strings.TrimSpace(variables["taito_containers"]) == "" &&
		strings.TrimSpace(variables["taito_targets"]) != "" {
		m.noteWith(
			noteDetail{guide: guideCompose},
			NoteReview,
			"compose.targets",
			"taito_containers is empty, so the migration wrote no targets; map the container "+
				"targets of taito_targets to their services by hand",
			LocalEnvironment,
		)
	}

	m.composeWritten = true
	compose := section{"files": []any{legacyComposeFile}}

	if len(targets) > 0 {
		compose["targets"] = targets
	}

	return compose
}
