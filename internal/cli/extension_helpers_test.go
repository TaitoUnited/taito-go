package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// fakeStep sets up the context and output files of a running step and
// returns the output file.
func fakeStep(t *testing.T, context string) string {
	t.Helper()

	directory := t.TempDir()
	contextFile, outputFile := filepath.Join(
		directory,
		"context.json",
	), filepath.Join(
		directory,
		"output.jsonl",
	)
	writeFile(t, contextFile, context)
	writeFile(t, outputFile, "")
	t.Setenv(ext.ContextVariable, contextFile)
	t.Setenv(ext.OutputVariable, outputFile)

	return outputFile
}

// invokeWithInput runs taito with stdin.
func invokeWithInput(t *testing.T, stdin string, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    t.TempDir(),
	}
	err := run(t.Context(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

const helperContext = `{"protocol":1,"command":"db-connect","target":"report",
"secrets":[{"name":"db.password","variable":"TEST_DB_PASSWORD"},{"name":"api.key"},{"name":"rep-db-app.password","variable":"TEST_REP_PASSWORD"},
{"name":"rep-db-mgr.password","variable":"TEST_REP_MANAGER_PASSWORD"},{"name":"empty","variable":"TEST_EMPTY"},{"name":"not.fetched","variable":"TEST_NOT_FETCHED"}],
"databases":[{"target":"database","type":"pg","name":"main","host":"127.0.0.1","port":"5001","user":"main_app","passwordSecret":"main-db-app.password"},
{"target":"report","type":"mysql","name":"rep","host":"db host","port":"3306","user":"rep_app","passwordSecret":"rep-db-app.password",
"managerUser":"rep","managerPasswordSecret":"rep-db-mgr.password"}]}`

func TestExtSecretHelpers(t *testing.T) {
	t.Setenv(ext.ContextVariable, "")

	got := invoke(t, "", "ext", "secret", "get", "db.password")

	if got.err == nil || !strings.Contains(got.err.Error(), "run the step from Taito") {
		t.Fatalf("get outside a step: %v", got.err)
	}

	output := fakeStep(t, helperContext)
	t.Setenv("TEST_DB_PASSWORD", "s3 'cret")

	if got := invoke(
		t, "", "ext", "secret", "get", "db.password",
	); got.err != nil || got.stdout != "s3 'cret\n" {
		t.Fatalf("get %q, %v", got.stdout, got.err)
	}

	if got := invoke(
		t, "", "ext", "secret", "get", "api.key",
	); got.err == nil || !strings.Contains(got.err.Error(), "secretEnv") {
		t.Fatalf("get without secretEnv: %v", got.err)
	}

	// An empty variable is an empty secret; a missing one was not fetched.
	t.Setenv("TEST_EMPTY", "")

	if got := invoke(t, "", "ext", "secret", "get", "empty"); got.err != nil || got.stdout != "\n" {
		t.Fatalf("get an empty secret %q, %v", got.stdout, got.err)
	}

	if got := invoke(
		t, "", "ext", "secret", "get", "not.fetched",
	); !errors.Is(got.err, ext.ErrSecretNotFetched) || got.stdout != "" {
		t.Fatalf("get a secret that was not fetched %q, %v", got.stdout, got.err)
	}

	if got := invokeWithInput(
		t, "x", "ext", "secret", "set", "other",
	); !errors.Is(got.err, ext.ErrSecret) {
		t.Fatalf("set an unknown secret: %v", got.err)
	}

	if got := invokeWithInput(
		t, "generated\n", "ext", "secret", "set", "api.key",
	); got.err != nil || got.stdout != "" {
		t.Fatalf("set %q, %v", got.stdout, got.err)
	}

	if data, _ := os.ReadFile(
		output,
	); string(
		data,
	) != `{"type":"secret","name":"api.key","value":"generated"}`+"\n" {
		t.Fatalf("output %q", data)
	}

	t.Setenv(ext.OutputVariable, "")

	if got := invokeWithInput(
		t, "x", "ext", "secret", "set", "api.key",
	); got.err == nil || !strings.Contains(got.err.Error(), ext.OutputVariable) {
		t.Fatalf("set without an output file: %v", got.err)
	}
}

func TestExtDatabaseEnv(t *testing.T) {
	fakeStep(t, helperContext)
	t.Setenv("TEST_REP_PASSWORD", "pa$$")

	got := invoke(t, "", "ext", "database", "env", "--password")
	want := "export database_type=mysql\nexport database_name=rep\nexport database_host='db host'\nexport database_port=3306\n" +
		"export database_username=rep_app\nexport database_password='pa$$'\n"

	if got.err != nil || got.stdout != want {
		t.Fatalf("env %q, %v", got.stdout, got.err)
	}

	got = invoke(t, "", "ext", "database", "env", "database", "-o", "json")

	if got.err != nil ||
		got.stdout != `{"schemaVersion":1,"target":"database","type":"pg","name":"main","host":"127.0.0.1","port":"5001","user":"main_app","passwordSecret":"main-db-app.password","username":"main_app"}`+"\n" {
		t.Fatalf("json %q, %v", got.stdout, got.err)
	}

	// The manager user, such as for migrations, with its own password secret.
	t.Setenv("TEST_REP_MANAGER_PASSWORD", "m4nager")

	got = invoke(t, "", "ext", "database", "env", "--role", "manager", "--password")
	want = strings.NewReplacer("rep_app", "rep", "'pa$$'", "m4nager").Replace(want)

	if got.err != nil || got.stdout != want {
		t.Fatalf("manager env %q, %v", got.stdout, got.err)
	}

	got = invoke(t, "", "ext", "database", "env", "--role", "manager", "-o", "json")

	if got.err != nil ||
		!strings.Contains(
			got.stdout,
			`"managerUser":"rep","managerPasswordSecret":"rep-db-mgr.password","username":"rep"}`,
		) {
		t.Fatalf("manager json %q, %v", got.stdout, got.err)
	}

	if got := invoke(
		t, "", "ext", "database", "env", "database", "--role", "manager", "--password",
	); !errors.Is(got.err, ext.ErrSecret) {
		t.Fatalf("manager password without a secret: %v", got.err)
	}

	if got := invoke(
		t, "", "ext", "database", "env", "--role", "viewer",
	); got.err == nil || !strings.Contains(got.err.Error(), "--role") {
		t.Fatalf("unknown role: %v", got.err)
	}

	if got := invoke(
		t, "", "ext", "database", "env", "database", "--password",
	); !errors.Is(got.err, ext.ErrSecret) {
		t.Fatalf("password of an undeclared secret: %v", got.err)
	}

	if got := invoke(t, "", "ext", "database", "env", "other"); got.err == nil {
		t.Fatal("printed an unknown database")
	}
}
