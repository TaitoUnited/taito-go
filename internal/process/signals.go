package process

import (
	"context"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

// shutdownSignals are the signals that stop taito and its commands.
var shutdownSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP}

// notify relays the shutdown signals to signals, except the ones that taito
// was started with ignored, such as SIGINT under nohup or in the
// background of a script; catching them would stop ignoring them.
func notify(signals chan<- os.Signal) {
	for _, sig := range shutdownSignals {
		if !signal.Ignored(sig) {
			signal.Notify(signals, sig)
		}
	}
}

// NotifyShutdown relays SIGINT, SIGTERM and SIGHUP to signals, like
// signal.Notify, except the ones that taito was started with ignored. Call
// signal.Stop as soon as the caller stops reading signals: until then the
// signals do not stop taito.
func NotifyShutdown(signals chan<- os.Signal) {
	notify(signals)
}

// WithSignals returns a copy of parent that is cancelled on the first
// SIGINT, SIGTERM or SIGHUP, with an Interrupted cause, so that taito
// starts no more commands and runs its deferred cleanup instead of dying.
// A command running at that moment gets the signal from its Exec runner,
// which also lets it finish its own shutdown.
//
// A Ctrl-C in the terminal while a child of an Exec runner runs is the
// child's business, as it is in a shell: the terminal delivered it to the
// child, which may handle it and keep running, as psql or an ssh session
// does. WithSignals ignores it then; the runner cancels the context
// instead if the child dies of it.
//
// After the first signal that cancels, WithSignals stops catching: a
// further signal escalates. While a command runs, its runner sends SIGTERM
// and then SIGKILL; otherwise the default action ends taito at once.
//
// Call stop when the command ends to release the handler; it returns once
// the handler is released.
func WithSignals(parent context.Context) (ctx context.Context, stop context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	signals := make(chan os.Signal, 1)
	unregister := foreground.register(cancel)
	released := make(chan struct{})

	notify(signals)

	go func() {
		defer close(released)
		defer unregister()
		defer signal.Stop(signals)

		for {
			select {
			case sig := <-signals:
				if childOwns(sig) {
					continue
				}

				cancel(Interrupted{sig})

				return
			case <-ctx.Done():
				return
			}
		}
	}()

	return ctx, func() {
		signal.Stop(signals)
		cancel(nil)

		<-released
	}
}

// childOwns reports whether sig is a Ctrl-C that the terminal delivered to
// a child of an Exec runner running in the foreground, which decides what
// it means.
func childOwns(sig os.Signal) bool {
	return sig == syscall.SIGINT && foreground.running() && terminalSignalled()
}

// foreground tracks the children of Exec runners, which share the process
// group of taito and so the Ctrl-C of its terminal, and the contexts of
// WithSignals that an interrupted child cancels.
var foreground = &foregroundState{contexts: map[int]context.CancelCauseFunc{}}

type foregroundState struct {
	mu       sync.Mutex
	children int
	contexts map[int]context.CancelCauseFunc
	next     int
}

// start records a child that is about to start; call the returned function
// once it has exited.
func (state *foregroundState) start() (end func()) {
	state.mu.Lock()
	state.children++
	state.mu.Unlock()

	return func() {
		state.mu.Lock()
		state.children--
		state.mu.Unlock()
	}
}

func (state *foregroundState) running() bool {
	state.mu.Lock()
	defer state.mu.Unlock()

	return state.children > 0
}

// register adds the cancel function of a WithSignals context.
func (state *foregroundState) register(cancel context.CancelCauseFunc) (unregister func()) {
	state.mu.Lock()
	defer state.mu.Unlock()

	id := state.next
	state.next++
	state.contexts[id] = cancel

	return func() {
		state.mu.Lock()
		delete(state.contexts, id)
		state.mu.Unlock()
	}
}

// interrupt cancels the WithSignals contexts as if they had caught sig,
// when a child died of a Ctrl-C that they left to it.
func (state *foregroundState) interrupt(sig os.Signal) {
	state.mu.Lock()

	cancels := make([]context.CancelCauseFunc, 0, len(state.contexts))

	for _, cancel := range state.contexts {
		cancels = append(cancels, cancel)
	}

	state.mu.Unlock()

	for _, cancel := range cancels {
		cancel(Interrupted{sig})
	}
}

// terminalSignalled reports whether taito runs in the foreground process
// group of its controlling terminal. A SIGINT there came from Ctrl-C,
// which the terminal delivers to the whole group, children included.
// Otherwise, as when taito runs as PID 1 of a container, under a
// supervisor or in the background, the signal reached taito alone. Tests
// replace it.
var terminalSignalled = func() bool {
	tty, err := os.Open("/dev/tty")

	if err != nil {
		return false
	}

	defer tty.Close()

	group, err := unix.IoctlGetInt(int(tty.Fd()), unix.TIOCGPGRP)

	return err == nil && group == unix.Getpgrp()
}
