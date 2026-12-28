package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// runTasks runs a command in a project with the tasks, with the real
// programs of the tasks: sh and what it has built in.
func runTasks(t *testing.T, tasks string, args ...string) result {
	t.Helper()

	return runTasksOn(t, tasks, func(out io.Writer) io.Writer { return out }, args...)
}

// runTasksOn runs args as runTasks does, with the output of taito itself
// written through wrap: ui.Colours makes it that of a terminal.
func runTasksOn(
	t *testing.T,
	tasks string,
	wrap func(io.Writer) io.Writer,
	args ...string,
) result {
	t.Helper()

	directory := t.TempDir()

	for _, name := range []string{"client", "server"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	config := "version: 1\nname: shop\nvariables:\n  domain: example.com\ntasks:\n" + tasks

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	// A task of one command replaces taito, which here is the test: run it
	// as a child instead, in the directory that taito moved to.
	t.Chdir(directory)

	previous := execProcess
	execProcess = func(_ string, argv, environment []string) error {
		command := process.New("", argv...)
		command.Environment = environment

		return process.StatusOf(process.Default().Run(
			context.Background(), command, process.IO{Stdout: &stdout, Stderr: &stderr},
		))
	}

	t.Cleanup(func() { execProcess = previous })

	app := &App{
		Stdin: strings.NewReader(""), Stdout: wrap(&stdout), Stderr: wrap(&stderr), Dir: directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout: stdout.String(), stderr: stderr.String(), err: err}
}

// status is the exit status of a failed task, or 0.
func status(err error) int {
	var exit process.ExitStatus

	if errors.As(err, &exit) {
		return exit.ExitCode()
	}

	return 0
}

func TestTaskCommandForms(t *testing.T) {
	tasks := `
  shell:
    command: echo "one $HOME" | tr a-z A-Z && echo two
  list:
    command: [echo, "a && b"]
  first:
    command: echo "first=$1" && echo rest
  steps:
    commands:
      - echo one
      - [echo, two]
      - command: echo three "$@"
      - echo four
`

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"task", "run", "shell"}, "ONE " + strings.ToUpper(os.Getenv("HOME")) + "\ntwo\n"},
		// The arguments go after a string, and after a list.
		{[]string{"task", "run", "shell", "x y", "z"}, "ONE " + strings.ToUpper(os.Getenv("HOME")) + "\ntwo x y z\n"},
		{[]string{"task", "run", "list", "c"}, "a && b c\n"},
		// A string that says where they go gets them there only.
		{[]string{"task", "run", "first", "x"}, "first=x\nrest\n"},
		// They go to the steps that say so only.
		{[]string{"task", "run", "steps", "more"}, "one\ntwo\nthree more\nfour\n"},
		{[]string{"task", "run", "steps"}, "one\ntwo\nthree\nfour\n"},
	} {
		if out := runTasks(t, tasks, test.args...); out.err != nil || out.stdout != test.want {
			t.Errorf(
				"%v: error %v, stdout %q, stderr %q",
				test.args,
				out.err,
				out.stdout,
				out.stderr,
			)
		}
	}
}

func TestTaskStepsStopAtAFailureAndRunFinally(t *testing.T) {
	tasks := `
  fails:
    commands:
      - echo one
      - command: exit 7
      - echo never
    finally:
      - echo cleanup
  goes-on:
    commands:
      - command: exit 7
        ignoreError: true
      - echo after
  slow:
    commands:
      - command: sleep 5
        timeout: 100ms
  maybe:
    commands:
      - command: echo skipped
        if: test -f missing
      - command: echo ran
        if: test -f taito.yaml
      - command: echo elsewhere
        platforms: [windows]
`

	out := runTasks(t, tasks, "task", "run", "fails")

	if status(out.err) != 7 || out.stdout != "one\ncleanup\n" {
		t.Errorf("fails: error %v, stdout %q", out.err, out.stdout)
	}

	out = runTasks(t, tasks, "task", "run", "goes-on")

	if out.err != nil || out.stdout != "after\n" ||
		!strings.Contains(out.stderr, "failed and the task goes on") {
		t.Errorf("goes-on: error %v, stdout %q, stderr %q", out.err, out.stdout, out.stderr)
	}

	out = runTasks(t, tasks, "task", "run", "slow")

	if out.err == nil || !strings.Contains(out.err.Error(), "did not end in 100ms") {
		t.Errorf("slow: error %v", out.err)
	}

	out = runTasks(t, tasks, "task", "run", "maybe")

	if out.err != nil || out.stdout != "ran\n" ||
		!strings.Contains(out.stderr, "it is for windows") {
		t.Errorf("maybe: error %v, stdout %q, stderr %q", out.err, out.stdout, out.stderr)
	}
}

