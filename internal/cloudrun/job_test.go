package cloudrun

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"sync/atomic"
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

// withoutPauses makes the waits of Execute short.
func withoutPauses(t *testing.T) {
	t.Helper()

	logs, state := logPause, statePause
	logPause = func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(time.Millisecond):
			return nil
		}
	}
	statePause = func(context.Context) error { return nil }

	t.Cleanup(func() { logPause, statePause = logs, state })
}

// executeJob runs Execute with the answers that the execution gives when
// it is described, in order.
func executeJob(
	t *testing.T,
	options JobOptions,
	described ...string,
) (stdout, stderr string, runner *processtest.Runner, err error) {
	t.Helper()

	withoutPauses(t)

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
	withoutPauses(t)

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
	logs, state := logPause, statePause
	pauses := 0

	// The log is read only after the execution ended, and the pause before
	// its second read lasts until the command is stopped.
	logPause = func(ctx context.Context) error {
		<-ctx.Done()

		return context.Cause(ctx)
	}
	statePause = func(ctx context.Context) error {
		if pauses++; pauses > 1 {
			<-ctx.Done()

			return context.Cause(ctx)
		}

		return nil
	}

	t.Cleanup(func() { logPause, statePause = logs, state })

	var out, errs bytes.Buffer

	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))
	runner.On("gcloud", "run", "jobs", "executions", "describe").Returns(executionJSON("True", ""))
	runner.On("gcloud", "logging", "read").Returns(
		`[{"insertId": "1", "timestamp": "` + time.Now().UTC().Format(time.RFC3339) +
			`", "textPayload": "migrated"}]`,
	)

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

// stagedPauses makes the first pause of the reads of the log, which is
// that of the reader beside the wait, last until the reader is stopped,
// and the wait start only when that pause has begun. Every later pause
// is one of the last reads, and takes no time.
func stagedPauses(t *testing.T) {
	t.Helper()

	logs, state := logPause, statePause
	entered := make(chan struct{})

	var once, first sync.Once

	logPause = func(ctx context.Context) error {
		blocks := false

		first.Do(func() { blocks = true })

		if !blocks {
			return nil
		}

		once.Do(func() { close(entered) })
		<-ctx.Done()

		return context.Cause(ctx)
	}
	statePause = func(context.Context) error {
		<-entered

		return nil
	}

	t.Cleanup(func() { logPause, statePause = logs, state })
}

func jobClient(runner *processtest.Runner, out, errs *bytes.Buffer) Client {
	return Client{
		Client:  gcloud.Client{Streams: process.IO{Stdout: out, Stderr: errs}, Runner: runner},
		Project: "p",
		Region:  "r",
	}
}

// logEntry1 is an entry of the log of an execution that runs now.
var logEntry1 = `{"insertId": "1", "timestamp": "` + time.Now().UTC().Format(time.RFC3339) +
	`", "textPayload": "migrated"}`

// A command that went well does not wait long for a log that is complete:
// the log is read twice, and a third time only when the second read
// brought something new or nothing has been printed at all. After a
// failure it is read every time.
func TestExecuteReadsTheLastLogAsLongAsItGrows(t *testing.T) {
	for _, test := range []struct {
		name, result string
		answers      []string
		reads        int
	}{
		{"complete after the first read", "True", []string{"[" + logEntry1 + "]"}, 2},
		{"nothing printed yet", "True", []string{"[]", "[]", "[" + logEntry1 + "]"}, 3},
		{"failed", "False", []string{"[" + logEntry1 + "]"}, jobLogReads},
	} {
		t.Run(test.name, func(t *testing.T) {
			stagedPauses(t)

			var out, errs bytes.Buffer

			runner := &processtest.Runner{}
			runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))
			runner.On("gcloud", "run", "jobs", "executions", "describe").
				Returns(executionJSON(test.result, "failed"))

			for _, answer := range test.answers[:len(test.answers)-1] {
				runner.On("gcloud", "logging", "read").Returns(answer).Once()
			}

			runner.On("gcloud", "logging", "read").Returns(test.answers[len(test.answers)-1])

			_ = jobClient(
				runner,
				&out,
				&errs,
			).Execute(ctx, "migrate", JobOptions{Timeout: time.Minute})

			got := strings.Count(strings.Join(runner.Lines(), "\n"), "logging read")

			if got != test.reads || strings.Count(out.String(), "migrated") != 1 {
				t.Errorf("%d reads, want %d; printed %q", got, test.reads, out.String())
			}
		})
	}
}

