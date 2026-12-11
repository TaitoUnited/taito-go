package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestDatabaseCommandsStartTheirProxy(t *testing.T) {
	const config = `version: 1
kubernetes:
  context: ctx
  namespace: ns
  targets:
    postgres: {selector: app=postgres}
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5433
    name: demo
    proxy: {kubernetes: {target: postgres, port: 5432}}
  direct: {dialect: postgres, host: db.example.com, name: demo, proxy: {kubernetes: {target: postgres, port: 5432}}}
`

	// The proxy is a real process: a kubectl that reports the forward and
	// records its arguments.
	tools := t.TempDir()
	started := filepath.Join(tools, "started")
	script := "#!/bin/sh\necho \"$@\" >> " + started + "\necho 'Forwarding from 127.0.0.1:5433 -> 5432'\nexec sleep 30\n"

	if err := os.WriteFile(filepath.Join(tools, "kubectl"), []byte(script), 0o755); err != nil { //nolint:gosec // an executable
		t.Fatal(err)
	}

	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))

	invokeProxy := func(open bool, args ...string) (result, string) {
		t.Helper()

		// The port opens once the proxy has started.
		previous := listening
		listening = func(string) bool {
			_, err := os.Stat(started)
			return open || err == nil
		}

		defer func() { listening = previous }()

		directory := t.TempDir()

		if err := os.WriteFile(filepath.Join(directory, "taito.yaml"), []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods").
			Returns(`{"items": [{"metadata": {"name": "postgres-0"}, "spec": {"containers": [{"name": "db"}]}, "status": {"phase": "Running"}}]}`)

		app := &App{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Runner: runner, Dir: directory}
		err := run(context.Background(), app, args)
		forwarded, _ := os.ReadFile(started)
		_ = os.Remove(started)

		return result{stdout.String(), stderr.String(), err, runner}, string(forwarded)
	}

	out, forwarded := invokeProxy(false, "database", "status", "--env", "local", "app")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	if want := "--context ctx --namespace ns port-forward postgres-0 5433:5432 --address 127.0.0.1\n"; forwarded != want {
		t.Errorf("proxy: %q, want %q", forwarded, want)
	}

	if calls := out.runner.Lines(); len(calls) != 2 || !strings.HasPrefix(calls[1], "psql ") {
		t.Errorf("commands: %q", calls)
	}

	if !strings.Contains(out.stderr, `Starting the proxy of database "app" on 127.0.0.1:5433.`) {
		t.Errorf("stderr: %q", out.stderr)
	}

	// No proxy starts when the port is open, under 'taito database proxy',
	// for a host that is not this computer, or for a plan.
	t.Run("skipped", func(t *testing.T) {
		for name, test := range map[string]struct {
			open   bool
			active string
			args   []string
		}{
			"open port":    {true, "", []string{"database", "status", "--env", "local", "app"}},
			"proxy active": {false, "true", []string{"database", "status", "--env", "local", "app"}},
			"remote host":  {false, "", []string{"database", "status", "--env", "local", "direct"}},
			"plan":         {false, "", []string{"database", "status", "--env", "local", "--plan", "app"}},
		} {
			t.Setenv(database.ProxyActive, test.active)

			if out, forwarded := invokeProxy(test.open, test.args...); out.err != nil || forwarded != "" {
				t.Errorf("%s: started %q: %v", name, forwarded, out.err)
			}
		}
	})
}

// taito database proxy TARGET -- COMMAND runs the command once the port
// accepts connections, which may be a moment after the proxy reports that
// it is ready.
func TestDatabaseProxyCommandWaitsForThePort(t *testing.T) {
	const config = `version: 1
kubernetes:
  context: ctx
  namespace: ns
  targets:
    postgres: {selector: app=postgres}
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5433
    name: demo
    proxy: {kubernetes: {target: postgres, port: 5432}}
`

	tools := t.TempDir()
	script := "#!/bin/sh\necho 'Forwarding from 127.0.0.1:6000 -> 5432'\nexec sleep 30\n"

	if err := os.WriteFile(filepath.Join(tools, "kubectl"), []byte(script), 0o755); err != nil { //nolint:gosec // an executable
		t.Fatal(err)
	}

	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))

	// The port opens at the third check.
	var checks atomic.Int32

	previous := listening
	listening = func(address string) bool {
		return address == "127.0.0.1:6000" && checks.Add(1) >= 3
	}

	t.Cleanup(func() { listening = previous })

	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "taito.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	checked := int32(0)
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods").
		Returns(`{"items": [{"metadata": {"name": "postgres-0"}, "spec": {"containers": [{"name": "db"}]}, "status": {"phase": "Running"}}]}`)
	runner.On("client").Respond = func(process.Command) string {
		checked = checks.Load()
		return ""
	}

	app := &App{Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr, Runner: runner, Dir: directory}

	if err := run(context.Background(), app, []string{"database", "proxy", "--env", "local", "app", "6000", "--", "client"}); err != nil {
		t.Fatal(err, stderr.String())
	}

	if calls := runner.Lines(); len(calls) != 2 || calls[1] != "client" || checked < 3 {
		t.Errorf("ran %q after %d port checks", calls, checked)
	}

	// A running proxy prints no JSON.
	var usage UsageError

	out := invoke(t, config, "database", "proxy", "--output", "json", "app")

	if !errors.As(out.err, &usage) || len(out.runner.Calls) != 0 {
		t.Errorf("--output json: ran %q: %v", out.runner.Text(), out.err)
	}
}