func TestTaskParallelPrefixesOutputAndRunsAll(t *testing.T) {
	tasks := `
  lint:
    commands:
      - echo before
      - parallel:
          - for: [client, server]
            command: basename "$PWD"; echo "item $ITEM"
            workingDirectory: ${ITEM}
          - task: docs
          - [sh, -c, "echo bad >&2; exit 3"]
      - echo never
  docs:
    command: echo docs ok
  fast:
    commands:
      - parallel:
          - sleep 5
          - exit 4
        failFast: true
`

	out := runTasks(t, tasks, "task", "run", "lint")

	if status(out.err) != 3 {
		t.Fatalf("error %v, stderr %q", out.err, out.stderr)
	}

	for _, line := range []string{
		"client | client\n", "client | item client\n", "server | server\n", "server | item server\n",
		"docs   | docs ok\n",
	} {
		if !strings.Contains(out.stdout, line) {
			t.Errorf("stdout lacks %q:\n%s", line, out.stdout)
		}
	}

	if !strings.HasPrefix(out.stdout, "before\n") || strings.Contains(out.stdout, "never") ||
		!strings.Contains(out.stderr, "sh     | bad\n") ||
		!strings.Contains(out.stderr, "failed in parallel: sh") {
		t.Errorf("stdout %q, stderr %q", out.stdout, out.stderr)
	}

	// failFast stops the others, and the status is that of the failure.
	if out := runTasks(t, tasks, "task", "run", "fast"); status(out.err) != 4 {
		t.Errorf("fast: error %v, stderr %q", out.err, out.stderr)
	}

	if out := runTasks(t, tasks, "task", "run", "fast", "more"); out.err == nil ||
		!strings.Contains(out.err.Error(), "it has several steps, and none of them says where") {
		t.Errorf("arguments: error %v", out.err)
	}
}

func TestTaskDependenciesRunOnceAndInOrder(t *testing.T) {
	tasks := `
  generate:
    command: echo generate
    internal: true
  build:
    deps: [generate]
    command: echo build
  unit:
    deps: [generate]
    command: echo unit
  e2e:
    deps: [generate, build]
    command: echo e2e
  test:
    deps: [unit]
    commands:
      - task: e2e
      - task: unit
`

	out := runTasks(t, tasks, "task", "run", "test")

	// unit runs again as a step, which is an instruction, and generate
	// runs once.
	if out.err != nil || out.stdout != "generate\nunit\nbuild\ne2e\nunit\n" {
		t.Errorf("error %v, stdout %q, stderr %q", out.err, out.stdout, out.stderr)
	}

	if out := runTasks(t, tasks, "task", "run", "generate"); out.err == nil ||
		!strings.Contains(out.err.Error(), `task "generate" is internal`) {
		t.Errorf("internal: error %v", out.err)
	}

	if out := runTasks(t, tasks, "task", "list"); strings.Contains(out.stdout, "generate") ||
		!strings.Contains(out.stdout, "build") {
		t.Errorf("list: %q", out.stdout)
	}
}

func TestTaskEnvRequiresAndPreconditions(t *testing.T) {
	tasks := `
  show:
    aliases: [print]
    env:
      WHERE: task
      URL: https://${var.domain}
    commands:
      - echo "$WHERE $URL $TAITO_ENV"
      - command: echo "$WHERE"
        env:
          WHERE: step
      - task: called
        env:
          GIVEN: from-step
  called:
    env:
      WHERE: called
    command: echo "$WHERE $GIVEN"
  release:
    requires:
      - VERSION
      - name: CHANNEL
        values: [stable, beta]
    preconditions:
      - command: test "$VERSION" != 0
        message: Version 0 is not released
    confirm: Release to production?
    command: echo "release $VERSION $CHANNEL $1"
`

	out := runTasks(t, tasks, "task", "run", "print")

	if out.err != nil || out.stdout != "task https://example.com local\nstep\ncalled from-step\n" {
		t.Errorf("show: error %v, stdout %q, stderr %q", out.err, out.stdout, out.stderr)
	}

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"release"}, `task "release" requires VERSION: pass VERSION=VALUE`},
		{[]string{"release", "VERSION=1"}, `task "release" requires CHANNEL`},
		{[]string{"release", "VERSION=1", "CHANNEL=x"}, `CHANNEL is "x"; the values are stable, beta`},
		{[]string{"--yes", "release", "VERSION=0", "CHANNEL=beta"}, "does not run: Version 0 is not released"},
		// The question needs an answer.
		{[]string{"release", "VERSION=1", "CHANNEL=beta"}, "pass --yes to confirm"},
	} {
		out := runTasks(t, tasks, append([]string{"task", "run"}, test.args...)...)

		if out.err == nil || !strings.Contains(out.err.Error(), test.want) {
			t.Errorf("%v: error %v, want %q", test.args, out.err, test.want)
		}
	}

	out = runTasks(t, tasks, "task", "run", "--yes", "release", "VERSION=1", "CHANNEL=beta", "X=1")

	if out.err != nil || out.stdout != "release 1 beta X=1\n" {
		t.Errorf("release: error %v, stdout %q, stderr %q", out.err, out.stdout, out.stderr)
	}

	t.Setenv("VERSION", "2")
	t.Setenv("CHANNEL", "stable")

	out = runTasks(t, tasks, "task", "run", "--yes", "release")

	if out.err != nil || out.stdout != "release 2 stable \n" {
		t.Errorf("release from the environment: error %v, stdout %q", out.err, out.stdout)
	}
}

