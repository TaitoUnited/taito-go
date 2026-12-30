package cli

import (
	"bytes"
	"fmt"
	"io"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// helmConflict is what Helm 4 prints when a server-side apply meets a field
// that another manager owns, such as replicas after "kubectl scale".
var helmConflict = []byte("conflict occurred while applying object")

const helmConflictHint = "Hint: another tool, such as '" + rootName + " kubernetes scale' or an autoscaler, owns a field that the chart sets.\n" +
	"Leave the field out of the chart, or set 'forceConflicts: true' on the release in deployments.helm\n" +
	"to let the chart take it over (Helm 4).\n"

// conflictWatch passes stderr on and notes a Helm field conflict in it.
type conflictWatch struct {
	out  io.Writer
	seen bool
	// tail holds the end of the previous write, for a message that is
	// split over two writes.
	tail []byte
}

func (watch *conflictWatch) Write(data []byte) (int, error) {
	if !watch.seen {
		window := slices.Concat(watch.tail, data)
		watch.seen = bytes.Contains(window, helmConflict)
		watch.tail = window[max(0, len(window)-len(helmConflict)):]
	}

	return watch.out.Write(data)
}

// hintedStreams returns the streams of the app for running commands, and a
// function for the error of the run: when a step failed on a Helm field
// conflict, it prints how to resolve it.
//
// Only runs with a Helm command are watched. The others keep the stderr of
// the app itself, so that tools such as Docker Compose still see a terminal.
func (app *App) hintedStreams(commands []process.Command) (process.IO, func(error) error) {
	streams := app.streams()
	helm := slices.ContainsFunc(commands, func(command process.Command) bool {
		return len(command.Arguments) > 0 && command.Arguments[0] == "helm"
	})

	if !helm {
		return streams, func(err error) error { return err }
	}

	watch := &conflictWatch{out: streams.Stderr}
	streams.Stderr = watch

	return streams, func(err error) error {
		if err != nil && watch.seen {
			fmt.Fprint(app.Stderr, helmConflictHint)
		}

		return err
	}
}
