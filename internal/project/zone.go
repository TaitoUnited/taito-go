package project

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// Zone configures a directory of shared infrastructure: the cloud project or
// account, Kubernetes cluster and databases that many projects deploy into. In
// a zone directory, `taito-go zone apply`, `destroy`, `init` and `status` run the
// workflows that `deployments.lifecycle` names, with the settings at the root
// of the file: a zone has no environments. A zone without those workflows runs
// the Taito CLI 1.x zone commands through the plugins that `legacy.plugins`
// lists.
type Zone struct {
	// Name identifies the zone, for example the Google Cloud project ID.
	Name string `yaml:"name" schema:"required,pattern=zone"`
	// Provider is the cloud provider plugin family, for example `gcp` or
	// `aws`.
	Provider string `yaml:"provider" schema:"required,enum=aws|azure|do|gcp|linux|openshift|upcloud"`
	// Region is the region of the provider.
	Region string `yaml:"region,omitempty"`
	// Location is the availability zone of the provider.
	Location string `yaml:"location,omitempty"`
	// StateBucket holds the Terraform state of the zone.
	StateBucket string `yaml:"stateBucket,omitempty"`
}

var zoneName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,62}$`)

// ZoneProviders lists the provider families with zone plugins.
var ZoneProviders = []string{"aws", "azure", "do", "gcp", "linux", "openshift", "upcloud"}

func (zone *Zone) validate() error {
	if zone == nil {
		return nil
	}

	var problems []error

	if !zoneName.MatchString(zone.Name) {
		problem := fmt.Errorf(
			"zone.name %q must start with a letter and contain only lowercase letters, digits and dashes",
			zone.Name,
		)
		problems = append(problems, entry(problem, "zone", "name"))
	}

	if !slices.Contains(ZoneProviders, zone.Provider) {
		problem := fmt.Errorf("zone.provider %q is not one of %v", zone.Provider, ZoneProviders)
		problems = append(problems, entry(problem, "zone", "provider"))
	}

	return errors.Join(problems...)
}

// validateZone checks the sections a zone directory combines with.
func (data config) validateZone() error {
	if data.Zone == nil {
		return nil
	}

	var problems []error

	if (data.Legacy == nil || len(data.Legacy.Plugins) == 0) &&
		len(data.Deployments.Lifecycle) == 0 {
		problems = append(
			problems,
			entry(
				errors.New(
					"a zone requires deployments.lifecycle, the workflows of the zone commands, "+
						"or legacy.plugins, the Taito CLI 1.x zone plugins",
				),
				"zone",
			),
		)
	}

	if data.CloudRun != nil {
		problems = append(
			problems,
			entry(errors.New("a zone cannot also configure cloudRun"), "zone"),
		)
	}

	if data.Legacy != nil {
		for _, name := range zoneSettings {
			if _, found := data.Legacy.Variables[name]; found {
				problem := fmt.Errorf("set %s in the zone section instead", name)
				problems = append(problems, entry(problem, "legacy", "variables", name))
			}
		}
	}

	return errors.Join(problems...)
}

// zoneSettings are the Bash settings the zone section owns.
var zoneSettings = []string{
	"taito_type",
	"taito_zone",
	"taito_provider",
	"taito_provider_region",
	"taito_provider_zone",
	"taito_state_bucket",
}

// zoneFromVariables moves the zone settings of an imported zone
// configuration into a zone section.
func zoneFromVariables(variables map[string]string) *Zone {
	if variables["taito_type"] != "zone" {
		return nil
	}

	zone := &Zone{
		Name: variables["taito_zone"], Provider: variables["taito_provider"],
		Region: variables["taito_provider_region"], Location: variables["taito_provider_zone"],
		StateBucket: variables["taito_state_bucket"],
	}

	for _, name := range zoneSettings {
		delete(variables, name)
	}

	return zone
}

// variables returns the Bash settings of the zone.
func (zone Zone) variables() map[string]string {
	variables := map[string]string{
		"taito_type":     "zone",
		"taito_zone":     zone.Name,
		"taito_provider": zone.Provider,
	}

	for name, value := range map[string]string{
		"taito_provider_region": zone.Region,
		"taito_provider_zone":   zone.Location,
		"taito_state_bucket":    zone.StateBucket,
	} {
		if value != "" {
			variables[name] = value
		}
	}

	return variables
}

// ZoneEnvironment is the environment of the zone commands: a zone directory
// has no environments of its own.
const ZoneEnvironment = "zone"

// IsZone reports whether taito.yaml has a zone section, which makes its
// directory a zone directory.
func (file File) IsZone() bool {
	key, found := walk(file.root, []string{"zone"})

	return found && key != nil
}

// ZoneVariables returns the Bash settings of the zone, or nil without one.
func (config Effective) ZoneVariables() map[string]string {
	if config.Zone == nil {
		return nil
	}

	return config.Zone.variables()
}
