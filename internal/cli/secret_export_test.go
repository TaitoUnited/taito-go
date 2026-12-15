package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const exportConfig = `version: 1
secrets:
  token: {file: {path: secrets/token}}
  password: {file: {path: secrets/password}}
  missing: {file: {path: secrets/missing}}
`

func exportProject(t *testing.T) string {
	t.Helper()
	t.Setenv("taito_mode", "")

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), exportConfig)
	writeFile(t, filepath.Join(directory, "secrets", "token"), "t0ken\n")
	writeFile(t, filepath.Join(directory, "secrets", "password"), "pass word")

	return directory
}

func TestSecretExportWritesPrivateFiles(t *testing.T) {
	directory := exportProject(t)
	target := filepath.Join(t.TempDir(), "run", "secrets")

	out := generateRun(t, directory, "secret", "export", "--dir", target, "token", "password")

	if out.err != nil {
		t.Fatal(out.err)
	}

	for name, want := range map[string]string{"token": "t0ken\n", "password": "pass word"} {
		path := filepath.Join(target, name)
		data, err := os.ReadFile(path)
		info, _ := os.Stat(path)

		if err != nil || string(data) != want || info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, mode %v", name, err, info.Mode())
		}
	}

	if info, _ := os.Stat(target); info.Mode().Perm() != 0o700 {
		t.Errorf("directory mode %v", info.Mode())
	}

	if strings.Contains(out.stdout+out.stderr, "t0ken") ||
		!strings.Contains(out.stderr, "rm -rf "+target) {
		t.Errorf("output:\n%s%s", out.stdout, out.stderr)
	}

	// A named secret without a value fails before a file is written.
	other := filepath.Join(t.TempDir(), "other")
	out = generateRun(t, directory, "secret", "export", "--dir", other, "token", "missing")

	if _, err := os.Stat(other); out.err == nil || err == nil {
		t.Errorf("missing secret: %v, directory exists: %v", out.err, err == nil)
	}

	// --all leaves it out, and says so.
	out = generateRun(t, directory, "secret", "export", "--dir", other, "--all")

	// Two secrets, and the list of what the export wrote.
	if entries, _ := os.ReadDir(other); out.err != nil || len(entries) != 3 ||
		!strings.Contains(out.stderr, `Left out secret "missing"`) {
		t.Errorf("--all: %v, %d files\n%s", out.err, len(entries), out.stderr)
	}

	// A file that no export wrote is not removed: the export stops before
	// it changes anything.
	stale := filepath.Join(other, "missing")

	if err := os.WriteFile(stale, []byte("a file of the user"), 0o600); err != nil {
		t.Fatal(err)
	}

	out = generateRun(t, directory, "secret", "export", "--dir", other, "--all")

	if data, _ := os.ReadFile(stale); out.err == nil ||
		!strings.Contains(out.err.Error(), "not a file of an earlier export") ||
		string(data) != "a file of the user" {
		t.Errorf("unowned file: %v, %q", out.err, data)
	}

	// A file of an earlier export does not stand in for the missing value.
	manifest := filepath.Join(other, exportManifest)
	listed, err := os.ReadFile(manifest)

	if err != nil || strings.Contains(string(listed), "missing") {
		t.Fatalf("manifest: %v, %q", err, listed)
	}

	if err := os.WriteFile(manifest, append(listed, "missing\n"...), 0o600); err != nil {
		t.Fatal(err)
	}

	out = generateRun(t, directory, "secret", "export", "--dir", other, "--all")

	if _, err := os.Stat(stale); out.err != nil || err == nil ||
		!strings.Contains(out.stderr, "removed its earlier file") {
		t.Errorf("stale file: %v, exists: %v\n%s", out.err, err == nil, out.stderr)
	}

	if listed, _ := os.ReadFile(manifest); strings.Contains(string(listed), "missing") {
		t.Errorf("the manifest lists the removed file: %q", listed)
	}
}

