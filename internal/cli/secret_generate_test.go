package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const generateConfig = `version: 1
secrets:
  passphrase: {file: {path: secrets/passphrase}, generate: {type: words, length: 3}}
  admin: {file: {path: secrets/admin}, generate: {type: manual, length: 10}}
  session: {file: {path: secrets/session}, generate: {type: string, length: 12}}
  other: {file: {path: secrets/other}}
environments:
  dev: {}
`

// generateRun runs taito with args in directory, which holds generateConfig.
func generateRun(t *testing.T, directory string, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func generateProject(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), generateConfig)

	return directory
}

func readSecretFile(t *testing.T, directory, name string) string {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(directory, "secrets", name))

	if err != nil {
		return ""
	}

	return string(data)
}

// fakeTerminal makes stdin a terminal whose hidden lines are answers.
func fakeTerminal(t *testing.T, answers ...string) {
	t.Helper()

	previousTerminal, previousRead := stdinIsTerminal, readHidden
	stdinIsTerminal = func(io.Reader) bool { return true }
	readHidden = func(context.Context, io.Reader) (string, error) {
		if len(answers) == 0 {
			return "", io.EOF
		}

		answer := answers[0]
		answers = answers[1:]

		return answer, nil
	}

	t.Cleanup(func() { stdinIsTerminal, readHidden = previousTerminal, previousRead })
}

func TestSecretGenerateAll(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := generateProject(t)

	// The plan names the methods of the secrets with a generate setting.
	out := generateRun(t, directory, "secret", "generate", "--all", "--plan")

	for _, want := range []string{"admin       typed by hand, at least 10 characters", "passphrase  3 words", "session     string of 12 characters"} {
		if out.err != nil || !strings.Contains(out.stdout, want) ||
			strings.Contains(out.stdout, "secrets/other") {
			t.Errorf("plan lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	if entries, _ := os.ReadDir(filepath.Join(directory, "secrets")); len(entries) != 0 {
		t.Errorf("the plan stored %d secrets", len(entries))
	}

	// Without a terminal the manual secret fails before anything is stored.
	out = generateRun(t, directory, "secret", "generate", "--all")

	if out.err == nil ||
		out.err.Error() != `secret "admin" is typed by hand (generate type manual), which needs a terminal; `+
			`run the command in a terminal, or store the value with 'taito-go secret write admin'` {
		t.Errorf("manual without a terminal: %v", out.err)
	}

	if readSecretFile(t, directory, "session") != "" {
		t.Error("a secret was stored before the prompt failed")
	}

	// A short value and a mismatch are asked again.
	fakeTerminal(
		t,
		"short",
		"short",
		"long enough 1",
		"long enough 2",
		"long enough",
		"long enough",
	)

	out = generateRun(t, directory, "secret", "generate", "--all")

	if out.err != nil {
		t.Fatal(out.err)
	}

	if got := readSecretFile(t, directory, "admin"); got != "long enough" {
		t.Errorf("admin: %d characters", len(got))
	}

	if got := strings.Split(readSecretFile(t, directory, "passphrase"), "-"); len(got) != 3 {
		t.Errorf("passphrase: %d words", len(got))
	}

	if got := readSecretFile(t, directory, "session"); len(got) != 12 {
		t.Errorf("session: %d characters", len(got))
	}

	if readSecretFile(t, directory, "other") != "" || strings.Contains(out.stderr, "long enough") {
		t.Errorf("stderr: %s", out.stderr)
	}

	for _, want := range []string{"The values differ. Try again.", "fewer than 10 characters", `Stored a new value of secret "session"`} {
		if !strings.Contains(out.stderr, want) {
			t.Errorf("stderr lacks %q: %s", want, out.stderr)
		}
	}

	// Again, every secret is kept.
	session := readSecretFile(t, directory, "session")
	out = generateRun(t, directory, "secret", "generate", "--all")

	if out.err != nil || readSecretFile(t, directory, "session") != session ||
		!strings.Contains(out.stderr, `Kept secret "session", which has a value.`) {
		t.Errorf("second run: %v %s", out.err, out.stderr)
	}

	// Named secrets with values fail without --replace, before anything is stored.
	out = generateRun(t, directory, "secret", "generate", "session", "passphrase", "other")

	if out.err == nil ||
		out.err.Error() != `secrets "passphrase", "session" have values; pass --replace to store new ones` ||
		readSecretFile(t, directory, "other") != "" {
		t.Errorf("named: %v", out.err)
	}

	// --replace outside local asks; without a terminal it needs --yes.
	stdinIsTerminal = func(io.Reader) bool { return false }
	out = generateRun(t, directory, "secret", "generate", "--env", "dev", "--replace", "session")

	if out.err == nil || !strings.Contains(out.err.Error(), "--yes") ||
		readSecretFile(t, directory, "session") != session {
		t.Errorf("replace in dev: %v", out.err)
	}

	out = generateRun(
		t,
		directory,
		"secret",
		"generate",
		"--env",
		"dev",
		"--replace",
		"--yes",
		"--type",
		"string",
		"session",
		"other",
	)

	if out.err != nil || readSecretFile(t, directory, "session") == session ||
		len(readSecretFile(t, directory, "other")) != 40 {
		t.Errorf("replace --yes: %v", out.err)
	}

	// Option mistakes.
	for args, want := range map[string]string{
		"--all session":     "name the secrets to generate, or pass --all, not both",
		"":                  "name the secrets to generate, or pass --all for every secret with a generate setting",
		"--all --length 9":  "--type and --length apply to the secrets that you name",
		"--type hex other":  "--type hex: ",
		"--length -1 other": "--length -1: give a length of at least 1",
	} {
		out := generateRun(
			t,
			directory,
			append([]string{"secret", "generate"}, strings.Fields(args)...)...)

		if out.err == nil || !strings.Contains(out.err.Error(), want) {
			t.Errorf("%q: %v", args, out.err)
		}
	}
}

func TestSecretRemove(t *testing.T) {
	directory := generateProject(t)
	writeFile(t, filepath.Join(directory, "secrets", "session"), "x")

	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return false }

	t.Cleanup(func() { stdinIsTerminal = previous })

	if out := generateRun(
		t, directory, "secret", "remove", "session",
	); out.err == nil || !strings.Contains(out.err.Error(), "--yes") {
		t.Errorf("remove without --yes: %v", out.err)
	}

	out := generateRun(t, directory, "secret", "remove", "--plan", "session", "other")

	if out.err != nil || !strings.Contains(out.stdout, "session  file ") ||
		readSecretFile(t, directory, "session") != "x" {
		t.Errorf("plan: %v %s", out.err, out.stdout)
	}

	// The files of local are the files of dev too: --all keeps them.
	out = generateRun(t, directory, "secret", "remove", "--all", "--yes")

	if out.err != nil || readSecretFile(t, directory, "session") != "x" ||
		!strings.Contains(out.stderr, `Kept secret "session", which dev has in the same store.`) {
		t.Errorf("--all: %v %s", out.err, out.stderr)
	}

	out = generateRun(t, directory, "secret", "remove", "--yes", "session", "other")

	if out.err != nil || readSecretFile(t, directory, "session") != "" ||
		!strings.Contains(out.stderr, `Deleted secret "session".`) {
		t.Errorf("remove: %v %s", out.err, out.stderr)
	}
}

func TestSecretRemoveDeletesFromTheStores(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "patch").
		Fails(1, `Error from server (NotFound): secrets "demo-server" not found`)

	out := secretRun(t, runner, "", "secret", "remove", "--env", "local", "--yes", "token", "jwt")
	want := "kubectl --context ctx --namespace ns patch secret --type=merge --patch-file=/dev/stdin -- demo-server\n" +
		"gcloud --project=demo-dev secrets delete registry-token --quiet"

	if out.err != nil || runner.Text() != want ||
		runner.Inputs[0] != `{"data":{"JWT_SECRET":null}}` {
		t.Errorf("remove: %v\n%s\n%v", out.err, runner.Text(), runner.Inputs)
	}
}