// The log is read beside the wait, while the execution runs.
func TestExecuteReadsTheLogWhileItWaits(t *testing.T) {
	logs, state := logPause, statePause
	read := make(chan struct{})

	var reads atomic.Int32

	// The wait goes on only after the reader has read twice.
	logPause = func(ctx context.Context) error {
		// The third pause is that of the reader, until it is stopped; the
		// later ones are those of the last reads.
		if reads.Add(1) == 3 {
			close(read)
			<-ctx.Done()

			return context.Cause(ctx)
		}

		return nil
	}
	statePause = func(context.Context) error {
		<-read

		return nil
	}

	t.Cleanup(func() { logPause, statePause = logs, state })

	var out, errs bytes.Buffer

	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))
	runner.On("gcloud", "run", "jobs", "executions", "describe").
		Returns(executionJSON("False", "failed")).Once()
	runner.On("gcloud", "logging", "read").Returns("[" + logEntry1 + "]")

	lines := func() string { return strings.Join(runner.Lines(), "\n") }

	// The first request for the state comes after two reads of the log.
	err := jobClient(runner, &out, &errs).Execute(ctx, "migrate", JobOptions{Timeout: time.Minute})
	before, _, _ := strings.Cut(lines(), "executions describe")

	if err == nil || strings.Count(before, "logging read") != 2 ||
		strings.Count(out.String(), "migrated") != 1 {
		t.Fatalf("error: %v\nlines:\n%s\nprinted: %q", err, lines(), out.String())
	}
}

// Requests for the state that fail for a moment do not fail the wait,
// however fast they fail. Those that keep failing do, and the error tells
// that the execution may go on.
func TestExecuteIsPatientWithFailedRequests(t *testing.T) {
	withoutPauses(t)

	patience := describePatience

	t.Cleanup(func() { describePatience = patience })

	execute := func(failures int) error {
		var out, errs bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))

		for range failures {
			runner.On("gcloud", "run", "jobs", "executions", "describe").Fails(1, "503").Once()
		}

		runner.On("gcloud", "run", "jobs", "executions", "describe").
			Returns(executionJSON("True", ""))
		runner.On("gcloud", "logging", "read").Returns("[]")

		return jobClient(
			runner,
			&out,
			&errs,
		).Execute(ctx, "migrate", JobOptions{Timeout: time.Minute})
	}

	describePatience = time.Hour

	if err := execute(3 * describeAttempts); err != nil {
		t.Errorf("failures within the patience: %v", err)
	}

	describePatience = 0

	if err := execute(describeAttempts); err == nil ||
		!strings.Contains(err.Error(), "may still be running") {
		t.Errorf("failures past the patience: %v", err)
	}

	if err := execute(describeAttempts - 1); err != nil {
		t.Errorf("fewer failures than the attempts: %v", err)
	}
}

// An execution that does not end in time fails the command, also while
// the log is being read beside the wait.
func TestExecuteTimesOut(t *testing.T) {
	logs, state := logPause, statePause
	pause := func(ctx context.Context) error {
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(time.Millisecond):
			return nil
		}
	}
	logPause, statePause = pause, pause

	t.Cleanup(func() { logPause, statePause = logs, state })

	var out, errs bytes.Buffer

	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "jobs", "execute").Returns(executionJSON("", ""))
	runner.On("gcloud", "run", "jobs", "executions", "describe").
		Returns(executionJSON("Unknown", ""))
	runner.On("gcloud", "logging", "read").Returns("[" + logEntry1 + "]")

	err := jobClient(runner, &out, &errs).Execute(
		ctx, "migrate", JobOptions{Timeout: 40 * time.Millisecond},
	)

	if err == nil || !strings.Contains(err.Error(), "did not end") ||
		strings.Count(out.String(), "migrated") != 1 {
		t.Fatalf("error: %v\nprinted: %q", err, out.String())
	}
}
