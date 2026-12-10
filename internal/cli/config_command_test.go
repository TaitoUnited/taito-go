package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// TestMigrateRefusesEnvironmentPatterns does not write taito.yaml without
// --force when taito-config.sh sets up environments by name, such as pr-1,
// which taito.yaml cannot express.
func TestMigrateRefusesEnvironmentPatterns(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "taito-config.sh")

	if err := os.WriteFile(config, []byte("if [[ ${taito_target_env} == \"pr-\"* ]]; then taito_env=dev; fi\n"), 0o600); err != nil {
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

		settings := "taito_project=orders\x00taito_environments=dev prod\x00taito_domain=orders-" + environment + ".example.com\x00"

		return "PWD=/\x00\x00PWD=/\x00\x00" + settings + "\x00" + config + "\x00\x00"
	}

	migrate := func(args ...string) result {
		var stdout, stderr bytes.Buffer

		app := &App{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Runner: runner, Dir: directory}
		err := run(t.Context(), app, append([]string{"config", "migrate", "--no-user-config"}, args...))

		return result{stdout.String(), stderr.String(), err, runner}
	}

	target := filepath.Join(directory, "taito.yaml")
	out := migrate("--write")

	if out.err == nil || !strings.Contains(out.err.Error(), "--force") || !strings.Contains(out.stderr, "Warning: taito-config.sh set up environments") ||
		!strings.Contains(out.stderr, "pr-1: this sample of pr-* differs from dev in taito_domain") {
		t.Fatalf("migrate --write: %v\n%s", out.err, out.stderr)
	}

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("taito.yaml was written: %v", err)
	}

	if out := migrate(); out.err != nil || !strings.Contains(out.stdout, "version: 1") {
		t.Fatalf("print: %v\n%s", out.err, out.stderr)
	}

	out = migrate("--write", "--force")

	if out.err != nil || !strings.Contains(out.stderr, "Taito CLI 1.x and the taito-cli CI images still read taito-config.sh") {
		t.Fatalf("migrate --write --force: %v\n%s", out.err, out.stderr)
	}

	if _, err := os.Stat(target); err != nil {
		t.Fatal(err)
	}
}

// TestUntraced leaves the evaluation script out of --verbose.
func TestUntraced(t *testing.T) {
	var trace bytes.Buffer

	if runner, ok := untraced(process.Traced(process.Exec{}, &trace)).(process.Exec); !ok || runner.Trace != nil {
		t.Errorf("exec runner: %+v", runner)
	}

	container := process.Container{Runner: process.Exec{Trace: &trace}}

	if runner, ok := untraced(container).(process.Container); !ok || runner.Runner.(process.Exec).Trace != nil {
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

	if out.err != nil || !strings.Contains(out.stdout, "demo-database:5432/demo") || !strings.Contains(out.stdout, "Proxy") ||
		!strings.Contains(out.stdout, "local 127.0.0.1:7680") {
		t.Fatalf("explain: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, config, "config", "explain", "--env", "local", "--output", "json")

	var report struct {
		LocalProxies map[string]string `json:"localProxies"`
	}

	if err := json.Unmarshal([]byte(out.stdout), &report); err != nil || report.LocalProxies["main"] != "127.0.0.1:7680" {
		t.Fatalf("explain json %q: %v", out.stdout, err)
	}

	// Without --env, explain shows local.
	plain := invoke(t, config, "config", "explain", "--output", "json")

	if plain.err != nil || !strings.Contains(plain.stdout, `"environment":"local"`) || !strings.Contains(plain.stdout, `"localProxies":{"main":"127.0.0.1:7680"}`) {
		t.Fatalf("explain without --env %q: %v", plain.stdout, plain.err)
	}

	// Without a local proxy, the report has none.
	out = invoke(t, config, "config", "explain", "--env", "dev", "--output", "json")

	if out.err != nil || strings.Contains(out.stdout, "localProxies") {
		t.Fatalf("explain json %q: %v", out.stdout, out.err)
	}
}
