package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const addConfig = `version: 1
name: demo

# where the values are
secretDefaults:
  store: file
  file:
    path: secrets/${env.name}/${secret.group}.${secret.property}

secrets:
  first.secret:
    generate:
      type: uuid
  other.key: {}
  third.secret: {}

# the environments
environments:
  dev: {}
  prod: {}
`

func addProject(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), addConfig)

	return directory
}

func readText(t *testing.T, path string) string {
	t.Helper()

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

// Without a terminal, secret add declares the secret after the last one,
// sets its value in the environment of the command and lists the rest.
func TestSecretAddWithOptions(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := addProject(t)
	config := filepath.Join(directory, "taito.yaml")

	planned := namedRun(t, directory, failingInput{t},
		"secret", "add", "--plan", "--type", "string", "--length", "30", "api-key")

	if planned.err != nil || !strings.Contains(planned.stdout, "# Secret") ||
		!strings.Contains(
			planned.stdout,
			"  api-key.secret:\n    generate:\n      type: string\n",
		) ||
		readText(t, config) != addConfig {
		t.Fatalf("plan: %v\n%s", planned.err, planned.stdout)
	}

	added := namedRun(t, directory, failingInput{t},
		"secret", "add", "--type", "string", "--length", "30", "api-key")

	if added.err != nil {
		t.Fatalf("%v\n%s", added.err, added.stderr)
	}

	want := strings.Replace(
		addConfig,
		"  third.secret: {}\n",
		"  third.secret: {}\n  api-key.secret:\n    generate:\n      type: string\n      length: 30\n",
		1,
	)

	if got := readText(t, config); got != want {
		t.Errorf("taito.yaml:\n%s", got)
	}

	if value := readText(
		t,
		filepath.Join(directory, "secrets/local/api-key.secret"),
	); len(
		value,
	) != 30 {
		t.Errorf("value of %d characters", len(value))
	}

	for _, text := range []string{
		"Declared api-key.secret in taito.yaml",
		"Generated a value (string of 30 characters) in local",
		"Left for you",
		"taito-go secret generate --env dev api-key.secret",
		"taito-go secret generate --env prod api-key.secret",
	} {
		if !strings.Contains(added.stderr, text) {
			t.Errorf("no %q in:\n%s", text, added.stderr)
		}
	}

	if strings.Contains(
		added.stderr,
		readText(t, filepath.Join(directory, "secrets/local/api-key.secret")),
	) {
		t.Error("the value was printed")
	}

	// A secret that is declared is refused, by its short name too.
	again := namedRun(t, directory, failingInput{t}, "secret", "add", "--type", "uuid", "api-key")

	if again.err == nil || !strings.Contains(again.err.Error(), "already declared") {
		t.Errorf("again: %v", again.err)
	}

	// The value of a manual secret comes from stdin, and --from-env copies.
	piped := namedRun(t, directory, strings.NewReader("s3cret"),
		"secret", "add", "--env", "dev", "--type", "manual", "token")

	if piped.err != nil ||
		readText(t, filepath.Join(directory, "secrets/dev/token.secret")) != "s3cret" {
		t.Fatalf("piped: %v\n%s", piped.err, piped.stderr)
	}

	writeFile(t, filepath.Join(directory, "secrets/dev/mail.secret"), "from dev")

	copied := namedRun(t, directory, failingInput{t}, "secret", "add", "--from-env", "dev", "mail")

	if copied.err != nil ||
		readText(t, filepath.Join(directory, "secrets/local/mail.secret")) != "from dev" ||
		!strings.Contains(copied.stderr, "Copied the value from dev to local") ||
		!strings.Contains(
			readText(t, config),
			"  mail.secret:\n    generate:\n      type: manual\n",
		) {
		t.Fatalf("copied: %v\n%s", copied.err, copied.stderr)
	}

	// Without a way to make the value there is nothing to declare.
	bare := namedRun(t, directory, failingInput{t}, "secret", "add", "nameless")

	if bare.err == nil || !strings.Contains(bare.err.Error(), "--type") ||
		strings.Contains(readText(t, config), "nameless") {
		t.Errorf("bare: %v", bare.err)
	}
}

// When the value cannot be set, the declaration stays and the command
// fails with the command that sets the value. --declare-only sets none.
func TestSecretAddKeepsTheDeclaration(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := addProject(t)
	config := filepath.Join(directory, "taito.yaml")

	failed := namedRun(t, directory, failingInput{t}, "secret", "add", "--from-env", "dev", "mail")

	if failed.err == nil ||
		!strings.Contains(
			failed.err.Error(),
			`secret "mail.secret" is declared and has no value in local`,
		) ||
		!strings.Contains(failed.stderr, "taito-go secret generate mail.secret") ||
		!strings.Contains(readText(t, config), "  mail.secret:\n") {
		t.Fatalf("%v\n%s", failed.err, failed.stderr)
	}

	only := namedRun(t, directory, failingInput{t},
		"secret", "add", "--declare-only", "--type", "manual", "hook.url")

	if only.err != nil || !strings.Contains(readText(t, config), "  hook.url:\n") ||
		strings.Contains(only.stderr, "Value in") {
		t.Fatalf("%v\n%s", only.err, only.stderr)
	}

	if _, err := os.Stat(filepath.Join(directory, "secrets/local/hook.url")); err == nil {
		t.Error("--declare-only set a value")
	}

	// A declaration that the configuration does not accept is taken back.
	bad := t.TempDir()
	writeFile(t, filepath.Join(bad, "taito.yaml"), "version: 1\nname: demo\n")

	refused := namedRun(t, bad, failingInput{t}, "secret", "add", "--type", "uuid", "x.secret")

	if refused.err == nil || !strings.Contains(refused.err.Error(), "was not added") ||
		readText(t, filepath.Join(bad, "taito.yaml")) != "version: 1\nname: demo\n" {
		t.Errorf("refused: %v\n%s", refused.err, readText(t, filepath.Join(bad, "taito.yaml")))
	}
}

// In a terminal secret add asks for the name, the suffix and the way to
// make the value, confirms the declaration and offers the other
// environments, where the value can be copied.
func TestSecretAddAsks(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := addProject(t)

	fakeTerminal(t, "typed value", "typed value")

	// The name, the default suffix, "I type or paste it", write it, then
	// dev with a copy from local, and done.
	answers := "api-key\n\n1\n\n2\n2\n1\n"
	asked := namedRun(t, directory, strings.NewReader(answers), "secret", "add")

	if asked.err != nil {
		t.Fatalf("%v\n%s", asked.err, asked.stderr)
	}

	for _, text := range []string{
		"Add a secret to demo",
		"Suffix of the name (secret)",
		"The secret will be named api-key.secret",
		"How is the value made?",
		"1. I type or paste it",
		"Declaration in taito.yaml",
		"Write it?",
		"Add it to another environment?",
		"1. No, I am done",
		"Value for dev",
		"2. Copy from local",
		"Copied the value from local to dev",
		"Summary",
		"Stored the value\n",
		"Copied the value from local\n",
		"- No value yet",
		"taito-go secret generate --env prod api-key.secret",
	} {
		if !strings.Contains(asked.stderr, text) {
			t.Errorf("no %q in:\n%s", text, asked.stderr)
		}
	}

	for _, environment := range []string{"local", "dev"} {
		path := filepath.Join(directory, "secrets", environment, "api-key.secret")

		if readText(t, path) != "typed value" {
			t.Errorf("%s: %q", environment, readText(t, path))
		}
	}

	if !strings.Contains(readText(t, filepath.Join(directory, "taito.yaml")),
		"  api-key.secret:\n    generate:\n      type: manual\n") {
		t.Errorf("taito.yaml:\n%s", readText(t, filepath.Join(directory, "taito.yaml")))
	}

	// "n" at the confirmation writes nothing.
	before := readText(t, filepath.Join(directory, "taito.yaml"))
	declined := namedRun(t, directory, strings.NewReader("other.token\n3\nn\n"), "secret", "add")

	if declined.err == nil || readText(t, filepath.Join(directory, "taito.yaml")) != before {
		t.Errorf("declined: %v", declined.err)
	}
}

// --from-env copies the values of another environment with secret write,
// generate and rotate.
func TestSecretCopyFromEnvironment(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := addProject(t)

	writeFile(t, filepath.Join(directory, "secrets/dev/first.secret"), "dev first")
	writeFile(t, filepath.Join(directory, "secrets/dev/other.key"), "dev other")
	writeFile(t, filepath.Join(directory, "secrets/local/other.key"), "local other")

	written := namedRun(t, directory, failingInput{t},
		"secret", "write", "--create", "--from-env", "dev", "first")

	if written.err != nil ||
		readText(t, filepath.Join(directory, "secrets/local/first.secret")) != "dev first" ||
		!strings.Contains(written.stderr, `Copied secret "first.secret" from dev to local.`) {
		t.Fatalf("write: %v\n%s", written.err, written.stderr)
	}

	// A value that is there needs --replace, which rotate passes.
	kept := namedRun(
		t,
		directory,
		failingInput{t},
		"secret",
		"generate",
		"--from-env",
		"dev",
		"other",
	)

	if kept.err == nil || !strings.Contains(kept.err.Error(), "--replace") {
		t.Errorf("kept: %v", kept.err)
	}

	rotated := namedRun(
		t,
		directory,
		failingInput{t},
		"secret",
		"rotate",
		"other",
		"--from-env",
		"dev",
	)

	if rotated.err != nil ||
		readText(t, filepath.Join(directory, "secrets/local/other.key")) != "dev other" {
		t.Fatalf("rotate: %v\n%s", rotated.err, rotated.stderr)
	}

	// --all copies what the other environment has and names what it lacks.
	writeFile(t, filepath.Join(directory, "secrets/dev/first.secret"), "dev first again")

	all := namedRun(t, directory, failingInput{t},
		"secret", "generate", "--all", "--replace", "--from-env", "dev")

	if all.err != nil ||
		readText(t, filepath.Join(directory, "secrets/local/first.secret")) != "dev first again" ||
		!strings.Contains(
			all.stderr,
			`Left out secret "third.secret", which has no value in dev.`,
		) {
		t.Fatalf("all: %v\n%s", all.err, all.stderr)
	}

	missing := namedRun(
		t,
		directory,
		failingInput{t},
		"secret",
		"generate",
		"--from-env",
		"dev",
		"third",
	)

	if missing.err == nil || !strings.Contains(missing.err.Error(), "has no value in dev to copy") {
		t.Errorf("missing: %v", missing.err)
	}

	for _, args := range [][]string{
		{"secret", "generate", "--from-env", "dev", "--type", "uuid", "third"},
		{"secret", "generate", "--from-env", "local", "third"},
		{"secret", "write", "--from-env", "dev", "--file", "x", "third"},
	} {
		if refused := namedRun(t, directory, failingInput{t}, args...); refused.err == nil {
			t.Errorf("%v was accepted", args)
		}
	}

	plan := namedRun(t, directory, failingInput{t},
		"secret", "generate", "--plan", "--from-env", "dev", "third")

	if plan.err != nil || !strings.Contains(plan.stdout, "# Copy") ||
		!strings.Contains(plan.stdout, "from dev") {
		t.Errorf("plan: %v\n%s", plan.err, plan.stdout)
	}
}
