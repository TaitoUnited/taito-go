package database

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// fakeProxy is a shell script that stands in for cloud-sql-proxy.
func fakeProxy(script string) process.Command {
	return process.New("", "sh", "-c", script)
}

func TestProxyRunsTheDatabaseCommandThroughTheRunner(t *testing.T) {
	stopped := filepath.Join(t.TempDir(), "stopped")
	runner := &processtest.Runner{}
	proxy := Proxy{
		Command: fakeProxy(
			`trap 'touch "$0"; exit 0' TERM; echo starting; echo ready for new connections; while :; do sleep 0.05; done`,
		),
		Ready:  CloudSQLReadyMessage,
		Runner: runner,
	}
	proxy.Command.Arguments = append(proxy.Command.Arguments, stopped)

	if err := proxy.Run(
		context.Background(),
		[]string{"--", "psql", "-h", "127.0.0.1"},
	); err != nil {
		t.Fatal(err)
	}

	if got := runner.Text(); got != "psql -h 127.0.0.1" {
		t.Fatalf("ran %q", got)
	}

	if !slices.Contains(runner.Calls[0].Environment, ProxyActive+"=true") {
		t.Fatalf("environment %q", runner.Calls[0].Environment)
	}

	if _, err := os.Stat(stopped); err != nil {
		t.Fatalf("the proxy was not stopped with SIGTERM: %v", err)
	}
}

func TestProxyRunsInTheForegroundWithoutACommand(t *testing.T) {
	runner := &processtest.Runner{}
	proxy := Proxy{Command: process.New("", "cloud-sql-proxy", "p:r:i"), Runner: runner}

	if err := proxy.Run(context.Background(), nil); err != nil {
		t.Fatal(err)
	}

	if got := runner.Text(); got != "cloud-sql-proxy p:r:i" {
		t.Fatalf("ran %q", got)
	}
}

func TestProxyReportsAnEarlyExitWithItsOutput(t *testing.T) {
	runner := &processtest.Runner{}
	proxy := Proxy{
		Command: fakeProxy(`echo "invalid instance" >&2; exit 3`),
		Ready:   "ready",
		Runner:  runner,
	}
	err := proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "before it was ready") ||
		!strings.Contains(err.Error(), "invalid instance") {
		t.Fatalf("error = %v", err)
	}

	if len(runner.Calls) != 0 {
		t.Fatalf("ran the database command: %s", runner.Text())
	}
}

func TestProxyTimesOut(t *testing.T) {
	proxy := Proxy{
		Command: fakeProxy(`echo "waiting for credentials" >&2; sleep 5`),
		Ready:   "ready",
		Runner:  &processtest.Runner{},
		Timeout: 200 * time.Millisecond,
	}
	err := proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "did not report readiness") ||
		!strings.Contains(err.Error(), "waiting for credentials") {
		t.Fatalf("error = %v", err)
	}
}

// proxySignalTest names the test that TestProxyLeavesSignalsToTheCommand
// runs in a process of its own.
const proxySignalTest = "TAITO_TEST_PROXY_SIGNAL"

// TestProxySignalHelper runs a proxy in a process of its own for
// TestProxyLeavesSignalsToTheCommand: "run" sends SIGTERM to itself while
// the database command runs, and "startup" has the proxy send SIGHUP to it
// before it is ready.
func TestProxySignalHelper(t *testing.T) {
	mode := os.Getenv(proxySignalTest)

	if mode == "" {
		t.Skip("runs in a process of its own")
	}

	// The proxy ends with the helper, which a signal may kill.
	script := `echo ready; while kill -0 $PPID 2>/dev/null; do sleep 0.05; done`

	if mode == "startup" {
		script = `kill -HUP $PPID; sleep 0.3; ` + script
	}

	proxy := Proxy{Command: fakeProxy(script), Ready: "ready", Runner: &processtest.Runner{}}
	err := proxy.Around(context.Background(), func(context.Context) error {
		if mode == "run" {
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				return err
			}

			time.Sleep(2 * time.Second)
		}

		return nil
	})

	if err != nil {
		t.Fatal(err)
	}
}

// Once the proxy is ready, a signal is no longer the proxy's: it stops
// taito when nothing else handles it. A signal that taito ignores stays
// ignored.
func TestProxyLeavesSignalsToTheCommand(t *testing.T) {
	executable, err := os.Executable()

	if err != nil {
		t.Fatal(err)
	}

	// helper returns how the helper process ended.
	helper := func(mode, shell string) syscall.WaitStatus {
		argv := []string{
			"sh",
			"-c",
			shell + `exec "$0" -test.run='^TestProxySignalHelper$' -test.count=1`,
			executable,
		}
		attributes := &os.ProcAttr{
			Env:   append(os.Environ(), proxySignalTest+"="+mode),
			Files: []*os.File{nil, os.Stderr, os.Stderr},
		}
		started, err := os.StartProcess("/bin/sh", argv, attributes)

		if err != nil {
			t.Fatal(err)
		}

		state, err := started.Wait()

		if err != nil {
			t.Fatal(err)
		}

		status, _ := state.Sys().(syscall.WaitStatus)

		return status
	}

	if status := helper("run", ""); status.Signal() != syscall.SIGTERM {
		t.Errorf("a SIGTERM while the command runs: %v", status)
	}

	if status := helper("startup", "trap '' HUP; "); status.Signaled() || status.ExitStatus() != 0 {
		t.Errorf("an ignored SIGHUP before the proxy is ready: %v", status)
	}
}

func TestProxyStopsTheCommandWhenItExits(t *testing.T) {
	proxy := Proxy{
		Command: fakeProxy(`echo ready; sleep 0.1; echo "connection lost"; exit 1`),
		Ready:   "ready",
		Runner:  blockingRunner{},
	}
	err := proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "while the database command was running") ||
		!strings.Contains(err.Error(), "connection lost") {
		t.Fatalf("error = %v", err)
	}
}

func TestProxyRequiresTheCommandAfterDashes(t *testing.T) {
	proxy := Proxy{Command: fakeProxy(`exit 0`), Runner: &processtest.Runner{}}

	if err := proxy.Run(context.Background(), []string{"psql"}); err == nil {
		t.Fatal("accepted a command without --")
	}
}

// blockingRunner runs commands until they are cancelled, like an
// interactive client.
type blockingRunner struct{}

func (blockingRunner) Run(ctx context.Context, _ process.Command, _ process.IO) error {
	<-ctx.Done()
	return context.Cause(ctx)
}

func (blockingRunner) Output(ctx context.Context, _ process.Command, _ io.Writer) ([]byte, error) {
	<-ctx.Done()
	return nil, context.Cause(ctx)
}
