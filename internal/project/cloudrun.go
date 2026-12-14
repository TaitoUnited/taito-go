package project

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// CloudRun selects the Google Cloud Run services of a project.
type CloudRun struct {
	// Project is the Google Cloud project of the services.
	Project string `yaml:"project" schema:"required,pattern=name"`
	// Region is the region of the services.
	Region string `yaml:"region" schema:"required,pattern=name"`
	// Targets maps target names to Cloud Run service names. `taito-go cloud-run
	// status` and `restart` without a target use every service.
	Targets map[string]string `yaml:"targets" schema:"keys=name,values=name"`
}

func (config *CloudRun) validate() error {
	if config == nil {
		return nil
	}

	var problems []error

	if !ValidName(config.Project) || !ValidName(config.Region) {
		problems = append(
			problems,
			entry(errors.New("cloudRun requires project and region"), "cloudRun"),
		)
	}

	for _, name := range slices.Sorted(maps.Keys(config.Targets)) {
		if !ValidName(name) || !ValidName(config.Targets[name]) {
			problem := fmt.Errorf("cloudRun.targets entry %q must map a target to a service name",
				name)
			problems = append(problems, entry(problem, "cloudRun", "targets", name))
		}
	}

	return errors.Join(problems...)
}

// Services uses stable alias ordering and deduplicates aliases for the same service.
func (config CloudRun) Services(target string) ([]string, error) {
	if target != "" {
		service, found := config.Targets[target]

		if !found {
			return nil, fmt.Errorf("configure Cloud Run target %q", target)
		}

		return []string{service}, nil
	}

	seen := make(map[string]bool)

	var services []string

	for _, alias := range slices.Sorted(maps.Keys(config.Targets)) {
		service := config.Targets[alias]

		if !seen[service] {
			services = append(services, service)
			seen[service] = true
		}
	}

	return services, nil
}
