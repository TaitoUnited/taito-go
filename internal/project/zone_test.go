package project

import (
	"maps"
	"strings"
	"testing"
)

const zoneConfig = `version: 1
zone:
  name: acme-zone
  provider: gcp
  region: europe-west1
  stateBucket: acme-zone-state
deployments:
  terraform:
    zone: {directory: terraform}
  workflows:
    provision:
      - terraform: zone
  lifecycle:
    apply: provision
`

func TestZoneExportsItsSettings(t *testing.T) {
	file, err := parseConfig([]byte(zoneConfig))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"taito_type": "zone", "taito_zone": "acme-zone", "taito_provider": "gcp",
		"taito_provider_region": "europe-west1", "taito_state_bucket": "acme-zone-state",
	}

	if got := config.ZoneVariables(); !maps.Equal(got, want) {
		t.Fatalf("variables = %v", got)
	}
}

func TestZoneValidation(t *testing.T) {
	for config, want := range map[string]string{
		"version: 1\nzone: {name: Acme, provider: gcp}\ndeployments: {terraform: {zone: {directory: terraform}}, workflows: {provision: [{terraform: zone}]}, lifecycle: {apply: provision}}":  `zone.name "Acme"`,
		"version: 1\nzone: {name: acme, provider: moon}\ndeployments: {terraform: {zone: {directory: terraform}}, workflows: {provision: [{terraform: zone}]}, lifecycle: {apply: provision}}": `zone.provider "moon"`,
		"version: 1\nzone: {name: acme, provider: gcp}": "requires deployments.lifecycle, the workflows of the zone commands",
		"version: 1\nzone: {name: acme, provider: gcp, nope: 1}\ndeployments: {terraform: {zone: {directory: terraform}}, workflows: {provision: [{terraform: zone}]}, lifecycle: {apply: provision}}":                                                "field nope is not allowed",
		"version: 1\nzone: {name: acme, provider: gcp}\ndeployments: {terraform: {zone: {directory: terraform}}, workflows: {provision: [{terraform: zone}]}, lifecycle: {apply: provision}}\nenvironments: {zone: {zone: {name: b, provider: gcp}}}": "cannot set zone",
	} {
		if err := check(config); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error = %v, want %q", config, err, want)
		}
	}

	if err := check(zoneConfig); err != nil {
		t.Fatal(err)
	}
}
