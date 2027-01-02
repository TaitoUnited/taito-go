package process

import (
	"context"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// Timings collects how long the commands of a runner took.
type Timings struct {
	mu      sync.Mutex
	entries []Timing
	spans   [][2]time.Time
}

// Timing is the time that the runs of one program took together.
type Timing struct {
	// Program names the program, with the command words of a tool that
	// Taito knows, such as "terraform init": never an option or a value.
	Program  string
	Runs     int
	Duration time.Duration
}

// timedWords is how many command words follow the program in a name.
const timedWords = 3

// toolWords are the command words of the tools that Taito runs itself. A
// word that is not among them may be a value, such as the name of a
// database or a password that a task gives its script, and is never part
// of a name: any other program is named by its program alone.
var toolWords = map[string][]string{
	"terraform": {"init", "plan", "apply", "destroy", "output", "import", "state", "validate"},
	"pulumi": {
		"up", "preview", "destroy", "stack", "output", "select", "rm", "ls", "refresh", "cancel",
	},
	"helm": {
		"upgrade", "rollback", "dependency", "build", "update", "template", "status", "list",
		"uninstall", "diff", "get", "history", "lint", "repo", "registry", "login", "pull", "push",
	},
	"kubectl": {
		"get", "describe", "logs", "exec", "apply", "delete", "rollout", "status", "restart",
		"port-forward", "top", "cp", "scale", "wait", "create", "patch", "config", "auth",
	},
	"docker": {
		"compose", "buildx", "run", "build", "push", "pull", "image", "inspect", "imagetools",
		"create", "login", "tag", "up", "down", "ps", "logs", "exec", "stop", "start", "restart",
		"rm", "bake", "config", "ls", "version", "info", "context", "manifest",
	},
	"gcloud": {
		"run", "jobs", "executions", "describe", "execute", "update", "services", "revisions",
		"logging", "read", "secrets", "versions", "access", "add", "create", "delete", "list",
		"sql", "instances", "users", "databases", "auth", "print-access-token", "configure-docker",
		"container", "clusters", "get-credentials", "artifacts", "docker", "images", "storage",
		"config", "components", "beta", "alpha", "ssh", "compute",
	},
}

// timedName names command by its program, and for a tool of toolWords by
// its first command words. An option of the tool, and the word after an
// option without "=", which may be its value, are passed over.
func timedName(command Command) string {
	if command.TimedAs != "" {
		return command.TimedAs
	}

	if len(command.Arguments) == 0 {
		return ""
	}

	words := []string{command.Arguments[0]}
	known := toolWords[filepath.Base(command.Arguments[0])]
	afterOption := false

	for _, argument := range command.Arguments[1:] {
		switch {
		case len(words) > timedWords:
			return strings.Join(words, " ")
		case strings.HasPrefix(argument, "-"):
			afterOption = !strings.Contains(argument, "=")
		case slices.Contains(known, argument):
			words, afterOption = append(words, argument), false
		case afterOption:
			// What may be the value of the option before it, as in
			// kubectl --context NAME get.
			afterOption = false
		default:
			return strings.Join(words, " ")
		}
	}

	return strings.Join(words, " ")
}

func (timings *Timings) add(command Command, started time.Time) {
	timings.Record(timedName(command), started)
}

// Record adds a run of the program name that began at started and ends
// now, such as the wait until a program in the background is ready.
func (timings *Timings) Record(name string, started time.Time) {
	if timings == nil {
		return
	}

	ended := time.Now()

	timings.mu.Lock()
	defer timings.mu.Unlock()

	timings.spans = append(timings.spans, [2]time.Time{started, ended})

	for index := range timings.entries {
		if timings.entries[index].Program == name {
			timings.entries[index].Runs++
			timings.entries[index].Duration += ended.Sub(started)

			return
		}
	}

	timings.entries = append(
		timings.entries,
		Timing{Program: name, Runs: 1, Duration: ended.Sub(started)},
	)
}

// Entries returns the programs in the order in which they first ran.
func (timings *Timings) Entries() []Timing {
	timings.mu.Lock()
	defer timings.mu.Unlock()

	return append([]Timing(nil), timings.entries...)
}

// Busy is how long at least one program ran: programs that ran at the
// same time count once.
func (timings *Timings) Busy() time.Duration {
	timings.mu.Lock()
	spans := slices.Clone(timings.spans)
	timings.mu.Unlock()

	slices.SortFunc(spans, func(a, b [2]time.Time) int { return a[0].Compare(b[0]) })

	var (
		busy time.Duration
		end  time.Time
	)

	for _, span := range spans {
		start := span[0]

		if start.Before(end) {
			start = end
		}

		if span[1].After(start) {
			busy += span[1].Sub(start)
			end = span[1]
		}
	}

	return busy
}

// TimingsOf returns where runner adds the time of its commands, or nil.
func TimingsOf(runner Runner) *Timings {
	switch runner := Use(runner).(type) {
	case Exec:
		return runner.Timings
	case timer:
		return runner.timings
	case tracer:
		return TimingsOf(runner.runner)
	case Container:
		return TimingsOf(runner.Runner)
	}

	return nil
}

// Timed returns runner with the time of each of its commands added to
// timings. A program that runs in a container is timed with the start of
// its container.
func Timed(runner Runner, timings *Timings) Runner {
	if exec, ok := Use(runner).(Exec); ok {
		exec.Timings = timings
		return exec
	}

	return timer{runner: runner, timings: timings}
}

type timer struct {
	runner  Runner
	timings *Timings
}

func (t timer) Run(ctx context.Context, command Command, streams IO) error {
	defer t.timings.add(command, time.Now())

	return t.runner.Run(ctx, command, streams)
}

func (t timer) Output(ctx context.Context, command Command, stderr io.Writer) ([]byte, error) {
	defer t.timings.add(command, time.Now())

	return t.runner.Output(ctx, command, stderr)
}
