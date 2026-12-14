package database

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func testPostgresProvision(t *testing.T) PostgresProvision {
	t.Helper()

	return PostgresProvision{
		Connection: Connection{
			Name:        "app_db",
			Host:        "db",
			Port:        "15432",
			Credentials: Credentials{User: "admin"},
		},
		Template:      "template0",
		Collation:     "C.UTF-8",
		Master:        "postgres",
		PluginScripts: filepath.Join("..", "..", "legacy", "plugins", "postgres-db", "resources"),
		Manager:       Credentials{User: "build", Password: "manager-password-20!!"},
		Application:   Credentials{User: "app", Password: "application-password-20'\\\n!!"},
	}
}

func TestPostgresProvisionSelectsOverrideAndStopsOnFailure(t *testing.T) {
	request := testPostgresProvision(t)
	request.ProjectScripts = t.TempDir()
	script := filepath.Join(request.ProjectScripts, "create.sql")

	if err := os.WriteFile(script, []byte("-- project override"), 0600); err != nil {
		t.Fatal(err)
	}

	runner := &processtest.Runner{}
	runner.On("psql").Once().Returns("")
	runner.On("psql").Fails(47, "create failed")

	var output bytes.Buffer

	request.Runner, request.Streams = runner, process.IO{Stdout: &output, Stderr: &output}

	if err := request.Run(t.Context(), "create"); err == nil {
		t.Fatal("create should fail")
	}

	if len(runner.Calls) != 2 || !strings.Contains(runner.Text(), script) ||
		strings.Contains(
			runner.Text(),
			"grant-users.sql",
		) || !strings.Contains(output.String(), "create failed") {
		t.Fatalf("ran %v, output %q", runner.Lines(), output.String())
	}
}

func TestPostgresProvisionPassesRoleSecretsThroughStdin(t *testing.T) {
	request := testPostgresProvision(t)
	runner := &processtest.Runner{}
	request.Runner, request.Streams = runner, process.IO{}

	if err := request.Run(t.Context(), "create-users"); err != nil {
		t.Fatal(err)
	}

	if len(runner.Calls) != 1 || strings.Contains(runner.Text(), "manager-password") ||
		!strings.Contains(runner.Text(), "-f - -f") ||
		!strings.Contains(
			runner.Inputs[0],
			"\\set passwordapp 'application-password-20\\'\\\\\\n!!'",
		) {
		t.Fatal("role passwords were not passed as psql input")
	}
}
