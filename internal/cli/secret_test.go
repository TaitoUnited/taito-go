package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const secretConfig = `version: 1
kubernetes: {context: ctx, namespace: ns}
secrets:
  token: {google: {project: demo-dev, name: registry-token}}
  jwt: {kubernetes: {name: demo-server, key: JWT_SECRET}}
`

// secretRun runs taito with args against runner in a project with secrets.
func secretRun(t *testing.T, runner *processtest.Runner, stdin string, args ...string) result {
	t.Helper()
	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(secretConfig),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func TestSecretWriteCreatesAMissingSecret(t *testing.T) {
	const kubectl = "kubectl --context ctx --namespace ns "

	// Without --create a missing secret is an error.
	runner := &processtest.Runner{}
	runner.On("gcloud", "--project=demo-dev", "secrets", "versions", "add").
		Fails(1, "ERROR: NOT_FOUND: Secret not found")

	if out := secretRun(
		t, runner, "value", "secret", "write", "--env", "local", "token",
	); out.err == nil || !strings.Contains(out.err.Error(), "secret not found") {
		t.Errorf("write without --create: %v", out.err)
	}

	runner = &processtest.Runner{}
	runner.On("gcloud", "--project=demo-dev", "secrets", "versions", "add").
		Fails(1, "ERROR: NOT_FOUND: Secret not found")

	out := secretRun(t, runner, "value", "secret", "write", "--env", "local", "--create", "token")
	want := "gcloud --project=demo-dev secrets versions add registry-token --data-file=-\n" +
		"gcloud --project=demo-dev secrets create registry-token --replication-policy=automatic --data-file=-\n"

	if out.err != nil || runner.Text()+"\n" != want {
		t.Errorf("write --create: %v\n%s", out.err, runner.Text())
	}

	// A Kubernetes secret is created in its namespace, which is not created.
	runner = &processtest.Runner{}
	out = secretRun(t, runner, "value", "secret", "write", "--env", "local", "--create", "jwt")
	want = kubectl + "get secret --ignore-not-found -o json -- demo-server\n" + kubectl + "create --filename=-\n"

	if out.err != nil || runner.Text()+"\n" != want {
		t.Errorf("write --create: %v\n%s", out.err, runner.Text())
	}

	if input := runner.Inputs[1]; !strings.Contains(input, `"JWT_SECRET":"dmFsdWU="`) ||
		!strings.Contains(input, `"namespace":"ns"`) {
		t.Errorf("created secret: %s", input)
	}
}

func TestSecretGenerate(t *testing.T) {
	const kubectl = "kubectl --context ctx --namespace ns "

	// An existing secret without the key gets the key.
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get").
		Returns(`{"data":{"OTHER":"eA=="}}`)

	out := secretRun(t, runner, "", "secret", "generate", "--env", "local", "--length", "12", "jwt")
	want := strings.Repeat(kubectl+"get secret --ignore-not-found -o json -- demo-server\n", 2) +
		kubectl + "patch secret --type=merge --patch-file=/dev/stdin -- demo-server\n"

	if out.err != nil || runner.Text()+"\n" != want {
		t.Fatalf("generate: %v\n%s", out.err, runner.Text())
	}

	if out.stdout != "" || !strings.Contains(out.stderr, `Stored a new value of secret "jwt"`) {
		t.Errorf("output: %q %q", out.stdout, out.stderr)
	}

	// 12 characters are 16 in base64.
	if input := runner.Inputs[2]; len(input) != len(`{"data":{"JWT_SECRET":""}}`)+16 {
		t.Errorf("patch: %s", input)
	}

	// A secret with a value is kept unless --replace is given.
	for _, test := range []struct {
		args  []string
		calls int
	}{
		{[]string{"secret", "generate", "--env", "local", "jwt"}, 1},
		{[]string{"secret", "generate", "--env", "local", "--replace", "--type", "uuid", "jwt"}, 3},
	} {
		runner := &processtest.Runner{}
		runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get").
			Returns(`{"data":{"JWT_SECRET":"eA=="}}`)

		out := secretRun(t, runner, "", test.args...)

		if kept := test.calls == 1; (out.err != nil) != kept || len(runner.Calls) != test.calls {
			t.Errorf("%q: %v\n%s", test.args, out.err, runner.Text())
		}
	}

	// The error names the option at fault.
	for flag, args := range map[string][]string{
		"--type hex: ": {"secret", "generate", "--env", "local", "--type", "hex", "jwt"},
		"--length 4: ": {"secret", "generate", "--env", "local", "--type", "uuid", "--length", "4", "jwt"},
		"--length 0: ": {"secret", "generate", "--env", "local", "--length", "0", "jwt"},
	} {
		if out := secretRun(
			t,
			&processtest.Runner{},
			"",
			args...); out.err == nil || !strings.HasPrefix(out.err.Error(), flag) ||
			len(out.runner.Calls) != 0 {
			t.Errorf("%q: accepted or wrong option: %v", args, out.err)
		}
	}

	// A plan reads and stores nothing; it names the method and the store.
	out = secretRun(
		t,
		&processtest.Runner{},
		"",
		"secret",
		"generate",
		"--env",
		"local",
		"--plan",
		"--type",
		"words",
		"token",
	)

	if out.err != nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout, "token  6 words  Google Secret Manager") {
		t.Errorf("plan: %v %q", out.err, out.stdout)
	}
}