func TestSecretExportRefusesUnsafeDirectories(t *testing.T) {
	directory := exportProject(t)

	// A directory that other users can read.
	open := filepath.Join(t.TempDir(), "open")

	if err := os.Mkdir(open, 0o755); err != nil {
		t.Fatal(err)
	}

	out := generateRun(t, directory, "secret", "export", "--dir", open, "token")

	if out.err == nil || !strings.Contains(out.err.Error(), "chmod 700") {
		t.Errorf("open directory: %v", out.err)
	}

	// A directory that Git would commit: check-ignore exits with 1.
	tracked := filepath.Join(directory, "tmp", "secrets")
	out = runIn(t, directory, "", func(runner *processtest.Runner) {
		runner.On("git", "check-ignore").Fails(1, "")
	}, "secret", "export", "--dir", tracked, "token")

	if out.err == nil || !strings.Contains(out.err.Error(), "Git does not ignore token") {
		t.Errorf("tracked directory: %v", out.err)
	}

	if _, err := os.Stat(tracked); err == nil {
		t.Error("the refused directory was created")
	}

	// Usage: a directory, and names or --all.
	for _, args := range [][]string{
		{"secret", "export", "token"},
		{"secret", "export", "--dir", open},
		{"secret", "export", "--dir", open, "--all", "token"},
	} {
		if out := generateRun(t, directory, args...); !isUsageError(out.err) {
			t.Errorf("%v: %v", args, out.err)
		}
	}
}

func TestSecretExportPlanReadsNothing(t *testing.T) {
	directory := exportProject(t)
	target := filepath.Join(t.TempDir(), "secrets")
	out := generateRun(t, directory, "secret", "export", "--dir", target, "--all", "--plan")

	if out.err != nil || !strings.Contains(out.stdout, filepath.Join(target, "token")) ||
		!strings.Contains(out.stdout, "missing") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	if _, err := os.Stat(target); err == nil {
		t.Error("the plan created the directory")
	}
}

// A directory that is exported to again with --all holds the secrets of
// the environment of the last export only: a file of another environment
// from an earlier export goes, and a file that no export wrote stays.
func TestSecretExportAllRemovesTheFilesOfAnotherEnvironment(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), `version: 1
secrets:
  shared: {file: {path: 'secrets/${env.name}/shared'}}
environments:
  dev:
    secrets:
      dev-token: {file: {path: secrets/dev/token}}
  prod:
    secrets:
      prod-token: {file: {path: secrets/prod/token}}
`)

	for _, name := range []string{"dev/shared", "dev/token", "prod/shared", "prod/token"} {
		writeFile(t, filepath.Join(directory, "secrets", name), name)
	}

	target := filepath.Join(t.TempDir(), "out")

	out := generateRun(t, directory, "secret", "export", "--env", "prod", "--dir", target, "--all")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	writeFile(t, filepath.Join(target, "notes"), "mine")

	// A named export adds to the directory.
	out = generateRun(
		t,
		directory,
		"secret",
		"export",
		"--env",
		"dev",
		"--dir",
		target,
		"dev-token",
	)

	if _, err := os.Stat(filepath.Join(target, "prod-token")); out.err != nil || err != nil {
		t.Fatalf("a named export removed a file: %v, %v", out.err, err)
	}

	out = generateRun(t, directory, "secret", "export", "--env", "dev", "--dir", target, "--all")

	if out.err != nil ||
		!strings.Contains(out.stderr, "Removed 1 file of an earlier export") ||
		!strings.Contains(out.stderr, "prod-token") {
		t.Fatalf("--all: %v\n%s", out.err, out.stderr)
	}

	if _, err := os.Stat(filepath.Join(target, "prod-token")); err == nil {
		t.Error("the secret of prod stays in the directory")
	}

	for name, want := range map[string]string{
		"shared": "dev/shared", "dev-token": "dev/token", "notes": "mine",
	} {
		if data, err := os.ReadFile(
			filepath.Join(target, name),
		); err != nil ||
			string(data) != want {
			t.Errorf("%s: %q, %v", name, data, err)
		}
	}

	if manifest, _ := os.ReadFile(filepath.Join(target, exportManifest)); string(manifest) !=
		"dev-token\nshared\n" {
		t.Errorf("manifest %q", manifest)
	}
}
