package cloudrun

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

const (
	// logLines is how many of the past entries logs prints at most, as many
	// as compose logs.
	logLines = 400
	// logInterval is the pause between two reads of the followed logs.
	// Cloud Logging allows 60 reads a minute in a project by default.
	logInterval = 5 * time.Second
	// logOverlap is how far before the newest printed entry the next read
	// starts: entries of several instances arrive in no strict order.
	logOverlap = 30 * time.Second
)

// LogOptions are the options of Logs.
type LogOptions struct {
	// Since is how far back the past entries go.
	Since time.Duration
	// Follow keeps printing new entries until ctx is cancelled.
	Follow bool
}

// logEntry is the part of an entry of Cloud Logging that logs prints. An
// entry has one of the payloads, and that of a request may have none.
type logEntry struct {
	ID           string          `json:"insertId"`
	Timestamp    time.Time       `json:"timestamp"`
	Severity     string          `json:"severity"`
	TextPayload  string          `json:"textPayload"`
	JSONPayload  json.RawMessage `json:"jsonPayload"`
	ProtoPayload json.RawMessage `json:"protoPayload"`
	HTTPRequest  *logRequest     `json:"httpRequest"`
}

type logRequest struct {
	Method string `json:"requestMethod"`
	URL    string `json:"requestUrl"`
	Status int    `json:"status"`
}

// message returns the text of the entry: the text payload, the message of
// a structured payload, which is message or msg by the logging library, or
// the whole payload when it has neither.
func (entry logEntry) message() string {
	if entry.TextPayload != "" {
		return strings.TrimRight(entry.TextPayload, "\r\n")
	}

	var fields map[string]any

	if json.Unmarshal(entry.JSONPayload, &fields) == nil {
		for _, name := range []string{"message", "msg"} {
			if text, ok := fields[name].(string); ok && text != "" {
				return strings.TrimRight(text, "\r\n")
			}
		}
	}

	if request := entry.HTTPRequest; request != nil && len(fields) == 0 {
		return strings.TrimSpace(
			fmt.Sprintf("%s %d %s", request.Method, request.Status, request.URL),
		)
	}

	// An audit entry, such as of a deployment, is long: the method and the
	// status tell what happened.
	var audit struct {
		Method string `json:"methodName"`
		Status struct {
			Message string `json:"message"`
		} `json:"status"`
	}

	if json.Unmarshal(entry.ProtoPayload, &audit) == nil && audit.Method != "" {
		return strings.TrimSpace(audit.Method + " " + audit.Status.Message)
	}

	payload := entry.JSONPayload

	if len(payload) == 0 {
		payload = entry.ProtoPayload
	}

	var compact bytes.Buffer

	if json.Compact(&compact, payload) != nil {
		return ""
	}

	return compact.String()
}

// line is the entry as logs prints it: the time in UTC, the severity when
// the entry has one, and the message.
func (entry logEntry) line() string {
	words := []string{entry.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z")}

	if entry.Severity != "" && entry.Severity != "DEFAULT" {
		words = append(words, entry.Severity)
	}

	return strings.Join(append(words, entry.message()), " ")
}

// logReader reads the entries of a service with gcloud logging read, and
// remembers which it printed. gcloud run services logs prints the text
// payload only, so that the entries of a service that logs JSON are empty.
type logReader struct {
	client Client
	// service names what is read: a service, or with kind something else.
	service string
	kind    string
	// filter selects the entries, for other than the entries of a service.
	filter string
	// keepFrom keeps from where it is, for a filter that selects few
	// entries: every read then returns them all.
	keepFrom bool
	// failed tells that a failed read was reported.
	failed bool
	// lines is how many entries the reads of a job printed.
	lines int
	// from is the time that the next read starts at. An entry within the
	// overlap is read again; printed has the times of those by their IDs.
	from    time.Time
	printed map[string]time.Time
}

// read prints the entries that were not printed yet, oldest first, and
// returns their number. With a limit it reads only that many of the newest.
func (reader *logReader) read(ctx context.Context, limit int) (int, error) {
	client := reader.client
	args := []string{
		"logging",
		"read",
		fmt.Sprintf(
			`%s AND resource.labels.location=%q AND timestamp>=%q`,
			cmp.Or(reader.filter, fmt.Sprintf(
				`resource.type="cloud_run_revision" AND resource.labels.service_name=%q`,
				reader.service,
			)),
			client.Region,
			reader.from.UTC().Format(time.RFC3339Nano),
		),
		"--project",
		client.Project,
		"--format=json",
	}

	// The newest entries come first by default, which a limit needs.
	if limit > 0 {
		args = append(args, "--order=desc", "--limit="+strconv.Itoa(limit))
	} else {
		args = append(args, "--order=asc")
	}

	data, err := client.Tool().Output(ctx, args...)

	if err != nil {
		return 0, fmt.Errorf(
			"could not read the logs of Cloud Run %s '%s': %w",
			cmp.Or(reader.kind, "service"),
			reader.service,
			err,
		)
	}

	var entries []logEntry

	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &entries); err != nil {
			return 0, fmt.Errorf("invalid Cloud Logging response for %s: %w", reader.service, err)
		}
	}

	if limit > 0 {
		slices.Reverse(entries)
	}

	slices.SortStableFunc(entries, func(a, b logEntry) int {
		return a.Timestamp.Compare(b.Timestamp)
	})

	return reader.print(entries, limit > 0 && len(entries) >= limit)
}

