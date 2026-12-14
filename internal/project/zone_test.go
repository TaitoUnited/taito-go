package project

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const zoneConfig = `version: 1
zone:
  name: acme-zone
  provider: gcp
  region: europe-west1
  stateBucket: acme-zone-state
legacy:
  plugins: [terraform-zone, kubectl-zone]
  variables:
    kubernetes_name: common-kube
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
		"version: 1\nzone: {name: Acme, provider: gcp}\nlegacy: {plugins: [x]}":                                                         `zone.name "Acme"`,
		"version: 1\nzone: {name: acme, provider: moon}\nlegacy: {plugins: [x]}":                                                        `zone.provider "moon"`,
		"version: 1\nzone: {name: acme, provider: gcp}":                                                                                 "requires deployments.lifecycle, the workflows of the zone commands, or legacy.plugins",
		"version: 1\nzone: {name: acme, provider: gcp, nope: 1}\nlegacy: {plugins: [x]}":                                                "field nope is not allowed",
		"version: 1\nzone: {name: acme, provider: gcp}\nlegacy: {plugins: [x], variables: {taito_zone: other}}":                         "set taito_zone in the zone section",
		"version: 1\nzone: {name: acme, provider: gcp}\nlegacy: {plugins: [x]}\nenvironments: {zone: {zone: {name: b, provider: gcp}}}": "cannot set zone",
	} {
		if err := check(config); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error = %v, want %q", config, err, want)
		}
	}

	if err := check(zoneConfig); err != nil {
		t.Fatal(err)
	}
}

func TestImportLegacyZone(t *testing.T) {
	path := filepath.Join(t.TempDir(), LegacyConfigName)
	script := "taito_type=zone\ntaito_zone=acme-zone\ntaito_provider=gcp\ntaito_provider_region=europe-west1\n" +
		"taito_plugins='terraform-zone kubectl-zone'\nkubernetes_name=common-kube\n"

	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	draft, notes, err := ImportLegacy(path)

	if err != nil || len(notes) != 0 {
		t.Fatalf("import: %v, %v", err, notes)
	}

	file, err := parseConfig(draft)

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil {
		t.Fatalf("%v\n%s", err, draft)
	}

	if config.Zone == nil || config.Zone.Name != "acme-zone" ||
		config.Zone.Region != "europe-west1" ||
		config.Legacy.Variables["kubernetes_name"] != "common-kube" ||
		config.Legacy.Variables["taito_zone"] != "" {
		t.Fatalf("draft:\n%s", draft)
	}
}
