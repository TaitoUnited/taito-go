package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

func TestPlanTaskResolvesProjectFromNestedDirectory(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")

	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}

	config := "version: 1\ntasks:\n  lint:\n    workingDirectory: nested\n    command: [printf, 'two words']\n"

	if err := os.WriteFile(filepath.Join(root, "taito.yaml"), []byte(config), 0644); err != nil {
		t.Fatal(err)
	}

	file, err := project.LoadFrom(nested)

	if err != nil {
		t.Fatal(err)
	}

	resolved, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	plan, err := planTask(resolved, []string{"lint", "*", ""})

	if err != nil {
		t.Fatal(err)
	}

	if plan.directory != nested ||
		!slices.Equal(plan.command, []string{"printf", "two words", "*", ""}) {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

func TestProjectLinks(t *testing.T) {
	config := `version: 1
links:
  app: {url: "https://example.com/app"}
environments:
  dev:
    links:
      app: {url: "https://dev.example.com/a?foo=1&bar=2", description: Dev app}
`

	const url = "https://dev.example.com/a?foo=1&bar=2"

	out := invoke(t, config, "links", "--env=dev", "--output=json")

	var list struct {
		Links map[string]project.Link `json:"links"`
	}

	if out.err != nil || json.Unmarshal([]byte(out.stdout), &list) != nil ||
		list.Links["app"].URL != url ||
		len(out.runner.Calls) != 0 {
		t.Fatalf("links = %q, ran %v, error %v", out.stdout, out.runner.Lines(), out.err)
	}

	out = invoke(t, config, "open", "--env=dev", "app")
	expected := "xdg-open"

	switch runtime.GOOS {
	case "darwin":
		expected = "open"
	case "windows":
		expected = "rundll32"
	}

	if out.err != nil || len(out.runner.Calls) != 1 {
		t.Fatalf("open ran %v, error %v", out.runner.Lines(), out.err)
	}

	args := out.runner.Calls[0].Arguments

	if args[0] != expected || args[len(args)-1] != url {
		t.Fatalf("open ran %v", args)
	}

	// The address of Taito CLI 1.x gets the Go form as a hint.
	if out = invoke(
		t, config, "open", "--plan", "app:dev",
	); out.err == nil || !strings.Contains(out.err.Error(), "taito-go open --env dev app") {
		t.Fatalf("open app:dev: %v", out.err)
	}

	out = invoke(t, config, "open", "--env=dev", "--plan", "--output=json", "app")

	if out.err != nil || len(out.runner.Calls) != 0 || !strings.Contains(out.stdout, expected) {
		t.Fatalf("open plan = %q, ran %v, error %v", out.stdout, out.runner.Lines(), out.err)
	}

	out = invoke(t, "version: 1\nlinks:\n  app: {url: 'javascript:example'}\n", "open", "app")

	if out.err == nil || !strings.Contains(out.err.Error(), "HTTP or HTTPS URL") ||
		len(out.runner.Calls) != 0 {
		t.Fatalf("unsafe link ran %v, error %v", out.runner.Lines(), out.err)
	}
}

// TestLegacyOpen sends open NAME[:ENV] of a project with a legacy block to
// the runtime, which opens its links from link_urls as before migration.
func TestLegacyOpen(t *testing.T) {
	links := "version: 1\nlinks:\n  app: {url: 'https://app.example'}\n"

	for config, want := range map[string]bool{
		links:                      false,
		links + "legacy: {}\n":     true,
		"version: 1\nlegacy: {}\n": true,
		"version: 1\n":             false,
	} {
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		app := &App{Dir: directory}

		got := app.legacyOpen([]string{"open", "app:dev"})

		if got != want || app.legacyOpen([]string{"open", "--env=dev", "app"}) {
			t.Errorf("%q: legacyOpen = %v", config, got)
		}
	}
}

func TestImportLegacyConfig(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "taito-config.sh")
	script := `#!/bin/bash
: "${taito_target_env:?}"
taito_project='example'
taito_plugins="
  runtime runtime-extra:dev
"
export link_urls='* docs=https://example.com/a?b=$literal'
taito_namespace="${taito_project}-dev"
database_password='keep-out-of-the-draft'
taito_networks="$(touch executed)"
taito_targets='not imported'
`

	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}

	out := invoke(t, "", "config", "import", path)

	if out.err != nil {
		t.Fatal(out.err)
	}

	for _, diagnostic := range []string{"taito_namespace", "database_password", "taito_networks"} {
		if !strings.Contains(out.stderr, diagnostic) {
			t.Errorf("missing diagnostic for %s: %s", diagnostic, out.stderr)
		}
	}

	if strings.Contains(out.stdout, "keep-out-of-the-draft") ||
		strings.Contains(out.stdout, "not imported") {
		t.Fatalf("unexpected values in draft: %s", out.stdout)
	}

	yamlPath := filepath.Join(root, "taito.yaml")

	if err := os.WriteFile(yamlPath, []byte(out.stdout), 0600); err != nil {
		t.Fatal(err)
	}

	file, err := project.LoadFile(yamlPath)

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	settings := config.Legacy

	if settings == nil || settings.Project != "example" ||
		!slices.Equal(settings.Plugins, []string{"runtime", "runtime-extra:dev"}) ||
		settings.Variables["link_urls"] != "* docs=https://example.com/a?b=$literal" {
		t.Fatalf("legacy settings = %+v", settings)
	}
}

