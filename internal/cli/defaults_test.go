package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// userDefaults writes the user defaults file of the test's TAITO_HOME,
// outside CI/CD.
func userDefaults(t *testing.T, content string) string {
	t.Helper()

	home := t.TempDir()
	t.Setenv("TAITO_HOME", home)
	t.Setenv("CI", "")
	t.Setenv("taito_mode", "")
	t.Setenv(userDefaultsVariable, "")

	path := filepath.Join(home, ".taito", project.UserDefaultsName)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestDeveloperFiles(t *testing.T) {
	path := userDefaults(t, "version: 1\n")

	if options := developerFiles(
		project.LoadOptions{},
	); options.UserDefaults != path || !options.UserOverrides ||
		options.RequireUserDefaults {
		t.Errorf("outside CI/CD: %+v", options)
	}

	for _, variable := range []string{"CI", "taito_mode"} {
		t.Run(variable, func(t *testing.T) {
			t.Setenv(variable, map[string]string{"CI": "true", "taito_mode": "ci"}[variable])

			if options := developerFiles(
				project.LoadOptions{},
			); options.UserDefaults != "" ||
				options.UserOverrides {
				t.Errorf("in CI/CD: %+v", options)
			}

			t.Setenv(userDefaultsVariable, "/ci/defaults.yaml")

			if options := developerFiles(
				project.LoadOptions{},
			); options.UserDefaults != "/ci/defaults.yaml" || !options.RequireUserDefaults ||
				options.UserOverrides {
				t.Errorf("in CI/CD with %s: %+v", userDefaultsVariable, options)
			}
		})
	}

	t.Setenv(userDefaultsVariable, "none")

	if options := developerFiles(
		project.LoadOptions{},
	); options.UserDefaults != "" ||
		!options.UserOverrides {
		t.Errorf("with none: %+v", options)
	}
}

func TestExplainAndValidateListTheDefaults(t *testing.T) {
	path := userDefaults(t, "version: 1\ntools: {versions: {helm: 3.15.0}}\n")
	config := "version: 1\nname: shop\ntasks: {lint: {command: [echo, lint]}}\n"

	out := invoke(t, config, "config", "explain")

	if out.err != nil || !strings.Contains(out.stdout, "User defaults") ||
		!strings.Contains(out.stdout, path) ||
		!strings.Contains(out.stdout, "tools.versions.helm") ||
		!strings.Contains(out.stdout, "Project        shop") {
		t.Fatalf("explain: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, config, "config", "explain", "--output", "json")

	var explained explanation

	if err := json.Unmarshal([]byte(out.stdout), &explained); err != nil || out.err != nil {
		t.Fatalf("%v %v\n%s", err, out.err, out.stdout)
	}

	if len(explained.Layers) != 2 || explained.Layers[0].Path != path ||
		explained.Origins["tools.versions.helm"] != path ||
		explained.Project != "shop" {
		t.Fatalf("explanation = %+v", explained)
	}

	out = invoke(t, config, "config", "validate")

	if out.err != nil || !strings.Contains(out.stdout, "with user defaults: "+path) {
		t.Fatalf("validate: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, config, "config", "validate", "--defaults", path)

	if out.err != nil || !strings.Contains(out.stdout, "Valid defaults: "+path) {
		t.Fatalf("validate --defaults: %v\n%s", out.err, out.stdout)
	}

	if err := os.WriteFile(path, []byte("version: 1\nenvironments: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out = invoke(t, "", "config", "validate", "--defaults", path, "--output", "json")

	if out.err == nil || !strings.Contains(out.stdout, `"valid":false`) ||
		!strings.Contains(out.stdout, "environments cannot be set") {
		t.Fatalf("invalid defaults: %v\n%s", out.err, out.stdout)
	}

	// TAITO_USER_DEFAULTS=none leaves the file out.
	t.Setenv(userDefaultsVariable, "none")

	if out := invoke(
		t, config, "config", "explain",
	); out.err != nil || strings.Contains(out.stdout, "User defaults") {
		t.Fatalf("explain with none: %v\n%s", out.err, out.stdout)
	}
}

func TestTasksGetTheProjectName(t *testing.T) {
	t.Setenv("TAITO_PROJECT", "stale")

	plan := taskPlan{
		directory: "/project",
		config:    project.Effective{Environment: "dev", Name: "shop"},
	}
	environment := plan.environment(nil)

	if !slices.Contains(environment, "TAITO_PROJECT=shop") ||
		slices.Contains(environment, "TAITO_PROJECT=stale") {
		t.Errorf("environment lacks TAITO_PROJECT=shop or keeps the inherited value")
	}

	if variables := (taskPlan{config: project.Effective{Environment: "dev"}}).taskVariables(); len(
		variables,
	) != 1 {
		t.Errorf("without a name: %v", variables)
	}

	out := invoke(
		t,
		"version: 1\nname: shop\ntasks: {lint: {command: [echo, lint]}}\n",
		"task",
		"run",
		"--plan",
		"lint",
	)

	if out.err != nil ||
		!strings.Contains(out.stdout, "TAITO_ENV=local TAITO_PROJECT=shop echo lint") {
		t.Errorf("plan = %q, %v", out.stdout, out.err)
	}
}

func TestMigrateWritesTheProjectName(t *testing.T) {
	_, migrate := migrateProject(
		t,
		func(environment string) string { return "orders-" + environment + ".example.com" },
	)
	out := migrate()

	if out.err != nil || !strings.Contains(out.stdout, "\nname: orders\n") {
		t.Fatalf("%v\n%s", out.err, out.stdout)
	}
}

// TestMigrateUserDefaultsReadsTaitoHome reads the 1.x user configuration
// where the runtime reads it: in TAITO_HOME, not in HOME.
func TestMigrateUserDefaultsReadsTaitoHome(t *testing.T) {
	userDefaults(t, "version: 1\n")

	home := os.Getenv("TAITO_HOME")
	legacy := filepath.Join(home, ".taito", project.LegacyConfigName)

	if err := os.WriteFile(legacy, []byte("taito_image=example\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("HOME", t.TempDir())

	runner := &processtest.Runner{}
	runner.On("env", "-i").Respond = func(process.Command) string {
		return "PWD=/\x00\x00PWD=/\x00\x00taito_image=example\x00\x00" + legacy + "\x00\x00"
	}

	var stdout, stderr strings.Builder

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    t.TempDir(),
	}

	if err := run(t.Context(), app, []string{"config", "migrate", "--user-defaults"}); err != nil {
		t.Fatalf("migrate --user-defaults: %v\n%s", err, stderr.String())
	}

	if len(runner.Calls) != 1 || !slices.Contains(runner.Calls[0].Arguments, legacy) {
		t.Errorf("evaluated %v", runner.Lines())
	}
}

func TestExplainShowsTheImageTagVariable(t *testing.T) {
	out := invoke(
		t,
		"version: 1\nimages:\n  app: {bakeFile: docker-bake.hcl, bakeTarget: app, imageTagVariable: TAG}\n",
		"config",
		"explain",
	)

	if out.err != nil || !strings.Contains(out.stdout, "--image-tag in TAG") {
		t.Errorf("explain: %v\n%s", out.err, out.stdout)
	}
}
