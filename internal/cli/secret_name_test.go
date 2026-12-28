package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const namedConfig = `version: 1
secrets:
  mail-token.secret: {file: {path: secrets/mail-token.secret}}
  session.secret: {file: {path: secrets/session.secret}, generate: {type: string, length: 12}}
  admin.password: {file: {path: secrets/admin.password}, generate: {type: manual, length: 10}}
  db-ssl.ca: {file: {path: secrets/db-ssl.ca}}
  db-ssl.key: {file: {path: secrets/db-ssl.key}}
  hook: {file: {path: secrets/hook}}
  hook.secret: {file: {path: secrets/hook.secret}}
  remote.secret: {google: {project: demo, name: remote}}
environments:
  dev: {}
`

// namedProject is a project with namedConfig whose secrets in files, except
// remote.secret, have the value "old NAME".
func namedProject(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), namedConfig)

	for _, name := range []string{
		"mail-token.secret", "session.secret", "admin.password", "db-ssl.ca", "db-ssl.key",
		"hook", "hook.secret",
	} {
		writeFile(t, filepath.Join(directory, "secrets", name), "old "+name)
	}

	return directory
}

// failingInput is a stdin that must not be read.
type failingInput struct{ t *testing.T }

func (input failingInput) Read([]byte) (int, error) {
	input.t.Error("the command read stdin")
	return 0, errors.New("stdin was read")
}

func namedRun(t *testing.T, directory string, stdin io.Reader, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{Stdin: stdin, Stdout: &stdout, Stderr: &stderr, Runner: runner, Dir: directory}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

// Every secret command takes a name without its .PROPERTY part, and shows
// the whole name in its plan.
func TestSecretCommandsTakeAShortName(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := namedProject(t)
	exported := filepath.Join(t.TempDir(), "exported")

	for _, args := range []string{
		"secret read --plan mail-token",
		"secret show mail-token --plan",
		"secret write --plan mail-token",
		"secret generate --plan mail-token",
		"secret update mail-token --plan",
		"secret rotate mail-token --plan",
		"secret remove --plan mail-token",
		"secret export --plan --dir " + exported + " mail-token",
	} {
		out := namedRun(t, directory, failingInput{t}, strings.Fields(args)...)

		if out.err != nil || !strings.Contains(out.stdout, "mail-token.secret") {
			t.Errorf("%s: %v\n%s", args, out.err, out.stdout)
		}
	}

	if out := namedRun(
		t,
		directory,
		failingInput{t},
		"secret",
		"read",
		"mail-token",
	); out.err != nil ||
		out.stdout != "old mail-token.secret" {
		t.Errorf("read: %v %q", out.err, out.stdout)
	}

	// An exact name wins over a longer one, and a secret named twice is one.
	if out := namedRun(t, directory, failingInput{t}, "secret", "read", "hook"); out.err != nil ||
		out.stdout != "old hook" {
		t.Errorf("exact name: %v %q", out.err, out.stdout)
	}

	out := namedRun(
		t, directory, failingInput{t},
		"secret", "remove", "--yes", "mail-token", "mail-token.secret",
	)

	if out.err != nil || strings.Count(out.stderr, `Deleted secret "mail-token.secret".`) != 1 {
		t.Errorf("remove: %v\n%s", out.err, out.stderr)
	}
}

// A short name of several secrets, and an unknown one, fail on every
// command before stdin is read and before anything changes.
func TestSecretCommandsRefuseAnUnclearName(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := namedProject(t)
	exported := filepath.Join(t.TempDir(), "exported")

	for _, command := range []string{
		"secret read", "secret show", "secret write", "secret generate", "secret generate --replace",
		"secret update", "secret rotate", "secret remove --yes", "secret export --dir " + exported,
		"secret write --plan",
	} {
		for name, want := range map[string]string{
			"db-ssl": `"db-ssl" is short for several secrets: db-ssl.ca, db-ssl.key; give the whole name`,
			"token": `configure secret target "token" in ` + filepath.Join(directory, "taito.yaml") +
				`; secrets with "token" in the name: mail-token.secret`,
			"nothing": `configure secret target "nothing" in ` + filepath.Join(directory, "taito.yaml") +
				": it is not under secrets; declare it and set its value with 'taito-go secret add nothing'",
		} {
			args := append(strings.Fields(command), name)
			out := namedRun(t, directory, failingInput{t}, args...)

			if out.err == nil || out.err.Error() != want {
				t.Errorf("%s %s: %v; want %s", command, name, out.err, want)
			}
		}
	}

	for _, name := range []string{"db-ssl.ca", "db-ssl.key", "mail-token.secret"} {
		if got := readSecretFile(t, directory, name); got != "old "+name {
			t.Errorf("%s changed to %q", name, got)
		}
	}
}

func TestSecretWriteAtATerminal(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := namedProject(t)

	// The value is asked twice, without echo, and has no newline.
	fakeTerminal(t, "one", "two", "", "", "new value", "new value")

	out := namedRun(t, directory, failingInput{t}, "secret", "write", "mail-token")

	if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil ||
		got != "new value" {
		t.Fatalf("write: %v %q", out.err, got)
	}

	for _, want := range []string{
		`Value of secret "mail-token.secret":`, "The same value again:", "The values differ.",
		"The value is empty.", `Stored a new value of secret "mail-token.secret".`,
	} {
		if !strings.Contains(out.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, out.stderr)
		}
	}

	if strings.Contains(out.stderr, "new value\n") || out.stdout != "" {
		t.Errorf("output: %q %q", out.stdout, out.stderr)
	}

	// --file asks nothing, and stores the file as it is.
	file := filepath.Join(t.TempDir(), "value")
	writeFile(t, file, "from a file\n")

	out = namedRun(t, directory, failingInput{t}, "secret", "write", "--file", file, "mail-token")

	if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil ||
		got != "from a file\n" || out.stderr != "" {
		t.Errorf("--file: %v %q %q", out.err, got, out.stderr)
	}

	// In CI/CD nobody is asked: stdin is read.
	t.Setenv("taito_mode", "ci")

	out = namedRun(t, directory, strings.NewReader("ci\n"), "secret", "write", "mail-token")

	if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil || got != "ci\n" {
		t.Errorf("CI/CD: %v %q", out.err, got)
	}
}

