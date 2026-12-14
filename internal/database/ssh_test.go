package database

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// The tunnel listens on the loopback address and runs no remote command;
// its options make ssh fail instead of asking, and exit when it cannot
// forward or loses the server. Host keys stay checked.
func TestSSHTunnelCommand(t *testing.T) {
	for _, test := range []struct {
		tunnel SSHTunnel
		want   string
	}{
		{
			SSHTunnel{Server: "deploy@app1.example.com", Address: LoopbackAddress, Port: "6432", Host: "127.0.0.1", HostPort: 5432},
			"ssh -N -o BatchMode=yes -o ConnectTimeout=15 -o ExitOnForwardFailure=yes -o ServerAliveInterval=15 " +
				"-o ServerAliveCountMax=3 -o ControlPath=none -L 127.0.0.1:6432:127.0.0.1:5432 deploy@app1.example.com",
		},
		{
			SSHTunnel{Server: "bastion", Address: LoopbackAddress, Port: "3306", Host: "::1", HostPort: 3306},
			"-L 127.0.0.1:3306:[::1]:3306 bastion",
		},
		{
			SSHTunnel{Server: "bastion", Address: LoopbackAddress, Port: "5432", Host: "db.internal", HostPort: 5432},
			"-L 127.0.0.1:5432:db.internal:5432 bastion",
		},
	} {
		command, err := test.tunnel.Command()

		if err != nil {
			t.Fatal(err)
		}

		got := strings.Join(command.Arguments, " ")

		if !strings.HasSuffix(got, test.want) || !strings.HasPrefix(got, "ssh -N ") {
			t.Errorf("%+v: %s", test.tunnel, got)
		}

		if strings.Contains(strings.Join(command.Arguments, " "), "StrictHostKeyChecking") {
			t.Errorf("host key checking changed: %q", command.Arguments)
		}
	}

	for _, tunnel := range []SSHTunnel{
		{Server: "", Port: "6432", Host: "db", HostPort: 5432},
		{Server: "-oProxyCommand=x", Port: "6432", Host: "db", HostPort: 5432},
		{Server: "app1", Port: "0", Host: "db", HostPort: 5432},
		{Server: "app1", Port: "6432", Host: "db", HostPort: 0},
	} {
		if _, err := tunnel.Command(); err == nil {
			t.Errorf("%+v: no error", tunnel)
		}
	}
}

// A proxy without a ready line, such as ssh, is ready once its port
// accepts connections; the database command runs then, and the proxy is
// stopped afterwards.
func TestProxyIsReadyWhenItsPortOpens(t *testing.T) {
	stopped := filepath.Join(t.TempDir(), "stopped")
	runner := &processtest.Runner{}

	var checks atomic.Int32

	proxy := Proxy{
		Command:   fakeProxy(`trap 'touch "$0"; exit 0' TERM; while :; do sleep 0.05; done`),
		Runner:    runner,
		Address:   "127.0.0.1:6432",
		Listening: func() bool { return checks.Add(1) >= 3 },
	}
	proxy.Command.Arguments = append(proxy.Command.Arguments, stopped)

	if err := proxy.Run(context.Background(), []string{"--", "psql"}); err != nil {
		t.Fatal(err)
	}

	if runner.Text() != "psql" || checks.Load() < 3 {
		t.Fatalf("ran %q after %d checks", runner.Text(), checks.Load())
	}

	if _, err := os.Stat(stopped); err != nil {
		t.Fatalf("the proxy was not stopped: %v", err)
	}
}

// A port that does not open in time fails with the address and the output
// of the proxy; ssh that exits, such as on a refused key, fails with its
// message.
func TestProxyPortDoesNotOpen(t *testing.T) {
	never := func() bool { return false }
	proxy := Proxy{
		Command: fakeProxy(`echo "connecting" >&2; sleep 5`), Runner: &processtest.Runner{},
		Address: "127.0.0.1:6432", Listening: never, Timeout: 300 * time.Millisecond,
	}
	err := proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "did not open 127.0.0.1:6432 within 300ms") ||
		!strings.Contains(err.Error(), "connecting") {
		t.Fatalf("error = %v", err)
	}

	proxy.Command = fakeProxy(`echo "deploy@app1: Permission denied (publickey)." >&2; exit 255`)
	err = proxy.Run(context.Background(), []string{"--", "psql"})

	if err == nil || !strings.Contains(err.Error(), "before it was ready") ||
		!strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("error = %v", err)
	}
}
