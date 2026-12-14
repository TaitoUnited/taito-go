package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// migrateProject runs config migrate on a taito-config.sh that sets up
// pr-* environments by name, whose taito_domain domain makes from the name
// of the environment.
func migrateProject(
	t *testing.T,
	domain func(environment string) string,
) (string, func(args ...string) result) {
	t.Helper()

	directory := t.TempDir()
	config := filepath.Join(directory, "taito-config.sh")

	if err := os.WriteFile(
		config,
		[]byte("if [[ ${taito_target_env} == \"pr-\"* ]]; then taito_env=dev; fi\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	runner := &processtest.Runner{}
	runner.On("env", "-i").Respond = func(command process.Command) string {
		environment := ""

		for _, argument := range command.Arguments {
			if value, found := strings.CutPrefix(argument, "taito_env="); found {
				environment = value
			}
		}

		settings := "taito_project=orders\x00taito_environments=dev prod\x00taito_domain=" + domain(
			environment,
		) + "\x00"

		return "PWD=/\x00\x00PWD=/\x00\x00" + settings + "\x00" + config + "\x00\x00"
	}

	return filepath.Join(directory, "taito.yaml"), func(args ...string) result {
		var stdout, stderr bytes.Buffer

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}
		err := run(
			t.Context(),
			app,
			append([]string{"config", "migrate", "--legacy-section", "--no-user-config"}, args...),
		)

		return result{stdout.String(), stderr.String(), err, runner}
	}
}

// flat joins the lines of a report, which wrap, with single spaces, and
// leaves out the bullets that start its entries.
func flat(report string) string {
	return strings.ReplaceAll(strings.Join(strings.Fields(report), " "), "• ", "")
}

// TestMigrateWritesEnvironmentPatterns writes the pr-* environments of
// taito-config.sh as a pattern, and needs --force only to replace an
// existing taito.yaml.
func TestMigrateWritesEnvironmentPatterns(t *testing.T) {
	target, migrate := migrateProject(
		t,
		func(environment string) string { return "orders-" + environment + ".example.com" },
	)
	out := migrate("--write")

	if out.err != nil ||
		!strings.Contains(out.stderr, "environments.pr-*  from pr-8642, checked against pr-73") ||
		strings.Contains(out.stderr, "Warning:") {
		t.Fatalf("migrate --write: %v\n%s", out.err, out.stderr)
	}

	if data, err := os.ReadFile(
		target,
	); err != nil ||
		!strings.Contains(string(data), "taito_domain: orders-${env.name}.example.com") {
		t.Fatalf("taito.yaml: %v\n%s", err, data)
	}

	if out := migrate(
		"--write",
		"--accept-lost-environments",
	); out.err == nil ||
		!strings.Contains(out.err.Error(), "use --force to replace it") {
		t.Fatalf("replace without --force: %v", out.err)
	}

	if out := migrate("--write", "--force"); out.err != nil {
		t.Fatalf("migrate --write --force: %v\n%s", out.err, out.stderr)
	}
}

// TestMigrateRefusesLostEnvironments does not write taito.yaml without
// --accept-lost-environments when the pr-* environments of taito-config.sh
// cannot be written as a pattern, here because the domain has the length
// of the name; --force does not accept the loss.
func TestMigrateRefusesLostEnvironments(t *testing.T) {
	target, migrate := migrateProject(
		t,
		func(environment string) string { return strconv.Itoa(len(environment)) + ".example.com" },
	)
	out := migrate("--write", "--force")

	if report := flat(out.stderr); out.err == nil ||
		!strings.Contains(out.err.Error(), "--accept-lost-environments") ||
		!strings.Contains(report, "Warning: environments set up by name would stop working") ||
		!strings.Contains(
			report,
			"taito-config.sh set up environments by name that the migration could not convert",
		) ||
		!strings.Contains(
			report,
			"environments.pr-* Not converted to a pattern: the settings of pr-8642 and pr-73 differ "+
				"in more than the name",
		) {
		t.Fatalf("migrate --write: %v\n%s", out.err, out.stderr)
	}

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("taito.yaml was written: %v", err)
	}

	if out := migrate(); out.err != nil || !strings.Contains(out.stdout, "version: 1") {
		t.Fatalf("print: %v\n%s", out.err, out.stderr)
	}

	out = migrate("--write", "--accept-lost-environments")

	if out.err != nil ||
		!strings.Contains(
			flat(out.stderr),
			"Taito CLI 1.x and the taito-cli CI images still read taito-config.sh",
		) {
		t.Fatalf("migrate --write --accept-lost-environments: %v\n%s", out.err, out.stderr)
	}

	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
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