func TestSecretWriteFromAPipe(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := namedProject(t)
	out := namedRun(t, directory, strings.NewReader("piped\n"), "secret", "write", "mail-token")

	if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil ||
		got != "piped\n" || out.stderr != "" {
		t.Errorf("piped: %v %q %q", out.err, got, out.stderr)
	}
}

// The environment and the store are checked before the value is read or
// asked for.
func TestSecretWriteChecksBeforeItReads(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := namedProject(t)

	if err := os.Remove(filepath.Join(directory, "secrets", "hook")); err != nil {
		t.Fatal(err)
	}

	for _, terminal := range []bool{false, true} {
		if terminal {
			fakeTerminal(t)
		}

		for name, want := range map[string]string{
			"remote": `secret "remote.secret" is stored in Google Secret Manager; pass --env to write it`,
			"hook":   `secret "hook" has no file at secrets/hook; pass --create to create it`,
		} {
			out := namedRun(t, directory, failingInput{t}, "secret", "write", name)

			if out.err == nil || !strings.Contains(out.err.Error(), want) ||
				strings.Contains(out.stderr, "Value of secret") {
				t.Errorf("%s: %v\n%s", name, out.err, out.stderr)
			}
		}
	}
}

// secret update and secret rotate make a new value by the generate setting
// of the secret, and ask for the value of a secret without one: a random
// value would destroy a token that a person stored.
func TestSecretUpdateAndRotate(t *testing.T) {
	t.Setenv("taito_mode", "")

	for _, alias := range []string{"update", "rotate"} {
		t.Run(alias, func(t *testing.T) {
			directory := namedProject(t)

			// Without a terminal, nothing is replaced.
			out := namedRun(t, directory, failingInput{t}, "secret", alias, "mail-token")
			want := `secret "mail-token.secret" has no generate setting, so its new value is typed by hand, ` +
				"which needs a terminal; run the command in a terminal, or store the value with " +
				"'taito-go secret write mail-token.secret' or a random one with --type string"

			if out.err == nil || out.err.Error() != want ||
				readSecretFile(t, directory, "mail-token.secret") != "old mail-token.secret" {
				t.Errorf("without a terminal: %v", out.err)
			}

			// A random kind needs no person.
			out = namedRun(t, directory, failingInput{t}, "secret", alias, "session")

			if got := readSecretFile(t, directory, "session.secret"); out.err != nil ||
				len(got) != 12 {
				t.Errorf("random: %v %q", out.err, got)
			}

			out = namedRun(
				t, directory, failingInput{t}, "secret", alias, "mail-token", "--type", "string",
			)

			if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil ||
				len(got) != 40 {
				t.Errorf("--type string: %v %q", out.err, got)
			}

			// In a terminal the values are typed, twice.
			fakeTerminal(t, "typed token", "typed token", "typed admin", "typed admin")

			out = namedRun(t, directory, failingInput{t}, "secret", alias, "mail-token")

			if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil ||
				got != "typed token" {
				t.Errorf("no setting: %v %q", out.err, got)
			}

			out = namedRun(t, directory, failingInput{t}, "secret", alias, "admin")

			if got := readSecretFile(t, directory, "admin.password"); out.err != nil ||
				got != "typed admin" ||
				!strings.Contains(out.stderr, "(at least 10 characters)") {
				t.Errorf("manual: %v %q\n%s", out.err, got, out.stderr)
			}
		})
	}
}

// The plan tells that the value of a secret without a generate setting is
// typed; without --replace a missing one still gets a random string.
func TestSecretGenerateWithoutASetting(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := namedProject(t)
	out := namedRun(
		t, directory, failingInput{t}, "secret", "generate", "--replace", "--plan", "mail-token",
	)

	if out.err != nil || !strings.Contains(out.stdout, "typed by hand, at least 8 characters") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	if err := os.Remove(filepath.Join(directory, "secrets", "mail-token.secret")); err != nil {
		t.Fatal(err)
	}

	out = namedRun(t, directory, failingInput{t}, "secret", "generate", "mail-token")

	if got := readSecretFile(t, directory, "mail-token.secret"); out.err != nil || len(got) != 40 {
		t.Errorf("missing: %v %q", out.err, got)
	}
}
