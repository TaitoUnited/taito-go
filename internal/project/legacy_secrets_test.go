package project

import (
	"reflect"
	"strings"
	"testing"
)

func TestLegacySecrets(t *testing.T) {
	settings := map[string]string{
		"taito_secrets":        "orders-dev-a.key:random random:orders-dev-b.secret/other token",
		"taito_local_secrets":  "orders-local-c.x:manual",
		"taito_remote_secrets": "orders-dev-d_e.y:file",
		"taito_namespace":      "orders-dev",
	}

	want := []legacySecret{
		{"orders-dev-a.key", "random", "orders-dev"},
		{"orders-dev-b.secret", "random", "other"},
		{"token", "token", "orders-dev"},
		{"orders-dev-d_e.y", "file", "orders-dev"},
	}

	if got := legacySecrets("dev", settings); !reflect.DeepEqual(got, want) {
		t.Errorf("dev: %v", got)
	}

	if got := legacySecrets("local", settings); len(got) != 4 || got[3].name != "orders-local-c.x" {
		t.Errorf("local: %v", got)
	}

	for secret, alias := range map[legacySecret]string{
		{name: "orders-dev-a.key"}:   "a.key",
		{name: "orders-dev-d_e.y"}:   "d-e.y",
		{name: "token"}:              "token",
		{name: "shared-db.password"}: "shared-db.password",
	} {
		if got := secret.alias("orders", "dev"); got != alias {
			t.Errorf("%s: alias %q, want %q", secret.name, got, alias)
		}
	}
}

func TestSecretsNeedAnUnambiguousStore(t *testing.T) {
	settings := map[string]string{"taito_secrets": "orders-dev-a.key:random", "taito_project": "orders",
		"taito_namespace": "orders-dev", "taito_provider_secrets_location": "acme"}

	for name, test := range map[string]struct {
		environment string
		plugins     []any
		settings    map[string]string
		store       string
	}{
		"google":         {"dev", []any{"gcp-secrets"}, nil, "google"},
		"backup":         {"dev", []any{"gcp-secrets"}, map[string]string{"taito_provider_secrets_mode": "backup"}, ""},
		"with kubectl":   {"dev", []any{"gcp-secrets", "kubectl"}, nil, ""},
		"kubectl only":   {"dev", []any{"kubectl"}, nil, ""},
		"no location":    {"dev", []any{"gcp-secrets"}, map[string]string{"taito_provider_secrets_location": ""}, ""},
		"local files":    {"local", []any{"docker-compose"}, nil, "file"},
		"remote compose": {"dev", []any{"docker-compose"}, nil, ""},
	} {
		values := map[string]string{}

		for key, value := range settings {
			values[key] = value
		}

		for key, value := range test.settings {
			values[key] = value
		}

		if test.environment == "local" {
			values["taito_secrets"] = "orders-local-a.key:random"
		}

		m := migrator{notes: map[[3]string]map[string]bool{}}
		mapping := m.secrets(test.environment, values, test.plugins)
		entry, _ := mapping.sections["a.key"].(section)

		if _, found := entry[test.store]; test.store != "" && !found || test.store == "" && (entry != nil || !m.unmappedSecrets) {
			t.Errorf("%s: %v, unmapped %v", name, mapping.sections, m.unmappedSecrets)
		}

		if test.store == "file" && !strings.Contains(entry["file"].(map[string]any)["path"].(string), "secrets/local/orders-local-a.key") {
			t.Errorf("%s: %v", name, entry)
		}
	}
}
