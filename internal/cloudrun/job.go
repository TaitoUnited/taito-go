package cloudrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

const (
	// jobLogReads is how many times the log of a finished execution is
	// read: its last entries reach Cloud Logging after the execution ends.
	jobLogReads = 3
	// describeAttempts is how many requests for the state of an execution
	// must fail in a row before the wait gives up, and describePatience
	// how long they must have failed for: a network that is away for a
	// moment does not fail a command whose execution goes on.
	describeAttempts = 4
	// lastLogTimeout bounds the reads of the log of an execution that has
	// ended, and readerStop the wait for a read that was going on then.
	lastLogTimeout = 30 * time.Second
	readerStop     = 3 * time.Second
)

// describePatience is a variable for the tests.
var describePatience = 20 * time.Second

// JobOptions are the options of Execute.
type JobOptions struct {
	// Image is the image that the job gets before it is executed. Empty
	// leaves the job as it is.
	Image string
	// Timeout is how long Execute waits for the execution to finish.
	Timeout time.Duration
}

type jobExecution struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Status struct {
		Conditions []cloudRunCondition `json:"conditions"`
		LogURI     string              `json:"logUri"`
	} `json:"status"`
}

// completed returns the Completed condition, and whether the execution
// has ended.
func (execution jobExecution) completed() (cloudRunCondition, bool) {
	for _, condition := range execution.Status.Conditions {
		if condition.Type == "Completed" {
			return condition, condition.Status == "True" || condition.Status == "False"
		}
	}

	return cloudRunCondition{}, false
}

// Execute starts an execution of job, prints its log as it runs, and
// waits until it ends. It fails when the execution fails or does not end
// in time. Starting the execution itself, and not waiting with gcloud,
// gives its name at once: the log that is printed is never that of an
// earlier execution.
func (client Client) Execute(ctx context.Context, job string, options JobOptions) error {
	if client.Project == "" || client.Region == "" {
		return errors.New("configure the Google Cloud project and region")
	}

	if options.Image != "" {
		update := client.command("run", "jobs", "update", job, "--image", options.Image, "--quiet")

		if err := client.Tool().RunLogged(ctx, update, client.Streams.Stderr); err != nil {
			return fmt.Errorf("could not set the image of Cloud Run job '%s': %w", job, err)
		}
	}

	var execution jobExecution

	started := time.Now()
	start := client.command("run", "jobs", "execute", job, "--async", "--format=json")
	data, err := client.Tool().OutputCommand(ctx, start)

	if err != nil {
		return fmt.Errorf("could not execute Cloud Run job '%s': %w", job, err)
	}

	if err := json.Unmarshal(data, &execution); err != nil || execution.Metadata.Name == "" {
		return fmt.Errorf("gcloud did not name the execution of Cloud Run job '%s'", job)
	}

	name := execution.Metadata.Name

	if err := ui.Write(client.Streams.Stderr, ui.Text(fmt.Sprintf(
		"Started execution %s of job %s.", name, job,
	))); err != nil {
		return err
	}

	reader := logReader{
		client:  client,
		service: job,
		kind:    "job",
		filter: fmt.Sprintf(
			`resource.type="cloud_run_job" AND resource.labels.job_name=%q `+
				`AND labels."run.googleapis.com/execution_name"=%q`,
			job,
			name,
		),
		from:    started.Add(-logOverlap),
		printed: map[string]time.Time{},
		// The filter names the execution, so every read may start at its
		// beginning: an entry that arrives late is still printed.
		keepFrom: true,
	}

	waiting, cancel := context.WithTimeout(ctx, options.Timeout)

	defer cancel()

	condition, err := client.follow(waiting, ctx, &execution, &reader)

	if err != nil {
		switch {
		case ctx.Err() != nil:
			// Stopping the command does not stop the execution.
			_ = ui.Write(client.Streams.Stderr, ui.Text(fmt.Sprintf(
				"Execution %s keeps running in Cloud Run.", name,
			)))
		case errors.Is(waiting.Err(), context.DeadlineExceeded):
			return fmt.Errorf(
				"execution %s of Cloud Run job '%s' did not end in %s; it is still running",
				name,
				job,
				shortDuration(options.Timeout),
			)
		}

		return err
	}

	if condition.Status != "True" {
		return fmt.Errorf(
			"execution %s of Cloud Run job '%s' failed: %s%s",
			name,
			job,
			cmp.Or(condition.Message, condition.Reason, "Cloud Run gave no reason"),
			seeLog(execution.Status.LogURI),
		)
	}

	return ui.Write(client.Streams.Stderr, ui.Text(fmt.Sprintf("Execution %s succeeded.", name)))
}

func seeLog(uri string) string {
	if uri == "" {
		return ""
	}

	return "\nLog: " + uri
}

