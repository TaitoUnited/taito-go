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

	if err := os.WriteFile(filepath.Join(directory, "taito.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, environment := range []string{"dev", "prod", "local", "zone", ""} {
		var out strings.Builder

		if err := WriteProjectEnvironment(&out, []string{directory, environment}); err != nil || !strings.HasSuffix(out.String(), "ok\x00") {
			t.Errorf("%q: %q, %v", environment, out.String(), err)
		}
	}

	for _, environment := range []string{"pr-123", "f-login", "stag"} {
		var out strings.Builder

		err := WriteProjectEnvironment(&out, []string{directory, environment})

		if err == nil || !strings.Contains(err.Error(), `environment "`+environment+`" is not defined`) ||
			!strings.Contains(err.Error(), "defined environments: dev, prod;") || out.Len() != 0 {
			t.Errorf("%q: %q, %v", environment, out.String(), err)
		}
	}

	// taito-config.sh configures the 1.x commands until taito.yaml has a
	// legacy section, whatever the environment.
	if err := os.WriteFile(filepath.Join(directory, "taito.yaml"), []byte("version: 1\nenvironments: {dev: {}}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "taito-config.sh"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder

	if err := WriteProjectEnvironment(&out, []string{directory, "pr-123"}); err != nil || out.String() != "bash\x00ok\x00" {
		t.Errorf("bash source: %q, %v", out.String(), err)
	}
}
