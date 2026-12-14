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
	settings := map[string]string{
		"taito_secrets":                   "orders-dev-a.key:random",
		"taito_project":                   "orders",
		"taito_namespace":                 "orders-dev",
		"taito_provider_secrets_location": "acme",
	}

	for name, test := range map[string]struct {
		environment string
		plugins     []any
		settings    map[string]string
		store       string
	}{
		"google":         {"dev", []any{"gcp-secrets"}, nil, "google"},
		"aws":            {"dev", []any{"aws-secrets"}, map[string]string{"taito_provider_region": "eu-west-1"}, "aws"},
		"aws no region":  {"dev", []any{"aws-secrets"}, nil, ""},
		"aws, kubectl":   {"dev", []any{"aws-secrets-ssm", "kubectl"}, map[string]string{"taito_provider_region": "eu-west-1"}, ""},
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

		if _, found := entry[test.store]; test.store != "" && !found ||
			test.store == "" && (entry != nil || !m.unmappedSecrets) {
			t.Errorf("%s: %v, unmapped %v", name, mapping.sections, m.unmappedSecrets)
		}

		if test.store == "file" &&
			!strings.Contains(
				entry["file"].(map[string]any)["path"].(string),
				"secrets/local/orders-local-a.key",
			) {
			t.Errorf("%s: %v", name, entry)
		}
	}
}

func TestAWSSecretsAreNamedLikeThePlugins(t *testing.T) {
	settings := map[string]string{
		"taito_secrets":                   "orders-dev-a_b.key:random-32 orders-dev-cert.pem:file orders-dev-tok.key:manual",
		"taito_project":                   "orders",
		"taito_namespace":                 "orders-dev",
		"taito_provider_secrets_location": "acme",
		"taito_provider_region":           "eu-west-1",
		"taito_organization":              "acme-org",
	}

	m := migrator{notes: map[[3]string]map[string]bool{}}
	mapping := m.secrets("dev", settings, []any{"aws-secrets-ssm"})

	want := map[string]any{
		"a-b.key": section{
			"aws": map[string]any{
				"region":         "eu-west-1",
				"name":           "/acme/orders-dev/orders-dev-a-b.key",
				"profile":        "acme-org",
				"parameterStore": true,
			},
			"generate": map[string]any{"type": "string", "length": 32},
		},
		"tok.key": section{
			"aws": map[string]any{
				"region":         "eu-west-1",
				"name":           "/acme/orders-dev/orders-dev-tok.key",
				"profile":        "acme-org",
				"parameterStore": true,
			},
			"generate": map[string]any{"type": "manual"},
		},
	}

	// A file value is base64 in the store of the plugins.
	if !reflect.DeepEqual(mapping.sections, want) || !m.unmappedSecrets {
		t.Errorf("sections %v, unmapped %v", mapping.sections, m.unmappedSecrets)
	}
}

func TestLegacyGenerate(t *testing.T) {
	for method, want := range map[string]map[string]any{
		"random":          {"type": "string", "length": 48},
		"random-12":       {"type": "string", "length": 12},
		"random-words":    {"type": "words"},
		"random-words-4":  {"type": "words", "length": 4},
		"random-uuid":     {"type": "uuid"},
		"manual":          {"type": "manual"},
		"manual-20":       {"type": "manual", "length": 20},
		"random-0":        nil,
		"random-words-x":  nil,
		"random-99999":    nil,
		"file":            {"type": "file"},
		"htpasswd":        {"type": "htpasswd"},
		"htpasswd-plain":  {"type": "htpasswd-plain"},
		"csrkey":          {"type": "csrkey"},
		"provided":        nil,
		"read/common":     nil,
		"copy/dev":        nil,
		"template-config": nil,
	} {
		if got := legacyGenerate(method); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v, want %v", method, got, want)
		}
	}
}
