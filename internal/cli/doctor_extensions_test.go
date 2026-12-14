package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/bridge"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

func TestEnabledExtensions(t *testing.T) {
	home, projectDir := t.TempDir(), t.TempDir()

	for _, file := range []string{"ext/acme/env-apply-25", "ext/acme/hooks/pre-50", "home-ext/modern/taito-plugin.yaml"} {
		dir := projectDir

		if strings.HasPrefix(file, "home-") {
			dir = home
		}

		path := filepath.Join(dir, file)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	config := filepath.Join(projectDir, project.LegacyConfigName)

	if err := os.WriteFile(
		config,
		[]byte("taito_extensions=\"./ext ./missing\"\ntaito_global_extensions=\"${other}\"\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	global := filepath.Join(home, ".taito", project.LegacyConfigName)

	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		global,
		[]byte("taito_global_extensions='~/home-ext ./ext'\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv("taito_extensions", "")
	t.Setenv("taito_global_extensions", "")

	checks := enabledExtensions(settingSources(config, home, "", nil), home, projectDir)

	if len(checks) != 3 {
		t.Fatalf("checks %+v", checks)
	}

	legacy, missing, modern := checks[0], checks[1], checks[2]

	if legacy.Spec != "./ext" || legacy.legacyHandlers() != 2 || legacy.Source != config {
		t.Fatalf("legacy %+v", legacy)
	}

	if !strings.Contains(
		legacy.summary(),
		"taito-go extension migrate "+filepath.Join(projectDir, "ext"),
	) {
		t.Fatalf("summary %q", legacy.summary())
	}

	if missing.Problem == "" {
		t.Fatalf("missing %+v", missing)
	}

	if modern.Spec != "~/home-ext" || modern.legacyHandlers() != 0 || !modern.Plugins[0].Manifest {
		t.Fatalf("modern %+v", modern)
	}

	if strings.Contains(modern.summary(), "migrate") {
		t.Fatalf("summary %q", modern.summary())
	}
}

func TestDownloadedExtensions(t *testing.T) {
	home := t.TempDir()
	installed := filepath.Join(
		home,
		".taito",
		"extensions",
		"taito-cli-private",
		"taito-global",
		"acme",
		"taito-plugin.yaml",
	)

	if err := os.MkdirAll(filepath.Dir(installed), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(installed, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	found := inspectExtension(
		"git@github.com:TaitoUnited/taito-cli-private.git/taito-global",
		"taito_global_extensions",
		"user",
		home,
		"",
	)

	if found.Problem != "" || len(found.Plugins) != 1 || found.Plugins[0].Name != "acme" {
		t.Fatalf("found %+v", found)
	}

	readme := filepath.Join(home, ".taito", "extensions", "empty", "folder", "README.md")

	if err := os.MkdirAll(filepath.Dir(readme), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(readme, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	empty := inspectExtension(
		"git@github.com:acme/empty.git/folder",
		"taito_extensions",
		"user",
		home,
		"",
	)

	if empty.Problem != "" ||
		!strings.HasSuffix(
			empty.summary(),
			"): no plugins with handler files or a taito-plugin.yaml",
		) {
		t.Fatalf("empty %q", empty.summary())
	}

	extensions := filepath.Join(home, ".taito", "extensions")

	for _, test := range []struct{ spec, variable, want string }{
		{"git@github.com:acme/missing.git/folder", "taito_global_extensions", "not found in " + filepath.Join(extensions, "missing", "folder") +
			"; run 'taito-go extension fetch' to download it"},
		{"git@github.com:acme/missing.git", "taito_extensions", "not found in " + filepath.Join(extensions, "missing") +
			"; run 'taito-go extension fetch' to download it"},
		{"ext-1.0=https://example.invalid/ext.tar.gz", "taito_extensions", "not found in " + filepath.Join(extensions, "ext-1.0") +
			"; run 'taito-go extension fetch' to download it"},
	} {
		if got := inspectExtension(
			test.spec,
			test.variable,
			"user",
			home,
			"",
		).Problem; got != test.want {
			t.Errorf("%s: problem = %q, want %q", test.spec, got, test.want)
		}
	}
}

// anchorProject writes a project whose taito.yaml enables a version 2
// extension with a misspelled anchor and an anchor to a plugin that the
// project does not enable.
func anchorProject(t *testing.T) string {
	t.Helper()
	t.Setenv("HOME", t.TempDir())

	for _, variable := range []string{"taito_extensions", "taito_global_extensions", "taito_plugins", "taito_global_plugins"} {
		t.Setenv(variable, "")
	}

	directory := t.TempDir()
	files := map[string]string{
		"taito.yaml": "version: 1\nlegacy:\n  plugins: [kubectl, acme]\n  variables:\n    taito_extensions: ./ext\n" +
			"environments:\n  dev: {}\n",
		"ext/acme/taito-plugin.yaml": `version: 2
name: acme
steps:
  - workflow: secret show
    after: kubectl/secrets.show
    run: [./ok]
  - workflow: env apply
    after: secrets.genrate
    run: [./typo]
  - workflow: env apply
    after: gcp-secrets/secrets.save
    order: 25
    run: [./migrated]
`,
	}

	for name, content := range files {
		path := filepath.Join(directory, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return directory
}

const (
	anchorError   = `steps[1]: no step "secrets.genrate" in the env-apply workflow; did you mean "secrets.generate"?`
	anchorWarning = `steps[2]: no step "gcp-secrets/secrets.save" in the env-apply workflow: plugin gcp-secrets is not enabled, so the step runs at order 25`
)

func TestConfigValidateChecksExtensionAnchors(t *testing.T) {
	directory := anchorProject(t)
	manifest := filepath.Join(directory, "ext", "acme", "taito-plugin.yaml")

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}
	err := run(context.Background(), app, []string{"config", "validate"})

	if code, _ := exitStatus(
		err,
	); code != 1 || err.Error() != manifest+": "+anchorError ||
		stdout.Len() != 0 {
		t.Fatalf("exit %d, error %v, stdout %q", code, err, stdout.String())
	}

	if stderr.String() != "warning: "+manifest+": "+anchorWarning+"\n" {
		t.Fatalf("stderr %q", stderr.String())
	}

	// Doctor reports both and fails with --strict.
	stdout.Reset()

	if err := run(context.Background(), app, []string{"doctor"}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"error: " + manifest + ": " + anchorError, "warning: " + manifest + ": " + anchorWarning} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("doctor lacks %q:\n%s", want, stdout.String())
		}
	}

	report := doctorReport{ExtensionSteps: []bridge.AnchorProblem{{Error: true}, {}}}

	if report.problems(false) != 1 {
		t.Fatalf("problems %d", report.problems(false))
	}
}

func TestConfigValidateChecksProjectPlugins(t *testing.T) {
	directory := t.TempDir()
	manifest := filepath.Join(directory, "acme", "taito-plugin.yaml")

	if err := os.MkdirAll(filepath.Dir(manifest), 0o755); err != nil {
		t.Fatal(err)
	}

	for path, content := range map[string]string{
		filepath.Join(directory, "taito.yaml"): "version: 1\nplugins: [{path: acme/taito-plugin.yaml, environments: [dev]}]\nenvironments: {dev: {}}\n",
		manifest:                               "version: 2\nname: acme\nsteps:\n  - workflow: env apply\n    after: secrets.genrate\n    run: [./typo]\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}
	err := run(context.Background(), app, []string{"config", "validate"})

	if want := manifest + `: steps[0]: no step "secrets.genrate" in the env-apply workflow; did you mean "secrets.generate"?`; err == nil ||
		err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}
}

func TestConfigValidateReportsMissingSettings(t *testing.T) {
	directory := anchorProject(t)
	manifest := filepath.Join(directory, "ext", "acme", "taito-plugin.yaml")

	if err := os.WriteFile(
		manifest,
		[]byte("version: 2\nname: acme\nsettings: {region: {type: string, required: true}}\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}
	err := run(context.Background(), app, []string{"config", "validate"})
	want := manifest + ": extension acme requires settings region, which taito_plugins cannot give; " +
		"add it under plugins: in taito.yaml with path: and settings: instead"

	if err == nil || err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}

	if err := run(
		context.Background(),
		app,
		[]string{"doctor"},
	); err != nil ||
		!strings.Contains(stdout.String(), "error: "+want) {
		t.Fatalf("doctor %v:\n%s", err, stdout.String())
	}
}
