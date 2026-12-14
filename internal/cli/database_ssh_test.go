package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const sshProxyConfig = `version: 1
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5432
    name: demo
    user: demo
    proxy: {ssh: {server: deploy@app1.example.com, port: 6432}}
environments:
  prod: {}
`

// sshTunnelArguments are the arguments of the SSH tunnel of sshProxyConfig.
const sshTunnelArguments = "-N -o BatchMode=yes -o ConnectTimeout=15 -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 " +
	"-o ServerAliveCountMax=3 -o ControlPath=none -L 127.0.0.1:6432:127.0.0.1:5432 deploy@app1.example.com"

// fakeSSH puts an ssh on PATH that records its arguments in started, and
// creates stopped when it is stopped with SIGTERM. With fail it prints an
// error and exits as ssh does when the server refuses the key.
func fakeSSH(t *testing.T, fail bool) (started, stopped string) {
	t.Helper()

	tools := t.TempDir()
	started, stopped = filepath.Join(tools, "started"), filepath.Join(tools, "stopped")
	script := "#!/bin/sh\necho \"$@\" > " + started + "\ntrap 'touch " + stopped + "; exit 0' TERM\nwhile :; do sleep 0.05; done\n"

	if fail {
		script = "#!/bin/sh\necho 'deploy@app1.example.com: Permission denied (publickey).' >&2\nexit 255\n"
	}

	//nolint:gosec // an executable
	if err := os.WriteFile(filepath.Join(tools, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", tools+string(os.PathListSeparator)+os.Getenv("PATH"))

	return started, stopped
}

// openWhen makes the port checks of the database commands report an open
// port while open returns true.
func openWhen(t *testing.T, open func(address string) bool) {
	t.Helper()

	previous := listening
	listening = open

	t.Cleanup(func() { listening = previous })
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// The database commands open the SSH tunnel of a database when its local
// port is closed, connect through it and close it afterwards.
func TestDatabaseCommandsOpenTheirSSHTunnel(t *testing.T) {
	started, stopped := fakeSSH(t, false)
	openWhen(t, func(address string) bool { return address == "127.0.0.1:6432" && exists(started) })

	out := invoke(t, sshProxyConfig, "database", "status", "--env", "prod", "app")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	if forwarded, _ := os.ReadFile(started); string(forwarded) != sshTunnelArguments+"\n" {
		t.Errorf("ssh %q, want %q", forwarded, sshTunnelArguments)
	}

	if calls := out.runner.Lines(); len(calls) != 1 || !strings.HasPrefix(calls[0], "psql ") ||
		!strings.Contains(calls[0], "-h 127.0.0.1 -p 6432") {
		t.Errorf("commands: %q", calls)
	}

	if !strings.Contains(
		out.stderr,
		`Opening an SSH tunnel to database "app" through deploy@app1.example.com on 127.0.0.1:6432.`,
	) {
		t.Errorf("stderr: %q", out.stderr)
	}

	if !exists(stopped) {
		t.Error("the tunnel was not closed")
	}
}

// An open local port is reused, as with 'taito database proxy' in another
// terminal, and so is a tunnel that a proxy of taito already holds; a plan
// opens none.
func TestDatabaseCommandsReuseAnOpenSSHTunnel(t *testing.T) {
	started, _ := fakeSSH(t, false)

	for name, test := range map[string]struct {
		open   bool
		active string
		args   []string
	}{
		"open port":    {true, "", []string{"database", "status", "--env", "prod", "app"}},
		"proxy active": {false, "true", []string{"database", "status", "--env", "prod", "app"}},
		"plan":         {false, "", []string{"database", "status", "--env", "prod", "--plan", "app"}},
		"proxy plan":   {false, "", []string{"database", "proxy", "--env", "prod", "--plan", "app"}},
	} {
		t.Setenv(database.ProxyActive, test.active)
		openWhen(t, func(string) bool { return test.open })

		if out := invoke(t, sshProxyConfig, test.args...); out.err != nil || exists(started) {
			t.Errorf("%s: started %v: %v", name, exists(started), out.err)
		}
	}
}

// ssh that exits before the port opens, such as on a refused key, fails
// the command with its message, and the database command does not run.
func TestSSHTunnelFailureIsReported(t *testing.T) {
	fakeSSH(t, true)
	openWhen(t, func(string) bool { return false })

	out := invoke(t, sshProxyConfig, "database", "connect", "--env", "prod", "app")

	if out.err == nil ||
		!strings.Contains(out.err.Error(), "database proxy exited before it was ready") ||
		!strings.Contains(out.err.Error(), "Permission denied (publickey)") ||
		len(out.runner.Calls) != 0 {
		t.Fatalf("error %v, ran %q", out.err, out.runner.Text())
	}
}

// Plans name the tunnel in their # Proxy line and show the ssh command of
// 'taito database proxy', without running ssh.
func TestSSHTunnelPlans(t *testing.T) {
	started, _ := fakeSSH(t, false)
	openWhen(t, func(string) bool { return false })

	const proxy = "SSH tunnel through deploy@app1.example.com to 127.0.0.1:5432 on 127.0.0.1:6432, started unless the port is open"

	out := invoke(t, sshProxyConfig, "database", "connect", "--env", "prod", "--plan", "app")

	if out.err != nil || !strings.Contains(out.stdout, "# Proxy          "+proxy+"\n") ||
		!strings.Contains(out.stdout, "psql -h 127.0.0.1 -p 6432 -d demo -U demo") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	var plan processPlan

	out = invoke(
		t,
		sshProxyConfig,
		"database",
		"dump",
		"--env",
		"prod",
		"--plan",
		"--output",
		"json",
		"app",
		"out.sql",
	)

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || plan.Proxy != proxy {
		t.Errorf("json plan: %v: %s", err, out.stdout)
	}

	out = invoke(t, sshProxyConfig, "database", "proxy", "--env", "prod", "--plan", "app", "7000")

	if want := "ssh " + strings.ReplaceAll(
		sshTunnelArguments,
		"6432",
		"7000",
	); out.err != nil ||
		!strings.Contains(out.stdout, want) {
		t.Errorf("proxy plan: %v\n%s\nwant %s", out.err, out.stdout, want)
	}

	if exists(started) || len(out.runner.Calls) != 0 {
		t.Error("a plan ran ssh")
	}
}

// config explain shows the database as the SSH server sees it, and the
// tunnel with its local end.
func TestConfigExplainShowsTheSSHTunnel(t *testing.T) {
	out := invoke(t, sshProxyConfig, "config", "explain", "--env", "prod")

	if out.err != nil || !strings.Contains(out.stdout, "app (postgres, 127.0.0.1:5432/demo)") ||
		!strings.Contains(
			out.stdout,
			"SSH tunnel through deploy@app1.example.com on 127.0.0.1:6432",
		) {
		t.Errorf("explain: %v\n%s", out.err, out.stdout)
	}
}

// syncBuffer is a buffer that a running command and the test share.
type syncBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (buffer *syncBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()

	return buffer.data.Write(data)
}

func (buffer *syncBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()

	return buffer.data.String()
}

// 'taito database proxy' holds the tunnel open in the foreground, prints
// the connection details once the port accepts connections, and closes the
// tunnel on Ctrl-C.
func TestDatabaseProxyHoldsTheSSHTunnel(t *testing.T) {
	started, stopped := fakeSSH(t, false)
	openWhen(t, func(address string) bool { return address == "127.0.0.1:6432" && exists(started) })

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), sshProxyConfig)

	var stdout, stderr syncBuffer

	ctx, cancel := context.WithCancelCause(context.Background())
	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	done := make(chan error, 1)

	go func() { done <- run(ctx, app, []string{"database", "proxy", "--env", "prod", "app"}) }()

	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(stdout.String(), "The SSH tunnel is open"); {
		if time.Now().After(deadline) {
			t.Fatalf("no connection details:\n%s\n%s", stdout.String(), stderr.String())
		}

		time.Sleep(20 * time.Millisecond)
	}

	for _, field := range []string{"Host", "127.0.0.1", "Port", "6432", "Database", "demo", "User"} {
		if !strings.Contains(stdout.String(), field) {
			t.Errorf("details lack %q:\n%s", field, stdout.String())
		}
	}

	if !strings.Contains(
		stderr.String(),
		"Opening an SSH tunnel through deploy@app1.example.com to 127.0.0.1:5432.",
	) {
		t.Errorf("stderr: %q", stderr.String())
	}

	cancel(process.Interrupted{Signal: syscall.SIGINT})

	var interrupted process.Interrupted

	if err := <-done; !errors.As(err, &interrupted) {
		t.Errorf("error %v", err)
	}

	if !exists(stopped) {
		t.Error("the tunnel was not closed")
	}

	if len(runner.Calls) != 0 {
		t.Errorf("ran %q", runner.Text())
	}
}

// doctor lists ssh for a database with an SSH proxy, on this computer also
// in container mode: ssh never runs in the tools image.
func TestDoctorListsSSHOnThisComputer(t *testing.T) {
	fakeSSH(t, false)
	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsNetworkVariable, "host")

	config := strings.Replace(
		sshProxyConfig,
		"version: 1\n",
		"version: 1\ntools:\n  image: example.com/tools:1\n",
		1,
	)
	runner := &processtest.Runner{}
	runner.On("docker", "run", "--rm", "--pull", "never", "--entrypoint", "sh", "example.com/tools:1").
		Returns("pg_dump\npg_restore\npsql\n")

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), config)

	var stdout strings.Builder

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &strings.Builder{},
		Runner: runner,
		Dir:    directory,
	}

	if err := run(
		t.Context(),
		app,
		[]string{"doctor", "--env", "prod", "--output", "json"},
	); err != nil {
		t.Fatal(err)
	}

	var report doctorReport

	if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
		t.Fatal(err)
	}

	index := slices.IndexFunc(report.Tools, func(tool toolCheck) bool { return tool.Name == "ssh" })

	if index < 0 || report.Tools[index].Image != "" ||
		filepath.Base(report.Tools[index].Path) != "ssh" {
		t.Fatalf("tools: %+v", report.Tools)
	}

	if strings.Contains(runner.Text(), " ssh") {
		t.Errorf("looked for ssh in the image: %s", runner.Text())
	}
}
