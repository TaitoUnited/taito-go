package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// flat joins the lines of a report, which wrap, with single spaces, and
// leaves out the bullets that start its entries.
func flat(report string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(report), " "), "• ", "")
}

// TestUntraced leaves the evaluation script out of --verbose.
func TestUntraced(t *testing.T) {
	var trace bytes.Buffer

	if runner, ok := untraced(process.Traced(process.Exec{}, &trace)).(process.Exec); !ok ||
		runner.Trace != nil {
		t.Errorf("exec runner: %+v", runner)
	}

	container := process.Container{Runner: process.Exec{Trace: &trace}}

	if runner, ok := untraced(container).(process.Container); !ok ||
		runner.Runner.(process.Exec).Trace != nil {
		t.Errorf("container runner: %+v", runner)
	}

	for value, want := range map[string]bool{"": false, "1": true, "true": true, "no": false} {
		t.Setenv("TAITO_DEBUG", value)

		if debugOutput() != want {
			t.Errorf("TAITO_DEBUG=%q: debug %v", value, !want)
		}
	}
}

// Explain shows where the database commands connect to a database with a
// local proxy: the published port, not the host in the Compose network.
func TestExplainShowsLocalProxy(t *testing.T) {
	config := `version: 1
databases:
  main:
    dialect: postgres
    host: demo-database
    port: 5432
    name: demo
environments:
  dev: {}
  local:
    databases:
      main:
        proxy:
          local:
            port: 7680
`

	out := invoke(t, config, "config", "explain", "--env", "local")

	if out.err != nil || !strings.Contains(out.stdout, "demo-database:5432/demo") ||
		!strings.Contains(out.stdout, "Proxy") ||
		!strings.Contains(out.stdout, "local 127.0.0.1:7680") {
		t.Fatalf("explain: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, config, "config", "explain", "--env", "local", "--output", "json")

	var report struct {
		LocalProxies map[string]string `json:"localProxies"`
	}

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&report,
	); err != nil ||
		report.LocalProxies["main"] != "127.0.0.1:7680" {
		t.Fatalf("explain json %q: %v", out.stdout, err)
	}

	// Without --env, explain shows local.
	plain := invoke(t, config, "config", "explain", "--output", "json")

	if plain.err != nil || !strings.Contains(plain.stdout, `"environment":"local"`) ||
		!strings.Contains(plain.stdout, `"localProxies":{"main":"127.0.0.1:7680"}`) {
		t.Fatalf("explain without --env %q: %v", plain.stdout, plain.err)
	}

	// Without a local proxy, the report has none.
	out = invoke(t, config, "config", "explain", "--env", "dev", "--output", "json")

	if out.err != nil || strings.Contains(out.stdout, "localProxies") {
		t.Fatalf("explain json %q: %v", out.stdout, out.err)
	}
}

// TestExplainShowsSecretDefaults checks that explain shows each secret
// resolved, and the settings that came from secretDefaults.
func TestExplainShowsSecretDefaults(t *testing.T) {
	config := `version: 1
secretDefaults:
  store: google
  google:
    project: shop-dev
    name: shop-${env.name}-${secret.name}
secrets:
  token: {}
  other:
    google:
      name: other-token
environments:
  dev: {}
`

	out := invoke(t, config, "config", "explain", "--env", "dev")

	for _, want := range []string{
		"token (Google Secret Manager shop-dev/shop-dev-token, from secretDefaults)",
		"other (Google Secret Manager shop-dev/other-token, google.project from secretDefaults)",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("explain lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	out = invoke(t, config, "config", "explain", "--env", "dev", "--output", "json")

	var report struct {
		Config struct {
			SecretDefaults struct {
				Store string `json:"store"`
			} `json:"secretDefaults"`
			Secrets map[string]struct {
				Google struct {
					Project, Name string
				} `json:"google"`
			} `json:"secrets"`
		} `json:"config"`
		SecretsFromDefaults map[string][]string `json:"secretsFromDefaults"`
	}

	if err := json.Unmarshal([]byte(out.stdout), &report); err != nil ||
		report.Config.SecretDefaults.Store != "google" ||
		report.Config.Secrets["token"].Google.Name != "shop-dev-token" ||
		strings.Join(
			report.SecretsFromDefaults["token"],
			" ",
		) != "store google.project google.name" ||
		strings.Join(report.SecretsFromDefaults["other"], " ") != "google.project" {
		t.Fatalf("explain json %q: %v", out.stdout, err)
	}
}
