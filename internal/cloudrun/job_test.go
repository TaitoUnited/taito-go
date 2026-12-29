package cloudrun

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func executionJSON(status, message string) string {
	condition := ""

	if status != "" {
		condition = `{"type": "Completed", "status": "` + status + `", "message": "` + message + `"}`
	}

	return `{"metadata": {"name": "migrate-abc12"}, "status": {"conditions": [` + condition +
		`], "logUri": "https://console.cloud.google.com/logs/viewer?x=1"}}`
}

// executeJob runs Execute with the answers that the execution gives when
// it is described, in order.
func executeJob(
	t *testing.T,
	options JobOptions,
	described ...string,
) (stdout, stderr string, runner *processtest.Runner, err error) {
	t.Helper()

	wait := logPause
	logPause = func(context.Context) error { return nil }

	t.Cleanup(func() { logPause = wait })

	var out, errs bytes.Buffer

	runner = &processtest.Runner{}
	runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))

	for _, answer := range described[:len(described)-1] {
		runner.On("gcloud", "run", "jobs", "executions", "describe").Returns(answer).Once()
	}

	runner.On("gcloud", "run", "jobs", "executions", "describe").
		Returns(described[len(described)-1])
	runner.On("gcloud", "logging", "read").Returns(
		`[{"insertId": "1", "timestamp": "` + time.Now().UTC().Format(time.RFC3339) +
			`", "severity": "INFO", ` +
			`"textPayload": "migrated 3 files"}]`,
	)

	client := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &out, Stderr: &errs}, Runner: runner},
		Project: "p",
		Region:  "r",
	}

	if options.Timeout == 0 {
		options.Timeout = time.Minute
	}

	err = client.Execute(ctx, "migrate", options)

	return out.String(), errs.String(), runner, err
}

func TestExecuteWaitsForTheExecutionAndPrintsItsLog(t *testing.T) {
	stdout, stderr, runner, err := executeJob(
		t,
		JobOptions{Image: "registry.example.com/shop/server:abc"},
		executionJSON("Unknown", ""),
		executionJSON("True", ""),
	)

	if err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()

	// The image is set before the execution starts, and the log is that of
	// this execution, printed once.
	if !strings.Contains(
		lines[0],
		"run jobs update migrate --image registry.example.com/shop/server:abc",
	) ||
		!strings.Contains(lines[1], "run jobs execute migrate --async") ||
		strings.Count(stdout, "migrated 3 files") != 1 ||
		!strings.Contains(stderr, "Execution migrate-abc12 succeeded") {
		t.Fatalf("lines: %v\nstdout: %s\nstderr: %s", lines, stdout, stderr)
	}

	read := strings.Join(lines, "\n")

	if !strings.Contains(read, `resource.type="cloud_run_job"`) ||
		!strings.Contains(read, `execution_name"="migrate-abc12"`) {
		t.Fatalf("log filter: %s", read)
	}
}

func TestExecuteFailsWithTheExecution(t *testing.T) {
	_, _, runner, err := executeJob(
		t, JobOptions{}, executionJSON("False", "Task migrate-abc12-task0 failed"),
	)

	if err == nil || !strings.Contains(err.Error(), "Task migrate-abc12-task0 failed") ||
		!strings.Contains(err.Error(), "Log: https://console.cloud.google.com") {
		t.Fatalf("error: %v", err)
	}

	if strings.Contains(strings.Join(runner.Lines(), "\n"), "jobs update") {
		t.Fatal("the job was updated without an image")
	}
}

// One request for the state that fails does not fail the wait, and a
// field that a later answer leaves out does not keep an earlier value.
func TestExecuteSurvivesAFailedRequest(t *testing.T) {
	wait := logPause
	logPause = func(context.Context) error { return nil }

	t.Cleanup(func() { logPause = wait })

	var out, errs bytes.Buffer

	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))
	runner.On("gcloud", "run", "jobs", "executions", "describe").Fails(1, "HTTPError 503").Once()
	runner.On("gcloud", "run", "jobs", "executions", "describe").
		Returns(executionJSON("Unknown", "Waiting for execution to complete.")).Once()
	runner.On("gcloud", "run", "jobs", "executions", "describe").Returns(
		`{"metadata": {"name": "migrate-abc12"}, "status": {"conditions": ` +
			`[{"type": "Completed", "status": "False", "reason": "NonZeroExitCode"}]}}`,
	)
	runner.On("gcloud", "logging", "read").Fails(1, "PERMISSION_DENIED: logging.logEntries.list")

	client := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &out, Stderr: &errs}, Runner: runner},
		Project: "p",
		Region:  "r",
	}
	err := client.Execute(ctx, "migrate", JobOptions{Timeout: time.Minute})

	if err == nil || !strings.Contains(err.Error(), "failed: NonZeroExitCode") ||
		strings.Contains(err.Error(), "Waiting for execution") {
		t.Fatalf("error: %v", err)
	}

	// A log that cannot be read is told once, and fails nothing.
	if strings.Count(errs.String(), "The log of the execution could not be read") != 1 {
		t.Fatalf("stderr: %s", errs.String())
	}
}

// The result of an execution that ended stands when the timeout passes
// during the last reads of its log.
func TestExecuteKeepsTheResultOfAnEndedExecution(t *testing.T) {
	wait := logPause
	pauses := 0
	logPause = func(ctx context.Context) error {
		if pauses++; pauses > 1 {
			<-ctx.Done()

			return context.Cause(ctx)
		}

		return nil
	}

	t.Cleanup(func() { logPause = wait })

	var out, errs bytes.Buffer

	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))
	runner.On("gcloud", "run", "jobs", "executions", "describe").Returns(executionJSON("True", ""))
	runner.On("gcloud", "logging", "read").Returns("[]")

	parent, cancel := context.WithCancel(ctx)

	// The pause after the execution ended is cut short.
	time.AfterFunc(50*time.Millisecond, cancel)

	client := Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: &out, Stderr: &errs}, Runner: runner},
		Project: "p",
		Region:  "r",
	}

	if err := client.Execute(parent, "migrate", JobOptions{Timeout: time.Minute}); err != nil ||
		!strings.Contains(errs.String(), "succeeded") {
		t.Fatalf("error: %v\n%s", err, errs.String())
	}
}
