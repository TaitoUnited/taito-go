package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestProjectEnvironmentRefusesUndefinedEnvironments fails closed: an
// environment that taito.yaml does not define would otherwise get the base
// configuration, that of another environment.
func TestProjectEnvironmentRefusesUndefinedEnvironments(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\nlegacy: {project: orders, variables: {db_database_name: orders_dev}}\n" +
		"environments: {dev: {}, prod: {legacy: {variables: {db_database_name: orders_prod}}}}\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	for _, environment := range []string{"dev", "prod", "local", ""} {
		var out strings.Builder

		if err := WriteProjectEnvironment(
			&out,
			[]string{directory, environment},
		); err != nil ||
			!strings.HasSuffix(out.String(), "ok\x00") {
			t.Errorf("%q: %q, %v", environment, out.String(), err)
		}
	}

	for _, environment := range []string{"pr-123", "f-login", "stag"} {
		var out strings.Builder

		err := WriteProjectEnvironment(&out, []string{directory, environment})

		if err == nil ||
			!strings.Contains(err.Error(), `environment "`+environment+`" is not defined`) ||
			!strings.Contains(err.Error(), "defined environments: dev, prod;") ||
			out.Len() != 0 {
			t.Errorf("%q: %q, %v", environment, out.String(), err)
		}
	}

	// taito-config.sh configures the 1.x commands until taito.yaml has a
	// legacy section, whatever the environment.
	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte("version: 1\nenvironments: {dev: {}}\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "taito-config.sh"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder

	if err := WriteProjectEnvironment(
		&out,
		[]string{directory, "pr-123"},
	); err != nil ||
		out.String() != "bash\x00ok\x00" {
		t.Errorf("bash source: %q, %v", out.String(), err)
	}
}

// TestProjectEnvironmentAcceptsZoneOnlyInAZone refuses the environment of
// the zone commands in a project, with or without environments, and accepts
// it in a zone directory and where taito.yaml defines it.
func TestProjectEnvironmentAcceptsZoneOnlyInAZone(t *testing.T) {
	const zone = "version: 1\nzone: {name: acme, provider: gcp}\nlegacy: {plugins: [terraform-zone]}\n"

	for config, accepted := range map[string]bool{
		"version: 1\nlegacy: {project: orders}\nenvironments: {dev: {}}\n":           false,
		"version: 1\nlegacy: {project: orders}\n":                                    false,
		"version: 1\nlegacy: {project: orders}\nenvironments: {dev: {}, zone: {}}\n": true,
		zone:                               true,
		zone + "environments: {dev: {}}\n": true,
	} {
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		var out strings.Builder

		err := WriteProjectEnvironment(&out, []string{directory, "zone"})

		if accepted && (err != nil || !strings.HasSuffix(out.String(), "ok\x00")) {
			t.Errorf("%s: %q, %v", config, out.String(), err)
		}

		if !accepted &&
			(err == nil || !strings.Contains(err.Error(), "zone section") || out.Len() != 0) {
			t.Errorf("%s: accepted zone: %q, %v", config, out.String(), err)
		}
	}
}

// A 1.x command without an environment gets the settings of local, as the
// Go commands do; zone, which a zone directory does not define, gets the
// base.
func TestProjectEnvironmentWithoutEnvironmentIsLocal(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\nzone: {name: acme, provider: gcp}\nlegacy: {plugins: [terraform-zone], variables: {db_database_name: orders_dev}}\n" +
		"environments: {dev: {}, local: {legacy: {variables: {db_database_name: orders_local}}}}\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	exported := map[string]string{}

	for _, environment := range []string{"", "local", "zone"} {
		var out strings.Builder

		if err := WriteProjectEnvironment(&out, []string{directory, environment}); err != nil {
			t.Fatalf("%q: %v", environment, err)
		}

		exported[environment] = out.String()
	}

	if exported[""] != exported["local"] ||
		!strings.Contains(exported[""], "\x00db_database_name=orders_local\x00") {
		t.Errorf("without an environment %q, local %q", exported[""], exported["local"])
	}

	if !strings.Contains(exported["zone"], "\x00db_database_name=orders_dev\x00") {
		t.Errorf("zone %q", exported["zone"])
	}
}

// A name that a pattern of taito.yaml matches gets the settings of the
// pattern, with the name in place of its variables, and legacy.environment
// becomes taito_env, as taito-config.sh of 1.x set it for PR environments.
func TestProjectEnvironmentResolvesPatterns(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\nlegacy: {project: orders, variables: {db_database_name: orders_dev, taito_domain: orders-dev.example.com}}\n" +
		"environments:\n  dev: {}\n  'pr-*':\n    legacy:\n      environment: dev\n" +
		"      variables: {db_database_name: 'orders_pr_${env.suffix}', taito_domain: 'orders-${env.name}.example.com'}\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder

	if err := WriteProjectEnvironment(&out, []string{directory, "pr-123"}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"\x00db_database_name=orders_pr_123\x00", "\x00taito_domain=orders-pr-123.example.com\x00",
		"\x00taito_env=dev\x00", "\x00taito_environments=dev\x00"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("lacks %q: %q", want, out.String())
		}
	}

	out.Reset()

	if err := WriteProjectEnvironment(
		&out,
		[]string{directory, "dev"},
	); err != nil ||
		strings.Contains(out.String(), "taito_env=") {
		t.Errorf("dev: %q, %v", out.String(), err)
	}

	err := WriteProjectEnvironment(&out, []string{directory, "f-1"})

	if err == nil || !strings.Contains(err.Error(), "defined environments: dev, pr-*;") {
		t.Errorf("f-1: %v", err)
	}
}
