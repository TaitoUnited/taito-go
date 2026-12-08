package database

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// ProxyActive is set to true for the commands that run while a proxy
// forwards their database, so that they do not start another one.
const ProxyActive = "TAITO_GO_DATABASE_PROXY_ACTIVE"

const (
	proxyStartupTimeout = 25 * time.Second
	proxyStopGrace      = 2 * time.Second
)

// Proxy forwards a database to a local port, either on its own or around a
// database command.
type Proxy struct {
	Command process.Command
	// Ready is the text the proxy prints once it accepts connections.
	Ready string
	// Log receives the proxy's own output while it runs in the background
	// of a database command; nil discards it.
	Log     io.Writer
	Runner  process.Runner
	Streams process.IO
	// Timeout bounds the wait for Ready; zero means 25 seconds.
	Timeout time.Duration
}

// Run runs the proxy. Without a continuation the proxy runs in the
// foreground until it is interrupted. Otherwise the continuation is "--"
// and a database command: Run starts the proxy in the background, waits
// until it prints Ready, runs the command in the foreground and stops the
// proxy afterwards. The proxy runs in a process group of its own, so Ctrl-C
// in an interactive client such as psql reaches only the client.
func (proxy Proxy) Run(ctx context.Context, continuation []string) error {
	runner := process.Use(proxy.Runner)

	if len(continuation) == 0 {
		return runner.Run(ctx, proxy.Command, proxy.Streams)
	}

	if len(continuation) < 2 || continuation[0] != "--" {
		return errors.New("expected a database command after --")
	}

	command := process.New("", continuation[1:]...)
	command.Environment = []string{ProxyActive + "=true"}

	return proxy.Around(ctx, func(ctx context.Context) error {
		return runner.Run(ctx, command, proxy.Streams)
	})
}

// Around starts the proxy in the background, waits until it prints Ready,
// runs run and stops the proxy afterwards. The context of run is cancelled
// when the proxy exits under it.
func (proxy Proxy) Around(ctx context.Context, run func(context.Context) error) error {
	// Until the proxy is ready, a signal stops the proxy and taito. Then the
	// signals are left to run, its runner and WithSignals, or stop taito.
	signals := make(chan os.Signal, 1)
	process.NotifyShutdown(signals)

	defer signal.Stop(signals)

	output := process.NewMarker(proxy.Ready, proxy.Log)
	background, err := process.StartWith(proxy.Runner, proxy.Command, process.IO{Stdout: output, Stderr: output})

	if err != nil {
		return fmt.Errorf("start database proxy: %w", err)
	}

	defer background.Stop(proxyStopGrace)

	timeout := proxy.Timeout

	if timeout == 0 {
		timeout = proxyStartupTimeout
	}

	timer := time.NewTimer(timeout)

	defer timer.Stop()

	select {
	case <-output.Seen():
	case <-background.Done():
		return proxyStopped(background, output, "before it was ready")
	case <-timer.C:
		return withTail(fmt.Errorf("database proxy did not report readiness within %s", timeout), output)
	case received := <-signals:
		return process.Interrupted{Signal: received}
	case <-ctx.Done():
		return context.Cause(ctx)
	}

	signal.Stop(signals)

	// The database command is stopped when the proxy exits under it.
	ctx, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	errStopped := errors.New("database proxy exited while the database command was running")

	go func() {
		select {
		case <-background.Done():
			cancel(errStopped)
		case <-ctx.Done():
		}
	}()

	err = run(ctx)

	if err != nil && errors.Is(context.Cause(ctx), errStopped) {
		return proxyStopped(background, output, "while the database command was running")
	}

	return err
}

// proxyStopped reports a proxy that exited too early, with its exit status
// and latest output.
func proxyStopped(background *process.Background, output *process.Marker, when string) error {
	err := fmt.Errorf("database proxy exited %s", when)

	if exit := background.Err(); exit != nil {
		err = fmt.Errorf("%w: %w", err, exit)
	}

	return withTail(err, output)
}

// withTail adds the latest output of the proxy to err.
func withTail(err error, output *process.Marker) error {
	if tail := strings.TrimSpace(output.Tail()); tail != "" {
		return fmt.Errorf("%w\n%s", err, tail)
	}

	return err
}