// print prints the entries that were not printed yet and moves from. With
// cut, older entries than these exist that the limit left out, and the next
// read must not return them.
func (reader *logReader) print(entries []logEntry, cut bool) (int, error) {
	var lines []ui.Block

	newest := reader.from

	for _, entry := range entries {
		// An ID is unique among the entries of one time.
		id := cmp.Or(entry.ID, entry.message()) + " " + entry.Timestamp.Format(time.RFC3339Nano)

		if _, found := reader.printed[id]; found {
			continue
		}

		reader.printed[id] = entry.Timestamp
		lines = append(lines, ui.Text(entry.line()))
	}

	for _, timestamp := range reader.printed {
		if timestamp.After(newest) {
			newest = timestamp
		}
	}

	if cut {
		reader.from = entries[0].Timestamp
	}

	if start := newest.Add(-logOverlap); start.After(reader.from) && !reader.keepFrom {
		reader.from = start
	}

	for id, timestamp := range reader.printed {
		if timestamp.Before(reader.from) {
			delete(reader.printed, id)
		}
	}

	if len(lines) == 0 {
		return 0, nil
	}

	return len(lines), ui.Write(reader.client.Streams.Stdout, lines...)
}

// Logs prints the newest entries of the logs of service, and with Follow
// the new ones until ctx is cancelled. It reads them again every few
// seconds: the streaming commands of gcloud print no structured logs, or
// need components that gcloud does not install by default.
func (client Client) Logs(ctx context.Context, service string, options LogOptions) error {
	if client.Project == "" || client.Region == "" {
		return errors.New("configure the Google Cloud project and region")
	}

	// A service that does not exist has no entries, and no error either.
	if err := client.describe(ctx, service); err != nil {
		return err
	}

	fmt.Fprintf(
		client.Streams.Stdout,
		"PROJECT: %s REGION: %s SERVICE: %s\n",
		client.Project,
		client.Region,
		service,
	)

	reader := logReader{
		client:  client,
		service: service,
		from:    time.Now().Add(-options.Since),
		printed: map[string]time.Time{},
	}
	count, err := reader.read(ctx, logLines)

	if err != nil {
		return err
	}

	if count == 0 {
		text := fmt.Sprintf("No log entries in the last %s", shortDuration(options.Since))

		if err := ui.Write(
			client.Streams.Stderr,
			ui.Status{Tone: ui.Muted, Text: text},
		); err != nil {
			return err
		}
	}

	for options.Follow {
		if err := logPause(ctx); err != nil {
			return err
		}

		if _, err := reader.read(ctx, 0); err != nil {
			return err
		}
	}

	return nil
}

// logPause waits until the next read, or until ctx is cancelled; tests
// replace it.
var logPause = func(ctx context.Context) error {
	timer := time.NewTimer(logInterval)

	defer timer.Stop()

	select {
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-timer.C:
		return nil
	}
}

// shortDuration writes a duration without its zero parts: 24h for 24h0m0s.
func shortDuration(duration time.Duration) string {
	text := duration.String()

	if strings.HasSuffix(text, "m0s") {
		text = strings.TrimSuffix(text, "0s")
	}

	if strings.HasSuffix(text, "h0m") {
		text = strings.TrimSuffix(text, "0m")
	}

	return text
}
