package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestComposeRegistryAndGroupValidation(t *testing.T) {
	base := "version: 1\nsecrets:\n  registry: {file: {path: secrets/registry}}\nenvironments:\n  prod:\n    compose:\n      host: ssh://deploy@my_server\n"

	file, err := parseConfig(
		[]byte(
			base + "      registry: {server: 'localhost:5000', username: deploy, passwordSecret: registry}\n" +
				"      secrets: {directory: /srv/s, group: '1234'}\n",
		),
	)

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}

	prod, err := file.Resolve("prod")

	if err != nil || prod.Compose.Registry.Server != "localhost:5000" ||
		prod.Compose.Secrets.Group != "1234" {
		t.Fatalf("prod: %+v %v", prod.Compose, err)
	}

	for config, want := range map[string]string{
		base + "      registry: {server: 'https://r.example.com', username: deploy, passwordSecret: registry}\n":                                                       "compose.registry.server",
		base + "      registry: {server: r.example.com, username: 'a:b', passwordSecret: registry}\n":                                                                  "compose.registry.username",
		base + "      registry: {server: r.example.com, username: deploy, passwordSecret: missing}\n":                                                                  `compose.registry.passwordSecret refers to unknown secret "missing"`,
		base + "      secrets: {directory: /srv/s, group: '$(id)'}\n":                                                                                                  "compose.secrets.group",
		"version: 1\nsecrets:\n  r: {file: {path: r}}\nenvironments:\n  dev:\n    compose:\n      registry: {server: r.example.com, username: u, passwordSecret: r}\n": "compose.registry needs compose.host",
	} {
		file, err := parseConfig([]byte(config))

		if err == nil {
			err = file.Validate()
		}

		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", config, err, want)
		}
	}
}

// A compose section under an environment other than local without
// compose.host has no effect, and gets a warning.
func TestComposeWarnings(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
compose:
  files: [compose.yaml]
environments:
  local:
    compose: {files: [compose.yaml, compose.local.yaml]}
  dev:
    compose: {files: [compose.dev.yaml]}
  test: {}
  prod:
    compose:
      host: ssh://deploy@server
  staging:
    compose: null
`))

	if err != nil {
		t.Fatal(err)
	}

	warnings := file.ComposeWarnings()

	if len(warnings) != 1 ||
		!strings.HasPrefix(
			warnings[0],
			"environments.dev.compose has no effect without compose.host",
		) {
		t.Errorf("warnings %q", warnings)
	}
}

func TestReadLegacyUserConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), LegacyUserConfigName)

	if config, err := ReadLegacyUserConfig(
		path,
	); err != nil || config.Variables != nil ||
		config.Notes != nil {
		t.Fatalf("missing file: %+v %v", config, err)
	}

	content := "#!/bin/bash\n: \"${taito_env:?}\"\n\ndb_port=5433 # mine\nexport name=\"two words\"\nempty=\npath=$HOME/x\ndb_port='6000'\n" +
		"source other.sh\nlate=1\n"

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	config, err := ReadLegacyUserConfig(path)

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(
		config.Variables,
		[]string{"db_port=5433", "name=two words", "empty=", "db_port=6000"},
	) {
		t.Errorf("variables %q", config.Variables)
	}

	if len(config.Notes) != 2 ||
		config.Notes[0] != (ImportNote{Line: 7, Name: "path", Problem: "expands a variable; skipped"}) ||
		config.Notes[1].Line != 9 ||
		!strings.Contains(config.Notes[1].Problem, "not read") {
		t.Errorf("notes %+v", config.Notes)
	}
}
