package cloudrun

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// logClient returns a client whose service api exists, and its output.
func logClient(runner *processtest.Runner) (Client, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer

	runner.On("gcloud", "run", "services", "describe", "api").Returns(serviceJSON("api-1", nil))

	return Client{
		Client: gcloud.Client{
			Streams: process.IO{Stdout: &stdout, Stderr: &stderr}, Runner: runner,
		},
		Project: "p",
		Region:  "r",
	}, &stdout, &stderr
}

func logText(id string, at time.Time, text string) string {
	return fmt.Sprintf(`{"insertId": %q, "timestamp": %q, "textPayload": %q}`,
		id, at.UTC().Format(time.RFC3339Nano), text)
}

func TestLogsPrintsEveryKindOfEntry(t *testing.T) {
	runner := &processtest.Runner{}
	client, stdout, _ := logClient(runner)

	// As gcloud returns them: the newest first.
	runner.On("gcloud", "logging", "read").Returns(`[
  {"insertId": "9", "timestamp": "2026-12-28T10:00:09Z",
   "protoPayload": {"@type": "type.googleapis.com/google.cloud.audit.AuditLog",
     "methodName": "/InternalServices.ReplaceInternalService", "status": {"message": "Ready"}}},
  {"insertId": "8", "timestamp": "2026-12-28T10:00:08Z", "jsonPayload": {"message": {"a": 1}}},
  {"insertId": "7", "timestamp": "2026-12-28T10:00:07Z", "severity": "INFO",
   "httpRequest": {"requestMethod": "GET", "status": 200, "requestUrl": "https://api.example.com/x"}},
  {"insertId": "6", "timestamp": "2026-12-28T10:00:06Z", "severity": "WARNING",
   "jsonPayload": {"message": "slow", "msg": "other"}, "httpRequest": {"requestMethod": "GET"}},
  {"insertId": "5", "timestamp": "2026-12-28T10:00:05Z", "jsonPayload": {
     "event": "x",
     "count": 2}},
  {"insertId": "4", "timestamp": "2026-12-28T10:00:04Z", "jsonPayload": {"msg": "pino", "level": 30}},
  {"insertId": "3", "timestamp": "2026-12-28T10:00:03.123456789Z", "severity": "ERROR",
   "jsonPayload": {"message": "structured", "user": 1}},
  {"insertId": "2", "timestamp": "2026-12-28T10:00:02Z", "severity": "DEFAULT", "textPayload": "two\nlines\n"},
  {"insertId": "1", "timestamp": "2026-12-28T10:00:01Z", "severity": "INFO", "textPayload": "plain"}
]`)

	if err := client.Logs(ctx, "api", LogOptions{Since: time.Hour}); err != nil {
		t.Fatal(err)
	}

	want := `PROJECT: p REGION: r SERVICE: api
2026-12-28T10:00:01.000Z INFO plain
2026-12-28T10:00:02.000Z two
lines
2026-12-28T10:00:03.123Z ERROR structured
2026-12-28T10:00:04.000Z pino
2026-12-28T10:00:05.000Z {"event":"x","count":2}
2026-12-28T10:00:06.000Z WARNING slow
2026-12-28T10:00:07.000Z INFO GET 200 https://api.example.com/x
2026-12-28T10:00:08.000Z {"message":{"a":1}}
2026-12-28T10:00:09.000Z /InternalServices.ReplaceInternalService Ready
`

	if got := stdout.String(); got != want {
		t.Errorf("logs:\n%s\nwant:\n%s", got, want)
	}

	if len(runner.Calls) != 2 {
		t.Fatalf("ran %v", runner.Lines())
	}

	arguments := runner.Calls[1].Arguments
	filter := regexp.MustCompile(
		`^resource\.type="cloud_run_revision" AND resource\.labels\.service_name="api" ` +
			`AND resource\.labels\.location="r" AND timestamp>="[0-9-]+T[0-9:.]+Z"$`,
	)

	if !filter.MatchString(arguments[3]) ||
		strings.Join(arguments[4:], " ") != "--project p --format=json --order=desc --limit=400" {
		t.Errorf("command %q", arguments)
	}
}

