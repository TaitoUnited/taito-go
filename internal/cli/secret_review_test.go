package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// test and prod have the secret api in one file, and dev has its own.
const sharedSecretConfig = `version: 1
name: demo
secretDefaults:
  store: file
  file: {path: "secrets/${env.name}/${secret.name}"}
secrets:
  api: {file: {path: secrets/shared/api}}
  own: {}
environments:
  dev:
    secrets:
      api: {file: {path: secrets/dev/api}}
  test: {}
  prod: {}
  pr-*: {}
`

func sharedSecretProject(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), sharedSecretConfig)
	writeFile(t, filepath.Join(directory, "secrets/shared/api"), "shared")
	writeFile(t, filepath.Join(directory, "secrets/dev/api"), "of dev")
	writeFile(t, filepath.Join(directory, "secrets/dev/own"), "own of dev")

	return directory
}

// A copy of every secret leaves the ones that another environment has in
// the same store as they are, like --all --replace without --from-env.
func TestCopyKeepsSharedSecrets(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := sharedSecretProject(t)
	shared := filepath.Join(directory, "secrets/shared/api")

	for _, plan := range []bool{true, false} {
		args := []string{
			"secret",
			"generate",
			"--env",
			"test",
			"--from-env",
			"dev",
			"--all",
			"--replace",
			"--yes",
		}

		if plan {
			args = append(args, "--plan")
		}

		copied := namedRun(t, directory, failingInput{t}, args...)

		if copied.err != nil || readText(t, shared) != "shared" ||
			!strings.Contains(copied.stderr, `Kept secret "api", which`) {
			t.Fatalf("plan %t: %v\n%s", plan, copied.err, copied.stderr)
		}

		if plan && strings.Contains(copied.stdout, "api") {
			t.Errorf("the plan lists the shared secret:\n%s", copied.stdout)
		}
	}

	if got := readText(t, filepath.Join(directory, "secrets/test/own")); got != "own of dev" {
		t.Errorf("own of test: %q", got)
	}

	// A secret that both environments have in one place is not copied onto
	// itself.
	for _, args := range [][]string{
		{"secret", "write", "--env", "test", "--from-env", "prod", "api"},
		{"secret", "generate", "--env", "test", "--replace", "--yes", "--from-env", "prod", "api"},
	} {
		same := namedRun(t, directory, failingInput{t}, args...)

		if same.err == nil || !strings.Contains(same.err.Error(), "nothing to copy") {
			t.Errorf("%v: %v", args, same.err)
		}
	}

	// The plan of a write that copies names the environment of the value.
	planned := namedRun(t, directory, failingInput{t},
		"secret", "write", "--env", "test", "--from-env", "dev", "--plan", "api")

	if planned.err != nil || !strings.Contains(planned.stdout, "dev") ||
		!strings.Contains(planned.stdout, "# Copy") {
		t.Errorf("plan of write: %v\n%s", planned.err, planned.stdout)
	}
}

func TestSecretAddRefusesWhatItWouldIgnore(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := sharedSecretProject(t)
	config := filepath.Join(directory, "taito.yaml")
	writeFile(t, filepath.Join(directory, "value.txt"), "from a file")

	ignored := namedRun(t, directory, failingInput{t},
		"secret", "add", "--type", "string", "--from-file", "value.txt", "key")

	if ignored.err == nil || !strings.Contains(ignored.err.Error(), "--from-file") ||
		readText(t, config) != sharedSecretConfig {
		t.Errorf("--from-file with a string: %v", ignored.err)
	}

	short := namedRun(t, directory, strings.NewReader("abc\n"),
		"secret", "add", "--type", "manual", "--length", "20", "short")

	if short.err == nil || !strings.Contains(short.stderr, "at least 20") {
		t.Errorf("short value: %v\n%s", short.err, short.stderr)
	}

	if _, err := os.Stat(filepath.Join(directory, "secrets/local/short")); err == nil {
		t.Error("the short value was stored")
	}

	// The summary has the environment of the command, also when a pattern
	// defines it, and knows that the source of a copy has the value.
	writeFile(t, filepath.Join(directory, "secrets/dev/token"), "of dev")

	copied := namedRun(t, directory, failingInput{t},
		"secret", "add", "--env", "pr-12", "--from-env", "dev", "token")

	if copied.err != nil || !strings.Contains(copied.stderr, "pr-12  ") ||
		!strings.Contains(copied.stderr, "Has the value that was copied") ||
		strings.Contains(copied.stderr, "generate --env dev token") {
		t.Errorf("copied: %v\n%s", copied.err, copied.stderr)
	}
}

// The declaration goes to the file that has the secrets section, also when
// the part of the secrets holds their defaults alone.
func TestSecretAddFindsTheSecretsSection(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := t.TempDir()
	config := filepath.Join(directory, "taito.yaml")
	part := filepath.Join(directory, ".taito/secrets.yaml")
	defaults := "secretDefaults:\n  store: file\n  file: {path: \"secrets/${secret.name}\"}\n"

	writeFile(t, config, "version: 1\nname: demo\nsecrets:\n  a: manual\n")
	writeFile(t, part, defaults)

	added := namedRun(t, directory, failingInput{t},
		"secret", "add", "--declare-only", "--type", "uuid", "b")

	if added.err != nil || !strings.Contains(readText(t, config), "  a: manual\n  b: uuid\n") ||
		readText(t, part) != defaults {
		t.Fatalf("%v\n%s", added.err, readText(t, config))
	}
}
