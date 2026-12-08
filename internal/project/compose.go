package project

import (
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

var composeProjectName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Compose is the Docker Compose project of the compose commands.
type Compose struct {
	// ProjectName is the Compose project name.
	ProjectName string `yaml:"projectName" schema:"pattern=composeProject" default:"chosen by Docker Compose: COMPOSE_PROJECT_NAME or the directory name"`
	// Files are the Compose files, relative to the project root.
	Files []string `yaml:"files" schema:"items=relativePath" default:"compose.yaml or docker-compose.yml, found by Docker Compose"`
	// Targets maps target names to Compose service names. Other names are
	// used as service names as is.
	Targets map[string]string `yaml:"targets" schema:"keys=name,values=name"`
}

func (config *Compose) validate() error {
	if config == nil {
		return nil
	}

	var problems []error

	if config.ProjectName != "" && !composeProjectName.MatchString(config.ProjectName) {
		problems = append(problems, entry(errors.New("compose.projectName must begin with a lowercase letter or digit and use lowercase letters, digits, underscores, or hyphens"), "compose", "projectName"))
	}

	for _, file := range config.Files {
		if !filepath.IsLocal(file) || strings.ContainsRune(file, 0) {
			problems = append(problems, entry(fmt.Errorf("compose.files entry %q must be a path relative to the project root", file), "compose", "files"))
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Targets)) {
		if !ValidName(alias) || !ValidName(config.Targets[alias]) {
			problems = append(problems, entry(fmt.Errorf("compose.targets entry %q must map a target name to a Compose service name using letters, digits, dots, underscores, or hyphens and starting with a letter or digit", alias), "compose", "targets", alias))
		}
	}

	return errors.Join(problems...)
}
