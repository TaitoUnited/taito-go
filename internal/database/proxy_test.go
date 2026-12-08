package database

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/process/processtest"
)

// fakeProxy is a shell script that stands in for cloud-sql-proxy.
func fakeProxy(script string) process.Command {
	return process.New("", "sh", "-c", script)
}

func TestProxyRunsTheDatabaseCommandThroughTheRunner(t *testing.T) {
	stopped := filepath.Join(t.TempDir(), "stopped")
	runner := &processtest.Runner{}
	proxy := Proxy{
		Command: fakeProxy(`trap 'touch "$0"; exit 0' TERM; echo starting; echo ready for new connections; while :; do sleep 0.05; done`),
		Ready:   CloudSQLReadyMessage,
		Runner:  runner,
	}
	proxy.Command.Arguments = append(proxy.Command.Arguments, stopped)

	if err := proxy.Run(context.Background(), []string{"--", "psql", "-h", "127.0.0.1"}); err != nil {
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
	proxy := Proxy{Command: fakeProxy(`echo "invalid instance" >&2; exit 3`), Ready: "ready", Runner: runner}
	err := proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "before it was ready") || !strings.Contains(err.Error(), "invalid instance") {
		t.Fatalf("error = %v", err)
	}

	if len(runner.Calls) != 0 {
		t.Fatalf("ran the database command: %s", runner.Text())
	}
}

func TestProxyTimesOut(t *testing.T) {
	proxy := Proxy{Command: fakeProxy(`sleep 5`), Ready: "ready", Runner: &processtest.Runner{}, Timeout: 50 * time.Millisecond}
	err := proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "did not report readiness") {
		t.Fatalf("error = %v", err)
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
