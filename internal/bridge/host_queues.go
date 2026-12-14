package bridge

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// hostQueuePoll is how often the background queue is checked for new
// requests.
const hostQueuePoll = 200 * time.Millisecond

// hostQueues are the files where the container queues shell commands to run
// on the host: while it runs, and after it has exited successfully.
type hostQueues struct {
	background, foreground                   string
	containerBackground, containerForeground string

	stop chan struct{}
	done sync.WaitGroup
}

func newHostQueues(home, containerHome string) (*hostQueues, error) {
	directory := filepath.Join(home, ".taito", "tmp")

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create host request queue directory: %w", err)
	}

	queues := &hostQueues{stop: make(chan struct{})}

	for _, name := range []*string{&queues.background, &queues.foreground} {
		file, err := os.CreateTemp(directory, "taito-cli.")

		if err != nil {
			queues.remove()
			return nil, fmt.Errorf("create host request queue: %w", err)
		}

		*name = file.Name()
		_ = file.Close()
	}

	queues.containerBackground = rebase(queues.background, home, containerHome)
	queues.containerForeground = rebase(queues.foreground, home, containerHome)

	return queues, nil
}

// start runs the commands queued in the background file as they arrive, in
// a host shell of its own. A command that is still running when the
// launcher exits finishes after it.
func (queues *hostQueues) start(launch *host) error {
	reader, writer, err := os.Pipe()

	if err != nil {
		return fmt.Errorf("start the host request queue: %w", err)
	}

	shell := launch.bashCommand(`while read -r line; do eval "${line}"; done`)
	shell.Stdin = reader
	_, err = process.StartWith(
		launch.runner,
		shell,
		process.IO{Stdout: launch.streams.Stdout, Stderr: launch.streams.Stderr},
	)
	// The shell has its own copy of the read end.
	_ = reader.Close()

	if err != nil {
		_ = writer.Close()
		return fmt.Errorf("start the host request queue: %w", err)
	}

	file, err := os.Open(queues.background)

	if err != nil {
		_ = writer.Close()
		return fmt.Errorf("open the host request queue: %w", err)
	}

	queues.done.Add(1)

	go func() {
		defer queues.done.Done()
		defer file.Close()
		defer writer.Close()

		if err := queues.forward(bufio.NewReader(file), writer); err != nil {
			writeLine(launch.streams.Stderr, "WARNING: "+err.Error())
		}
	}()

	return nil
}

// forward copies the complete lines of the queue to the shell as they
// arrive. Once the queue stops, it copies the lines that are left and
// returns.
func (queues *hostQueues) forward(queue *bufio.Reader, shell io.Writer) error {
	ticker := time.NewTicker(hostQueuePoll)

	defer ticker.Stop()

	var partial []byte

	stopped := false

	for {
		line, err := queue.ReadBytes('\n')
		partial = append(partial, line...)

		switch {
		case err == nil:
			if _, err := shell.Write(partial); err != nil {
				return err
			}

			partial = nil

			continue
		case !errors.Is(err, io.EOF):
			return err
		case stopped && len(partial) != 0:
			// It may have been cut off, so running it is not safe.
			return fmt.Errorf("dropped an incomplete host request: %s", partial)
		case stopped:
			return nil
		}

		select {
		case <-queues.stop:
			// Requests written just before the container exited are read
			// in one more pass.
			stopped = true
		case <-ticker.C:
		}
	}
}

func (queues *hostQueues) close() {
	close(queues.stop)
	queues.done.Wait()
	queues.remove()
}

func (queues *hostQueues) remove() {
	for _, name := range []string{queues.background, queues.foreground} {
		if name != "" {
			_ = os.Remove(name)
		}
	}
}

// rebase moves path from under the directory from to under the directory
// to. A path outside from is returned unchanged.
func rebase(path, from, to string) string {
	relative, err := filepath.Rel(from, path)

	if err != nil || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return path
	}

	return filepath.Join(to, relative)
}