func TestCompoundTaskPlan(t *testing.T) {
	tasks := `
  generate:
    command: echo generate
  lint:
    deps: [generate]
    confirm: Lint now?
    preconditions:
      - test -f taito.yaml
    commands:
      - parallel:
          - for: [client, server]
            command: npm run lint
            workingDirectory: ${ITEM}
      - command: echo done "$@"
        if: test -f report
        timeout: 10s
    finally:
      - [rm, -f, report]
`

	out := runTasks(t, tasks, "task", "run", "--plan", "lint", "arg")

	if out.err != nil {
		t.Fatalf("error %v, stderr %q", out.err, out.stderr)
	}

	for _, want := range []string{
		"# Task           lint\n",
		"# Asks first     Lint now?\n",
		"# a check: the task does not start when it fails\n",
		"sh -c 'test -f taito.yaml'\n",
		"# dependency generate, which runs once\n",
		"# at the same time: client, server; output prefixed with client\n",
		"/client && TAITO_ENV=local TAITO_PROJECT=shop ITEM=client sh -c 'npm run lint'\n",
		"# only if this succeeds: test -f report\n# stopped after 10s\n",
		`sh -c 'echo done "$@"' lint arg` + "\n",
		"# finally: runs also when a step failed\n",
		"rm -f report\n",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("the plan lacks %q:\n%s", want, out.stdout)
		}
	}

	out = runTasks(t, tasks, "task", "run", "--plan", "--output", "json", "lint")

	if out.err != nil || !strings.Contains(out.stdout, `"confirm":["Lint now?"]`) ||
		!strings.Contains(out.stdout, `"notes":["dependency generate, which runs once"]`) {
		t.Errorf("json: error %v\n%s", out.err, out.stdout)
	}
}

func TestTaskStepsAndParallelOutputAreStyledInATerminal(t *testing.T) {
	tasks := `
  check:
    commands:
      - echo start
      - parallel:
          - for: [client, server]
            command: echo $ITEM
          - command: exit 3
            ignoreError: true
          - "echo   a long command that goes on and on and on and on and on and on and on"
    finally:
      - echo done
`

	out := runTasksOn(t, tasks, ui.Colours, "task", "run", "check")

	if out.err != nil {
		t.Fatalf("error %v, stderr %q", out.err, out.stderr)
	}

	plain := stripStyles(out.stderr)

	for _, want := range []string{
		"› check · step 1 of 3 · echo start\n",
		"› check · step 2 of 3 · parallel: client, server, exit, echo\n",
		"› check · step 3 of 3 · finally\n",
		"  ✓ client  ", "  ✓ server  ", "  ▲ exit    failed, ignored\n", "  ✓ echo    ",
	} {
		if !strings.Contains(plain, want) {
			t.Errorf("stderr has no %q:\n%s", want, plain)
		}
	}

	// Each entry has its own colour before its lines, and the lines stay
	// as the command wrote them.
	client, server := ui.LinePrefix(0, "client", 6), ui.LinePrefix(1, "server", 6)

	if client == server || !strings.Contains(out.stdout, client+"client\n") ||
		!strings.Contains(out.stdout, server+"server\n") {
		t.Errorf("stdout %q", out.stdout)
	}

	// Without a terminal nothing is added but the plain prefix.
	out = runTasks(t, tasks, "task", "run", "check")

	if strings.Contains(out.stderr, "step") || strings.Contains(out.stderr, "✓") ||
		!strings.Contains(out.stdout, "client | client\n") || strings.Contains(out.stdout, "\x1b") {
		t.Errorf("stdout %q, stderr %q", out.stdout, out.stderr)
	}
}

func TestTaskStepTextIsCut(t *testing.T) {
	plan := taskPlan{command: []string{"sh", "-c", strings.Repeat("word ", 30)}}

	text := taskNode{plan: &plan, kind: "step"}.stepText(false)

	if len([]rune(text)) != stepTextWidth || !strings.HasSuffix(text, "…") {
		t.Errorf("text %q", text)
	}
}