func TestMigrateLegacyConfig(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "taito-config.sh"),
		[]byte("taito_project=orders\n"),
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

		settings := "taito_project=orders\x00taito_environments=dev prod\x00taito_zone=acme-" + environment + "\x00"

		return "PWD=/\x00\x00PWD=/\x00\x00" + settings + "\x00/project/taito-config.sh\x00\x00"
	}

	migrate := func(args ...string) result {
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
			append([]string{"config", "migrate", "--legacy-section"}, args...),
		)

		return result{stdout.String(), stderr.String(), err, runner}
	}

	// local is migrated too: a command without --env runs in it.
	out := migrate("--env", "dev,prod", "--write", "--no-user-config")

	if out.err != nil || !strings.Contains(out.stderr, "Environments      dev, local, prod\n") ||
		out.stdout != "" {
		t.Fatalf("migrate: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	file, err := project.LoadFile(filepath.Join(directory, "taito.yaml"))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("prod")

	if err != nil || config.Legacy.Variables["taito_zone"] != "acme-prod" ||
		config.Legacy.Project != "orders" {
		t.Fatalf("prod: %+v, %v", config.Legacy, err)
	}

	if config, err = file.Resolve(
		"",
	); err != nil ||
		config.Legacy.Variables["taito_zone"] != "acme-local" {
		t.Fatalf("without --env: %+v, %v", config.Legacy, err)
	}

	if out := migrate("--write"); out.err == nil || !strings.Contains(out.err.Error(), "--force") {
		t.Fatalf("replaced taito.yaml without --force: %v", out.err)
	}

	if out := migrate(); out.err != nil || !strings.Contains(out.stdout, "version: 1") {
		t.Fatalf("print: %v\n%s", out.err, out.stdout)
	}

	// A write that fails reports no file as written.
	target := filepath.Join(directory, "taito.yaml")

	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(target, "occupied"), 0o755); err != nil {
		t.Fatal(err)
	}

	if out := migrate(
		"--write",
		"--force",
		"--no-user-config",
	); out.err == nil ||
		strings.Contains(out.stderr, "Wrote") {
		t.Fatalf("failed write: %v\n%s", out.err, out.stderr)
	}
}

// A link that Taito CLI 1.x listed as NAME:ENV needs an environment other
// than local, which has no URL for it.
func TestOpenNeedsEnvironmentOfRequiredLink(t *testing.T) {
	config := "version: 1\nlinks:\n  logs: {url: 'https://logs.example.com', envSuffix: required}\n  app: {url: 'https://example.com'}\n" +
		"environments:\n  dev: {}\n"

	for _, args := range [][]string{{"open", "--plan", "logs"}, {"open", "--plan", "--env", "local", "logs"}} {
		if out := invoke(
			t,
			config,
			args...); out.err == nil ||
			!strings.Contains(
				out.err.Error(),
				"link logs has no local URL; select another environment with --env",
			) {
			t.Fatalf("%q: error %v, stdout %q", args, out.err, out.stdout)
		}
	}

	var out result

	for _, args := range [][]string{{"open", "--plan", "--env", "dev", "logs"}, {"open", "--plan", "app"}} {
		if out = invoke(
			t,
			config,
			args...); out.err != nil ||
			!strings.Contains(out.stdout, "example.com") {
			t.Errorf("%q: error %v, stdout %q", args, out.err, out.stdout)
		}
	}

	// links lists it without an environment.
	if out = invoke(t, config, "links"); out.err != nil || !strings.Contains(out.stdout, "logs") {
		t.Errorf("links: error %v, stdout %q", out.err, out.stdout)
	}
}

// A command without --env runs in local, also when the base settings are
// those of another environment, as in a project migrated from 1.x.
func TestCommandWithoutEnvironmentRunsInLocal(t *testing.T) {
	config := "version: 1\ndatabases:\n  app: {dialect: postgres, host: 127.0.0.1, port: 5001, name: shop_dev, user: shop_dev}\n" +
		"environments:\n  dev: {}\n  local:\n    databases:\n      app: {port: 5432, name: shop_local, user: shop_local}\n"

	plain := invoke(t, config, "database", "connect", "--plan", "app")
	local := invoke(t, config, "database", "connect", "--plan", "--env", "local", "app")

	// Each invocation has its own project directory.
	withoutPaths := func(out result) string { return regexp.MustCompile(`/\S*/0\d\d\b`).ReplaceAllString(out.stdout, "DIR") }

	if plain.err != nil || withoutPaths(plain) != withoutPaths(local) ||
		!strings.Contains(plain.stdout, "# Environment    local\n") ||
		!strings.Contains(plain.stdout, "-p 5432 -d shop_local -U shop_local") ||
		strings.Contains(plain.stdout, "shop_dev") {
		t.Fatalf(
			"without --env: %v\n%s\nwith --env local:\n%s",
			plain.err,
			plain.stdout,
			local.stdout,
		)
	}

	out := invoke(t, config, "database", "connect", "--plan", "--output=json", "app")

	if out.err != nil || !strings.Contains(out.stdout, `"environment":"local"`) {
		t.Fatalf("json: %v\n%s", out.err, out.stdout)
	}

	if dev := invoke(
		t, config, "database", "connect", "--plan", "--env", "dev", "app",
	); dev.err != nil || !strings.Contains(dev.stdout, "-d shop_dev") {
		t.Fatalf("dev: %v\n%s", dev.err, dev.stdout)
	}
}
