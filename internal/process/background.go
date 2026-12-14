package process

import (
	"bytes"
	"context"
	"io"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// Background is a command that runs alongside the commands of taito, such
// as a database proxy, until it is stopped.
type Background struct {
	command Command
	cmd     *exec.Cmd
	done    chan struct{}
	err     error
}

// Start starts command in the background. It runs in a process group of
// its own, so that Ctrl-C in the terminal reaches only the foreground
// command, and Stop signals the whole group. Its stdin is empty unless
// command.Stdin is set.
func Start(command Command, streams IO) (*Background, error) {
	cmd := command.cmd()
	cmd.Stdout, cmd.Stderr = streams.Stdout, streams.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		return nil, &Error{Command: command, Err: err}
	}

	background := &Background{command: command, cmd: cmd, done: make(chan struct{})}

	go func() {
		background.err = cmd.Wait()
		close(background.done)
	}()

	return background, nil
}

// StartWith is Start for a command that belongs with the commands of
// runner: it is traced like them.
func StartWith(runner Runner, command Command, streams IO) (*Background, error) {
	if container, ok := Use(runner).(Container); ok {
		var err error

		if command, err = container.Background(command); err != nil {
			return nil, err
		}
	}

	if trace := traceOf(runner); trace != nil {
		_ = ui.Write(trace, ui.Trace(command.String()))
	}

	return Start(command, streams)
}

// traceOf returns where runner traces its commands, or nil.
func traceOf(runner Runner) io.Writer {
	switch runner := Use(runner).(type) {
	case Exec:
		return runner.Trace
	case tracer:
		return runner.trace
	case Container:
		return traceOf(runner.Runner)
	}

	return nil
}

// Done is closed when the command has exited.
func (background *Background) Done() <-chan struct{} {
	return background.done
}

// Err returns how the command exited once Done is closed: nil for status 0.
func (background *Background) Err() error {
	select {
	case <-background.done:
	default:
		return nil
	}

	if background.err == nil {
		return nil
	}

	return &Error{Command: background.command, Err: background.err}
}

// Stop sends SIGTERM to the command's process group, then SIGKILL when the
// group has not exited after grace, and waits until the command has exited.
// The group is more than the command: a helper that the command started
// and that outlives it, such as a proxy behind a wrapper script, is
// stopped too, also when the command had exited already.
func (background *Background) Stop(grace time.Duration) {
	group := -background.cmd.Process.Pid
	deadline := time.Now().Add(grace)

	if !groupAlive(group) {
		<-background.done
		return
	}

	_ = syscall.Kill(group, syscall.SIGTERM)

	for groupAlive(group) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}

	if !groupAlive(group) {
		<-background.done
		return
	}

	_ = syscall.Kill(group, syscall.SIGKILL)

	<-background.done

	// Killing a docker client leaves its container running.
	if name := background.command.containerName; name != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)

		defer cancel()

		_ = exec.CommandContext(ctx, background.command.Arguments[0], "rm", "--force", name).
			Run()
	}
}

// groupAlive reports whether the process group still has a process. The
// command is reaped once it exits, so a group that is left consists of
// what the command started.
func groupAlive(group int) bool {
	return syscall.Kill(group, 0) == nil
}

// Marker is a writer that watches the output of a command for a text,
// such as the line a server prints once it accepts connections. It
// passes everything on to its destination, which may be nil, and keeps
// the latest output for error messages. It is safe for concurrent use.
type Marker struct {
	mu     sync.Mutex
	text   []byte
	out    io.Writer
	window []byte
	tail   []byte
	seen   chan struct{}
	found  bool
}

// markerTail is how much of the latest output Tail keeps.
const markerTail = 4096

// NewMarker returns a writer that closes Seen once text has been written
// to it, and writes everything to out when out is not nil.
func NewMarker(text string, out io.Writer) *Marker {
	return &Marker{text: []byte(text), out: out, seen: make(chan struct{})}
}

// Seen is closed once the text has been written.
func (marker *Marker) Seen() <-chan struct{} {
	return marker.seen
}

// Tail returns the latest output, up to a few kilobytes.
func (marker *Marker) Tail() string {
	marker.mu.Lock()
	defer marker.mu.Unlock()

	return string(marker.tail)
}

func (marker *Marker) Write(data []byte) (int, error) {
	marker.mu.Lock()
	defer marker.mu.Unlock()

	marker.tail = keepLast(append(marker.tail, data...), markerTail)

	if !marker.found {
		marker.window = append(marker.window, data...)

		if bytes.Contains(marker.window, marker.text) {
			marker.found = true
			marker.window = nil
			close(marker.seen)
		} else {
			// Keep enough to find the text across writes.
			marker.window = keepLast(marker.window, len(marker.text)-1)
		}
	}

	if marker.out != nil {
		// A failing destination must not stop the command.
		_, _ = marker.out.Write(data)
	}

	return len(data), nil
}

func keepLast(data []byte, size int) []byte {
	if size <= 0 {
		return data[:0]
	}

	if len(data) <= size {
		return data
	}

	return append(data[:0], data[len(data)-size:]...)
}
