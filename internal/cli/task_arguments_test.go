package cli

import (
	"strings"
	"testing"
)

const argumentTasks = `
  block:
    description: Prints two lines
    command: |
      echo one
      echo two
  semi: {command: "echo one;"}
  chain: {command: "echo one; echo two &&"}
  condition: {command: "if true; then echo one; fi"}
  comment: {command: "echo one # note"}
  heredoc:
    command: |
      /bin/cat <<EOF
      one
      EOF
  assignment: {command: "echo one; X=1"}
  last: {command: "printf '<%s>'\n"}
  lines: {command: "echo one &&\n  printf '<%s>'\n"}
  list: {command: [printf, "<%s>"]}
  placed: {command: "if true; then printf '<%s>' \"$@\"; fi"}
  second: {command: "echo $0 $2 $#"}
  awk: {command: "printf '<%s>' '$1'"}
  steps: {commands: [echo one, echo two]}
  chosen:
    commands:
      - echo one
      - printf '<%s>' "$@"
      - [echo, two]
      - {command: echo "$2", if: test -n "$2"}
      - task: list
      - parallel: [printf 'p%s' "$1"]
    finally:
      - echo "last $1"
  single:
    deps: [block]
    command: printf '<%s>'
  via: {commands: [{task: last}]}
  via-condition: {commands: [{task: condition}]}
  each: {commands: [{command: "echo $ITEM", for: [a, b]}]}
  group: {deps: [block]}
  service: {compose: {service: server}}
  hidden: {command: echo hidden, internal: true}
  lint: {command: echo lint}
  lint-client: {command: echo client}
  start: {command: echo start, requires: [{name: CHANNEL, values: [a, b]}]}
environments:
  dev: {}
`

func TestTaskArgumentsArriveAsTheyAre(t *testing.T) {
	const hostile = "a b;echo RAN $(echo RAN) `echo RAN` 'q' \"d\" | & \\ *"

	want := "<" + hostile + "><><date>"

	for task, before := range map[string]string{
		"last": "", "lines": "one\n", "list": "", "placed": "", "single": "one\ntwo\n", "via": "",
		"awk": "<$1>",
	} {
		out := runTasks(t, argumentTasks, "task", "run", task, hostile, "", "date")

		if out.err != nil || out.stdout != before+want {
			t.Errorf("%s: error %v, stdout %q", task, out.err, out.stdout)
		}
	}

	for _, test := range []struct{ task, want string }{
		{"second", "second y 2\n"},
		{"each", "a x y\nb x y\n"},
		{"chosen", "one\n<x><y>two\ny\n<>printf | px\nlast x\n"},
	} {
		if out := runTasks(t, argumentTasks, test.task, "x", "y"); out.err != nil ||
			out.stdout != test.want {
			t.Errorf("%s: error %v, stdout %q", test.task, out.err, out.stdout)
		}
	}
}

// An argument that has no place never runs as a command and is never
// lost: the task fails before anything runs, also with --plan.
func TestTaskArgumentsWithoutAPlaceAreRefused(t *testing.T) {
	const write = `write "$@" in the command where the arguments belong`

	for task, want := range map[string]string{
		"block":         `task "block" cannot take arguments: its command has several lines; ` + write,
		"semi":          "its command ends in ';'; " + write,
		"chain":         "its command ends in '&&'",
		"condition":     "its command ends in 'fi'",
		"comment":       "its command ends in a comment",
		"heredoc":       "its command has a here-document",
		"assignment":    "its command ends in an assignment",
		"steps":         `it has several steps, and none of them says where the arguments go; write "$@"`,
		"via-condition": `task "condition" cannot take arguments: its command ends in 'fi'`,
		"group":         "it only runs other tasks; give it a command",
	} {
		for _, plan := range []bool{false, true} {
			args := []string{"task", "run", task, "date"}

			if plan {
				args = []string{"task", "run", "--plan", task, "date"}
			}

			out := runTasks(t, argumentTasks, args...)

			if out.err == nil || out.stdout != "" || !strings.Contains(out.err.Error(), want) ||
				strings.Contains(out.err.Error(), ", step 1") {
				t.Errorf("%v: error %v, stdout %q", args, out.err, out.stdout)
			}
		}
	}

	// Without arguments they run as they are.
	for task, want := range map[string]string{
		"block": "one\ntwo\n", "semi": "one\n", "condition": "one\n", "comment": "one\n",
		"heredoc": "one\n", "assignment": "one\n", "steps": "one\ntwo\n", "group": "one\ntwo\n",
	} {
		if out := runTasks(t, argumentTasks, task); out.err != nil || out.stdout != want {
			t.Errorf("%s: error %v, stdout %q", task, out.err, out.stdout)
		}
	}
}

