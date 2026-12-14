package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMigrateUserDefaults(t *testing.T) {
	draft, groups := MigrateUserDefaults(map[string]string{
		"taito_image":                   "ghcr.io/taitounited/taito-cli:latest",
		"taito_global_plugins":          "fun-global",
		"template_default_organization": "acme",
		"taito_provider_region":         "europe-west1",
		"EDITOR":                        "vim",
		"api_token":                     "s3cret",
	})

	if len(groups) != 4 ||
		strings.Join(groups[0].Names, " ") != "taito_global_plugins taito_image" ||
		groups[1].Names[0] != "template_default_organization" ||
		groups[2].Names[0] != "taito_provider_region" ||
		strings.Join(groups[3].Names, " ") != "EDITOR api_token" {
		t.Fatalf("groups = %+v", groups)
	}

	// Values may be credentials: the draft names the settings only.
	if strings.Contains(string(draft), "s3cret") ||
		strings.Contains(string(draft), "europe-west1") {
		t.Fatalf("the draft has values:\n%s", draft)
	}

	path := filepath.Join(t.TempDir(), UserDefaultsName)

	if err := os.WriteFile(path, draft, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ValidateDefaults(path); err != nil {
		t.Fatalf("the draft is not valid: %v\n%s", err, draft)
	}
}
