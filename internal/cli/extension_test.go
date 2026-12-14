package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestExtensionMigrate(t *testing.T) {
	t.Setenv("TAITO_LEGACY_ROOT", filepath.Join("..", ".."))
	dir := t.TempDir()
	plugin := filepath.Join(dir, "acme")
	writeFile(
		t,
		filepath.Join(plugin, "env-apply-25"),
		"#!/bin/bash -e\nexport ACME_TOKEN=x\ntaito::export_database_config\ntaito::call_next \"$@\"\n",
	)
	writeFile(t, filepath.Join(plugin, "vault-login-10"), "#!/bin/bash -e\necho login\n")
	writeFile(
		t,
		filepath.Join(plugin, "vault-login-20"),
		"#!/bin/bash -e\ntaito::call_next \"$@\"\necho after\n",
	)
	writeFile(
		t,
		filepath.Join(plugin, "hooks", "pre-30"),
		"#!/bin/bash -e\nif [[ ${taito_command} == env-apply ]]; then taito::confirm; fi\ntaito::call_next \"$@\"\n",
	)

	got := invoke(t, "", "extension", "migrate", dir)

	if got.err != nil {
		t.Fatalf("%v\n%s", got.err, got.stderr)
	}

	for _, want := range []string{
		"commands:\n    vault login:\n        run:\n            - ./bin/vault-login-10\n",
		"    - workflow: env apply\n      name: env-apply-25\n      order: 25",
		`# TODO env-apply-25: "env apply" is a command of Taito, so the handler is a step`,
		"# TODO the scripts read the taito_* variables of the Bash version",
		"      order: 25\n      run:\n        - ./bin/env-apply-25",
		"    - workflow: vault login\n      name: vault-login-20\n      run:\n        - ./bin/vault-login-20",
		"hooks:\n    - order: 30\n      run:\n        - ./bin/pre-hook-30",
		"# TODO env-apply-25: exports ACME_TOKEN for later steps",
		"# TODO env-apply-25: uses taito::export_database_config; 'taito-go ext database env' replaces it",
		"# TODO vault-login-10: does not call taito::call_next",
		"# TODO vault-login-20: runs code after taito::call_next",
		"# TODO hooks/pre-30: checks taito_command for env-apply",
		"# TODO hooks/pre-30: uses taito::confirm; 'taito-go ext confirm' replaces it",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, got.stdout)
		}
	}

	if _, err := os.Stat(filepath.Join(plugin, extension.ManifestName)); err == nil {
		t.Fatal("wrote a manifest without --write")
	}

	if got := invoke(t, "", "extension", "migrate", "--write", dir); got.err != nil {
		t.Fatalf("%v\n%s", got.err, got.stderr)
	}

	manifest, err := extension.ReadManifest(filepath.Join(plugin, extension.ManifestName))

	if err != nil {
		t.Fatal(err)
	}

	if len(manifest.Steps) != 2 || len(manifest.Hooks) != 1 || len(manifest.Commands) != 1 {
		t.Fatalf("manifest %+v", manifest)
	}

	plugins, err := extension.Inspect(dir)

	if err != nil || len(plugins) != 1 || plugins[0].Legacy() {
		t.Fatalf("plugins after migration %+v, %v", plugins, err)
	}

	if _, err := os.Stat(filepath.Join(plugin, "bin", "pre-hook-30")); err != nil {
		t.Fatal(err)
	}

	if got := invoke(
		t, "", "extension", "migrate", "--write", dir,
	); got.err != nil || !strings.Contains(got.stdout, "no plugins with handler files") {
		t.Fatalf("second migration: %v\n%s", got.err, got.stdout)
	}
}