func TestTaskHelp(t *testing.T) {
	tests := []struct {
		args string
		want []string
	}{
		{"block -h", []string{
			"Usage: taito-go block\n\nPrints two lines\n\nRuns\n  echo one\n  echo two\n",
			"None: its command has several lines.\n  To take them, write \"$@\" in the command",
			"  taito-go block:ENV  ", "in an environment: dev\n",
			"  taito-go task run --env ENV block  ",
		}},
		{"block:dev --help", []string{"Usage: taito-go block\n"}},
		{"--env dev block --help", []string{"Usage: taito-go block\n"}},
		{"task run block -h", []string{"Usage: taito-go block\n"}},
		{"task run --env dev block --help", []string{"Usage: taito-go block\n"}},
		{"task run:dev block -h", []string{"Usage: taito-go block\n"}},
		{"lint:client:dev -h", []string{
			"Usage: taito-go lint-client [ARG ...]\n", "  taito-go lint:client[:ENV]  ",
		}},
		{"lint:server:dev -h", []string{
			"Usage: taito-go lint [ARG ...]\n", "They are added to the end of the command.",
			"with TARGET as the first argument, or the task lint-TARGET",
			"  taito-go task run -- lint -h  ",
		}},
		{"chosen -h", []string{
			"  1. echo one\n", "  4. echo \"$2\"  (if test -n \"$2\")\n  5. the task list\n" +
				"  6. at the same time:\n     - printf 'p%s' \"$1\"\n  finally: echo \"last $1\"\n",
			"Each step that references them",
		}},
		{"via -h", []string{"  the task last\n", "They go to the task last."}},
		{"service -h", []string{
			"Usage: taito-go service [ARG ...]\n", "the command of the Compose service server",
			"They go to the Compose service server, in place of its command.",
		}},
		{"placed -h", []string{`The command says where they go, with "$@" or $1.`}},
		// A task with the name of a command, and a required value that is
		// not set.
		{"task run start -h", []string{
			"Usage: taito-go task run start [ARG ...]\n", "\nRequires\n  CHANNEL=a|b\n",
		}},
		{"task run --help", []string{"Usage: taito-go task run NAME [ARG ...]\n"}},
		{"task run -h", []string{"Usage: taito-go task run NAME [ARG ...]\n"}},
	}

	for _, test := range tests {
		out := runTasks(t, argumentTasks, strings.Fields(test.args)...)

		if out.err != nil {
			t.Errorf("%s: %v", test.args, out.err)
		}

		for _, want := range test.want {
			if !strings.Contains(out.stdout, want) {
				t.Errorf("%s lacks %q:\n%s", test.args, want, out.stdout)
			}
		}
	}

	// The task gets -h with other arguments, and after --.
	for args, want := range map[string]string{
		"last -h HOST": "<-h><HOST>", "last HOST -h": "<HOST><-h>", "last -- -h": "<--><-h>",
		"task run -- last -h": "<-h>", "task run last -- --help": "<--><--help>",
	} {
		out := runTasks(t, argumentTasks, strings.Fields(args)...)

		if out.err != nil || out.stdout != want {
			t.Errorf("%s: error %v, stdout %q", args, out.err, out.stdout)
		}
	}

	for args, want := range map[string]string{
		"task run missing -h": "is not defined", "task run hidden -h": "is internal",
	} {
		out := runTasks(t, argumentTasks, strings.Fields(args)...)

		if out.err == nil || !strings.Contains(out.err.Error(), want) {
			t.Errorf("%s: error %v", args, out.err)
		}
	}
}

// Help changes nothing, so an agent may read it where it may not run the
// task.
func TestTaskHelpForAnAgent(t *testing.T) {
	t.Setenv("TAITO_AGENT", "1")

	for args, allowed := range map[string]bool{"lint:dev -h": true, "lint:dev": false} {
		if out := runTasks(t, argumentTasks, strings.Fields(args)...); (out.err == nil) != allowed {
			t.Errorf("%s: error %v", args, out.err)
		}
	}
}
