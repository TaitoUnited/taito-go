package cli

import (
	"bytes"
	"context"
	"encoding/json"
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

	//nolint:gosec // an executable
	if err := os.WriteFile(filepath.Join(tools, "kubectl"), []byte(script), 0o755); err != nil {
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

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods").
			Returns(`{"items": [{"metadata": {"name": "postgres-0"}, "spec": {"containers": [{"name": "db"}]}, "status": {"phase": "Running"}}]}`)

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}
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

	// A drop does not go through a port that something else opened: it
	// may be the proxy of another environment.
	for _, args := range [][]string{
		{"database", "drop", "--env", "local", "--yes", "app"},
		{"database", "recreate", "--env", "local", "--yes", "app"},
		// An import and a restore replace data.
		{"database", "import", "--env", "local", "--yes", "app", "dump.sql"},
	} {
		out, forwarded = invokeProxy(true, args...)

		if out.err == nil || !strings.Contains(out.err.Error(), "Taito did not open it") ||
			forwarded != "" || len(out.runner.Lines()) != 0 {
			t.Errorf("%v on an open port: %v, proxy %q, commands %q",
				args, out.err, forwarded, out.runner.Lines())
		}
	}

	if out, _ = invokeProxy(true, "database", "status", "--env", "local", "app"); out.err != nil ||
		!strings.Contains(out.stderr, "is open already") {
		t.Errorf("status on an open port: %v\n%s", out.err, out.stderr)
	}

	// A step inside the proxy of its own run uses it without a note: the
	// open port is no proxy of another environment.
	t.Run("nested", func(t *testing.T) {
		previous := listening
		listening = func(string) bool {
			_, err := os.Stat(started)
			return err == nil
		}

		defer func() {
			listening = previous

			_ = os.Remove(started)
		}()

		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		var stderr bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods").
			Returns(`{"items": [{"metadata": {"name": "postgres-0"}, "spec": {"containers": [{"name": "db"}]}, "status": {"phase": "Running"}}]}`)

		app := &App{Stdout: &stderr, Stderr: &stderr, Runner: runner, Dir: directory}
		file, err := app.load()

		if err != nil {
			t.Fatal(err)
		}

		effective, err := file.Resolve("local")

		if err != nil {
			t.Fatal(err)
		}

		inner := false
		err = app.throughProxy(
			context.Background(),
			effective,
			"app",
			func(ctx context.Context) error {
				return app.throughProxy(ctx, effective, "app", func(context.Context) error {
					inner = true

					return nil
				})
			},
		)

		if err != nil || !inner || strings.Contains(stderr.String(), "open already") ||
			strings.Count(stderr.String(), "Starting the proxy") != 1 {
			t.Errorf("nested: %v, %q", err, stderr.String())
		}
	})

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

			if out, forwarded := invokeProxy(
				test.open,
				test.args...); out.err != nil ||
				forwarded != "" {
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

	//nolint:gosec // an executable
	if err := os.WriteFile(filepath.Join(tools, "kubectl"), []byte(script), 0o755); err != nil {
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

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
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

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}

	if err := run(
		context.Background(),
		app,
		[]string{"database", "proxy", "--env", "local", "app", "6000", "--", "client"},
	); err != nil {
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

// TestDatabasePlansTellWhetherTheProxyStarts names the proxy that the
// commands start around their steps, and says when they start none: an
// inherited Cloud SQL proxy whose host is not this computer, as in a local
// environment that sets host to a Compose service, is not started, and
// the steps connect to that host.
func TestDatabasePlansTellWhetherTheProxyStarts(t *testing.T) {
	const config = `version: 1
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5001
    name: demo_dev
    user: demo
    proxy: {cloudSQL: {project: acme-dev, region: europe-north1, instance: acme-dev}}
environments:
  dev: {}
  local:
    databases:
      app: {host: demo-database, port: 5432, name: demo_local}
  compose:
    databases:
      app: {host: demo-database, port: 5432, name: demo_local, proxy: {cloudSQL: null, local: {port: 7680}}}
`

	for _, test := range []struct {
		args       []string
		proxy      string
		connection string
	}{
		{[]string{"database", "connect", "--env", "dev", "app"},
			"Cloud SQL proxy of acme-dev:europe-north1:acme-dev on 127.0.0.1:5001, started unless the port is open", "-h 127.0.0.1 -p 5001"},
		{[]string{"database", "drop", "--env", "dev", "app"},
			"Cloud SQL proxy of acme-dev:europe-north1:acme-dev on 127.0.0.1:5001, started unless the port is open", "-h 127.0.0.1 -p 5001"},
		{[]string{"database", "connect", "--env", "local", "app"},
			"none: host demo-database is not this computer, so a Cloud SQL proxy does not start", "-h demo-database -p 5432"},
		{[]string{"database", "connect", "--env", "compose", "app"}, "", "-h 127.0.0.1 -p 7680"},
	} {
		out := invoke(t, config, append(test.args, "--plan")...)

		if out.err != nil || len(out.runner.Calls) != 0 ||
			!strings.Contains(out.stdout, test.connection) {
			t.Fatalf("%q: %v\n%s", test.args, out.err, out.stdout)
		}

		if line := "# Proxy"; test.proxy == "" && strings.Contains(out.stdout, line) ||
			test.proxy != "" && !strings.Contains(out.stdout, test.proxy) {
			t.Errorf("%q: want proxy %q:\n%s", test.args, test.proxy, out.stdout)
		}

		var plan processPlan

		out = invoke(t, config, append(test.args, "--plan", "--output", "json")...)

		if err := json.Unmarshal(
			[]byte(out.stdout),
			&plan,
		); err != nil ||
			plan.Proxy != test.proxy {
			t.Errorf("%q: json proxy %q, %v", test.args, plan.Proxy, err)
		}
	}
}
