package cloudrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

const (
	// jobLogReads is how many times the log of a finished execution is
	// read: its last entries reach Cloud Logging after the execution ends.
	jobLogReads = 3
	// describeAttempts is how many requests for the state of an execution
	// may fail in a row before the wait gives up.
	describeAttempts = 4
)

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
// Completed condition. Once the execution has ended its result stands:
// the last reads of the log are extra, and neither the timeout nor an
// interrupt during them changes the result.
func (client Client) follow(
	ctx, parent context.Context,
	execution *jobExecution,
	reader *logReader,
) (cloudRunCondition, error) {
	name := execution.Metadata.Name
	describe := client.command("run", "jobs", "executions", "describe", name, "--format=json")
	failures := 0

	for {
		if err := logPause(ctx); err != nil {
			return cloudRunCondition{}, err
		}

		data, err := client.Tool().OutputCommand(ctx, describe)

		switch {
		case err == nil:
			failures = 0
		case ctx.Err() != nil || process.IsInterrupted(ctx, err):
			return cloudRunCondition{}, err
		default:
			// One request that fails says nothing about the execution.
			if failures++; failures >= describeAttempts {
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
			client.readLog(ctx, reader)

			continue
		}

		// The last entries reach Cloud Logging after the execution ends.
		client.lastLog(parent, reader)

		return condition, nil
	}
}

// lastLog reads the log of an execution that ended, a few times with a
// pause between, and stops early when the command is interrupted.
func (client Client) lastLog(ctx context.Context, reader *logReader) {
	for read := range jobLogReads {
		if read > 0 {
			if interrupted := logPause(ctx); interrupted != nil {
				return
			}
		}

		client.readLog(ctx, reader)
	}
}

// readLog prints the new entries of the log. The log is for reading: one
// that cannot be read does not fail an execution, and is told once.
func (client Client) readLog(ctx context.Context, reader *logReader) {
	if _, err := reader.read(ctx, 0); err != nil && ctx.Err() == nil && !reader.failed {
		reader.failed = true

		_ = ui.Write(client.Streams.Stderr, ui.Status{
			Tone: ui.Muted,
			Text: "The log of the execution could not be read: " + shortError(err),
		})
	}
}