func TestLogsWithoutEntries(t *testing.T) {
	runner := &processtest.Runner{}
	client, _, stderr := logClient(runner)
	runner.On("gcloud", "logging", "read").Returns("[]\n")

	if err := client.Logs(ctx, "api", LogOptions{Since: 24 * time.Hour}); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(stderr.String(), "No log entries in the last 24h") {
		t.Errorf("stderr %q", stderr.String())
	}
}

func TestLogsOfAServiceThatDoesNotExist(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud", "run", "services", "describe").Fails(1, "ERROR: NOT_FOUND")

	client, _, _ := logClient(runner)

	if err := client.Logs(ctx, "api", LogOptions{Since: time.Hour}); err == nil ||
		!strings.Contains(err.Error(), "could not describe Cloud Run service 'api'") ||
		len(runner.Calls) != 1 {
		t.Errorf("error %v, ran %v", err, runner.Lines())
	}
}

// Following reads again from a little before the newest entry, so that a
// late entry shows, and prints no entry twice.
func TestLogsFollowsWithoutDuplicates(t *testing.T) {
	runner := &processtest.Runner{}
	client, stdout, _ := logClient(runner)
	start := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	first := logText("a", start, "first")
	second := logText("b", start.Add(20*time.Second), "second")
	// It arrived after second, from another instance.
	late := logText("c", start.Add(15*time.Second), "late")
	// The same ID at another time is another entry.
	third := logText("b", start.Add(2*time.Minute), "third")

	for _, answer := range []string{
		"[" + second + "," + first + "]",
		"[" + first + "," + late + "," + second + "]",
		"[]",
		"[" + second + "," + third + "]",
		"[" + third + "]",
	} {
		runner.On("gcloud", "logging", "read").Returns(answer).Once()
	}

	follow, cancel := context.WithCancelCause(ctx)

	defer cancel(nil)

	pauses := 0
	wait := logPause

	defer func() { logPause = wait }()

	stop := errors.New("stopped")
	logPause = func(ctx context.Context) error {
		if pauses++; pauses == 5 {
			cancel(stop)
			return wait(ctx)
		}

		return nil
	}

	err := client.Logs(follow, "api", LogOptions{Since: time.Hour, Follow: true})

	if !errors.Is(err, stop) {
		t.Fatalf("error %v", err)
	}

	var texts []string

	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n")[1:] {
		_, text, _ := strings.Cut(line, " ")
		texts = append(texts, text)
	}

	if got := strings.Join(texts, " "); got != "first second late third" {
		t.Errorf("printed %q", got)
	}

	// Each read after the first is unlimited and starts 30 seconds before
	// the newest entry.
	for index, from := range map[int]time.Time{
		2: start.Add(-10 * time.Second),
		5: start.Add(90 * time.Second),
	} {
		line := strings.Join(runner.Calls[index].Arguments, " ")

		if !strings.Contains(line, `timestamp>="`+from.UTC().Format(time.RFC3339Nano)+`"`) ||
			!strings.HasSuffix(line, "--order=asc") {
			t.Errorf("read %d: %s", index, line)
		}
	}
}

// The entries that the limit of the first read left out stay out.
func TestLogsFollowsFromTheOldestOfALimitedRead(t *testing.T) {
	start := time.Now().Truncate(time.Second)
	reader := logReader{
		client:  Client{Client: gcloud.Client{Streams: process.IO{Stdout: &bytes.Buffer{}}}},
		from:    start.Add(-time.Hour),
		printed: map[string]time.Time{},
	}
	entries := []logEntry{{ID: "a", Timestamp: start}, {ID: "b", Timestamp: start.Add(time.Second)}}

	if _, err := reader.print(entries, true); err != nil {
		t.Fatal(err)
	}

	if !reader.from.Equal(start) {
		t.Errorf("the next read starts at %s, want %s", reader.from, start)
	}
}