func TestExtensionRun(t *testing.T) {
	dir := t.TempDir()
	writeFile(
		t,
		filepath.Join(dir, "taito-plugin.yaml"),
		"version: 2\nname: acme\nsteps:\n  - workflow: env apply\n    name: sync\n    run: [./sync, fixed]\n",
	)
	writeFile(t, filepath.Join(dir, "sync"), `#!/bin/sh
grep -q '"environment":"dev"' "$TAITO_CONTEXT" || exit 3
printf '{"type":"value","name":"args","value":"%s"}\n' "$*" >> "$TAITO_OUTPUT"
`)
	writeFile(
		t,
		filepath.Join(dir, "context.json"),
		`{"protocol":1,"command":"env-apply","environment":"dev","args":["ignored"]}`,
	)

	// The outputs are JSON lines with or without --output json, as the
	// help says.
	for _, options := range [][]string{nil, {"--output", "json"}} {
		var stdout, stderr bytes.Buffer

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: process.Exec{},
			Dir:    dir,
		}
		err := run(
			t.Context(),
			app,
			slices.Concat(
				options,
				[]string{"extension", "run", "--context", filepath.Join(dir, "context.json"),
					filepath.Join(dir, "taito-plugin.yaml"), "sync", "one", "--two"},
			),
		)

		if err != nil ||
			stdout.String() != `{"type":"value","name":"args","value":"fixed one --two"}`+"\n" {
			t.Fatalf("%q: outputs %q, %v\n%s", options, stdout.String(), err, stderr.String())
		}
	}

	if help := invoke(
		t, "", "extension", "run", "--help",
	); !strings.Contains(help.stdout, "with or without --output json") {
		t.Errorf("help: %s", help.stdout)
	}
}

func TestExtensionRunDeclaresTheSecretsOfTheStep(t *testing.T) {
	dir := t.TempDir()
	writeFile(
		t,
		filepath.Join(dir, "taito-plugin.yaml"),
		"version: 2\nname: acme\nsteps:\n  - workflow: env apply\n    name: sync\n"+
			"    run: [./sync]\n    secretEnv: [DB_PASSWORD=db.password, TOKEN=api.token]\n",
	)
	writeFile(t, filepath.Join(dir, "sync"), `#!/bin/sh
grep -q '"secrets":\[{"name":"api.token","variable":"FIXTURE_TOKEN"},{"name":"db.password","variable":"DB_PASSWORD"}\]' "$TAITO_CONTEXT" || exit 3
printf '{"type":"value","name":"password","value":"%s"}\n' "$DB_PASSWORD" >> "$TAITO_OUTPUT"
`)
	// The fixture keeps the secrets that it lists.
	writeFile(
		t,
		filepath.Join(dir, "context.json"),
		`{"protocol":1,"secrets":[{"name":"api.token","variable":"FIXTURE_TOKEN"}]}`,
	)
	t.Setenv("DB_PASSWORD", "s3cret")

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: process.Exec{},
		Dir:    dir,
	}
	err := run(
		t.Context(),
		app,
		[]string{
			"extension",
			"run",
			"--context",
			filepath.Join(dir, "context.json"),
			filepath.Join(dir, "taito-plugin.yaml"),
			"sync",
		},
	)

	if err != nil || stdout.String() != `{"type":"value","name":"password","value":"s3cret"}`+"\n" {
		t.Fatalf("outputs %q, %v\n%s", stdout.String(), err, stderr.String())
	}
}

func TestExtHelpers(t *testing.T) {
	t.Setenv("H1s", "<")
	t.Setenv("H1e", ">")
	t.Setenv("taito_mode", "")
	t.Setenv("TAITO_CONTEXT", "")

	if got := invoke(t, "", "ext", "title", "Sync"); got.err != nil || got.stdout != "\n<Sync>\n" {
		t.Fatalf("title %q, %v", got.stdout, got.err)
	}

	got := invoke(t, "", "ext", "confirm", "--default", "no", "Continue?")

	if got.err == nil || !strings.Contains(got.stderr, "Continue? [y/N]") {
		t.Fatalf("confirm %v, %q", got.err, got.stderr)
	}

	if got := invoke(t, "", "ext", "confirm", "Continue?"); got.err != nil {
		t.Fatalf("confirm with default yes: %v", got.err)
	}

	t.Setenv("taito_mode", "ci")

	if got := invoke(
		t, "", "ext", "open", "https://example.com",
	); got.err != nil || got.stdout != "https://example.com\n" || len(got.runner.Calls) != 0 {
		t.Fatalf("open in CI %q, %v", got.stdout, got.err)
	}
}