func TestEnvironmentDestroyDeletesTheSecretsOnRequest(t *testing.T) {
	config := strings.Replace(environmentFixture, "environments:\n", "secrets:\n"+
		"  jwt: {kubernetes: {name: demo-server, key: JWT}}\n"+
		"  registry: {google: {project: shared, name: registry-token}}\n"+
		"environments:\n", 1)

	// Without --secrets nothing is deleted.
	out := invoke(t, config, "environment", "destroy", "--env", "dev", "--yes")

	if out.err != nil || strings.Contains(out.runner.Text(), "patch secret") {
		t.Fatalf("destroy: %v\n%s", out.err, out.runner.Text())
	}

	// The confirmation names the secrets.
	out = invoke(t, config, "environment", "destroy", "--env", "dev", "--secrets")

	if out.err == nil || !strings.Contains(out.err.Error(), "--yes") || len(out.runner.Calls) != 0 {
		t.Errorf("unconfirmed: %v", out.err)
	}

	// The plan has the deletion, after the workflow; the shared secret is kept.
	out = invoke(t, config, "environment", "destroy", "--env", "dev", "--secrets", "--plan")
	deletion := "kubectl --context ctx --namespace dev-demo patch secret --type=merge --patch-file=/dev/stdin -- demo-server"

	if out.err != nil || !strings.Contains(out.stdout, deletion) ||
		strings.Contains(out.stdout, "registry-token") ||
		!strings.Contains(
			out.stderr,
			`Kept secret "registry", which local has in the same store.`,
		) {
		t.Errorf("plan: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}

	out = invoke(t, config, "environment", "destroy", "--env", "dev", "--secrets", "--yes")
	lines := out.runner.Lines()

	if out.err != nil || len(lines) == 0 || lines[len(lines)-1] != deletion ||
		!strings.Contains(out.stderr, `Deleted secret "jwt".`) {
		t.Errorf("destroy --secrets: %v\n%s", out.err, out.runner.Text())
	}
}