// follow prints the log of the execution until it ends, and returns its
// Completed condition. The state is asked for every statePause, and the
// log is read beside that at its own pace, so that a slow read of the log
// does not delay the end of the wait. Once the execution has ended its
// result stands: the last reads of the log are extra, and neither the
// timeout nor an interrupt during them changes the result.
func (client Client) follow(
	ctx, parent context.Context,
	execution *jobExecution,
	reader *logReader,
) (cloudRunCondition, error) {
	name := execution.Metadata.Name
	describe := client.command("run", "jobs", "executions", "describe", name, "--format=json")
	failures := 0

	var failing time.Time

	// The reader belongs to the reads of the log until they have stopped.
	reading, stop := context.WithCancel(ctx)
	stopped := make(chan struct{})

	go func() {
		defer close(stopped)

		for logPause(reading) == nil && reading.Err() == nil {
			client.readLog(reading, reader)
		}
	}()

	// halt stops the reads and tells whether they have ended. A read that
	// is going on is given a moment to end: the reader is not for two at
	// once, and a line of the log must not come after the result.
	halt := sync.OnceValue(func() bool {
		stop()

		select {
		case <-stopped:
			return true
		case <-time.After(readerStop):
			return false
		}
	})

	defer halt()

	for {
		if err := statePause(ctx); err != nil {
			return cloudRunCondition{}, err
		}

		data, err := client.Tool().OutputCommand(ctx, describe)

		switch {
		case err == nil:
			failures, failing = 0, time.Time{}
		case ctx.Err() != nil || process.IsInterrupted(ctx, err):
			return cloudRunCondition{}, err
		default:
			if failures++; failures == 1 {
				failing = time.Now()
			}

			// One request that fails says nothing about the execution.
			if failures >= describeAttempts && time.Since(failing) >= describePatience {
				return cloudRunCondition{}, fmt.Errorf(
					"could not read execution %s, which may still be running: %w", name, err,
				)
			}

			continue
		}

		// A new value each time: a field that an answer leaves out must
		// not keep what an earlier answer had.
		var current jobExecution

		if err := json.Unmarshal(data, &current); err != nil {
			return cloudRunCondition{}, fmt.Errorf(
				"invalid Cloud Run response for %s: %w",
				name,
				err,
			)
		}

		*execution = current
		condition, ended := execution.completed()

		if !ended {
			continue
		}

		succeeded, complete := condition.Status == "True", false

		// The last entries reach Cloud Logging after the execution ends.
		// Without the reader, they are left to Cloud Logging.
		if halt() {
			complete = client.lastLog(parent, reader, succeeded)
		}

		// The error of a failed execution names the log itself.
		if succeeded && !complete && execution.Status.LogURI != "" {
			_ = ui.Write(client.Streams.Stderr, ui.Status{
				Tone: ui.Muted,
				Text: "The rest of the log could not be read. Log: " + execution.Status.LogURI,
			})
		}

		return condition, nil
	}
}

// lastLog reads the log of an execution that ended, within lastLogTimeout,
// and stops early when the command is interrupted. After a failure it
// reads a few times with a pause between, as the log tells why. After a
// success it reads twice, and a third time only when the second read
// brought new entries, failed, or nothing of the log has been printed
// yet: a command that went well does not wait long for a log that is
// complete.
//
// It returns whether its last read succeeded.
func (client Client) lastLog(parent context.Context, reader *logReader, succeeded bool) bool {
	ctx, cancel := context.WithTimeout(parent, lastLogTimeout)

	defer cancel()

	pause, complete := logPause, false

	if succeeded {
		pause = statePause
	}

	for read := range jobLogReads {
		if read > 0 {
			if interrupted := pause(ctx); interrupted != nil {
				return false
			}
		}

		var entries int

		entries, complete = client.readLog(ctx, reader)

		if succeeded && read > 0 && complete && entries == 0 && reader.lines > 0 {
			break
		}
	}

	return complete
}

// readLog prints the new entries of the log, and returns their number and
// whether the log was read. The log is for reading: one that cannot be
// read does not fail an execution, and is told once.
func (client Client) readLog(ctx context.Context, reader *logReader) (int, bool) {
	entries, err := reader.read(ctx, 0)
	reader.lines += entries

	if err != nil && ctx.Err() == nil && !reader.failed {
		reader.failed = true

		_ = ui.Write(client.Streams.Stderr, ui.Status{
			Tone: ui.Muted,
			Text: "The log of the execution could not be read: " + shortError(err),
		})
	}

	return entries, err == nil
}

// stateInterval is the pause between two requests for the state of an
// execution.
const stateInterval = 2 * time.Second

// statePause waits until the next request for the state, or until ctx is
// cancelled; tests replace it.
var statePause = func(ctx context.Context) error {
	timer := time.NewTimer(stateInterval)

	defer timer.Stop()

	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
