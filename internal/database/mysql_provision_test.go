package database

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func testMySQLProvision() MySQLProvision {
	return MySQLProvision{
		Connection: Connection{
			Host:        "db",
			Port:        "3306",
			Name:        "demo_app",
			Credentials: Credentials{User: "root"},
		},
		Application: Credentials{User: "app", Password: "application-password-20'\\!!"},
		Viewer:      Credentials{User: "viewer", Password: "view-only-password-20!!"},
		Manager:     Credentials{User: "manager", Password: "manager-password-20!!"},
	}
}

func TestMySQLProvisionRecreateSQL(t *testing.T) {
	request := testMySQLProvision()
	runner := &processtest.Runner{}
	request.Runner, request.Streams = runner, process.IO{}

	if err := request.Run(t.Context(), "recreate"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"DROP USER IF EXISTS 'app'@'%'",
		"DROP DATABASE IF EXISTS `demo_app`",
		"CREATE USER IF NOT EXISTS 'app'@'%' IDENTIFIED BY 'application-password-20''\\!!'",
		"GRANT SELECT ON `demo\\_app`.* TO 'viewer'@'%'",
	}

	if len(runner.Calls) != len(want) || strings.Contains(runner.Text(), "application-password") {
		t.Fatalf("unexpected tool invocations %v", runner.Lines())
	}

	for i, statement := range want {
		if !strings.Contains(runner.Inputs[i], statement) {
			t.Errorf("step %d did not contain the expected SQL", i+1)
		}
	}
}

func TestMySQLProvisionValidatesBeforeDropping(t *testing.T) {
	request := testMySQLProvision()
	request.Application.Password = "short"
	runner := &processtest.Runner{}
	request.Runner, request.Streams = runner, process.IO{}

	if err := request.Run(t.Context(), "recreate"); err == nil || len(runner.Calls) != 0 {
		t.Fatalf("ran %v and returned %v", runner.Lines(), err)
	}
}

func TestMySQLProvisionUsesProjectScript(t *testing.T) {
	request := testMySQLProvision()
	request.ProjectScripts = t.TempDir()
	path := filepath.Join(request.ProjectScripts, "create-users.sql")

	if err := os.WriteFile(path, []byte("-- use @passwordapp in project SQL\n"), 0600); err != nil {
		t.Fatal(err)
	}

	runner := &processtest.Runner{}
	request.Runner, request.Streams = runner, process.IO{}

	if err := request.Run(t.Context(), "create-users"); err != nil {
		t.Fatal(err)
	}

	sql := runner.Inputs[0]

	if !strings.Contains(sql, "SET @passwordapp=CONVERT(X'") ||
		!strings.Contains(sql, "-- use @passwordapp in project SQL") ||
		strings.Contains(sql, request.Application.Password) {
		t.Fatal("the script did not receive the compatibility variables safely")
	}
}
