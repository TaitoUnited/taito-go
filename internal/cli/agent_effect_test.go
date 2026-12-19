package cli

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// effectConfig is a project whose commands do more than their names say.
const effectConfig = `version: 1
name: demo
agents:
  allow: [dev]
  deny: [prod]
compose: {}
databases:
  database:
    dialect: postgres
    host: db.example.com
    name: demo
    user: demo
    passwordEnv: PGPASSWORD
    migrate:
      status: wipe
  near:
    dialect: postgres
    host: 127.0.0.1
    name: near
    user: demo
    passwordEnv: PGPASSWORD
deployments:
  terraform:
    infra: {directory: infra}
  workflows:
    look:
      - terraform: infra
        action: output
    teardown:
      - compose: down
    tasks:
      - task: wipe
  lifecycle:
    info: teardown
    output: look
    apply: tasks
tasks:
  wipe:
    command: echo wipe
    effect: destructive
  check:
    effect: read
    deps: [quiet]
    commands:
      - task: wipe
  quiet:
    command: echo quiet
environments:
  dev:
    compose: {host: "ssh://deploy@example.com"}
  prod:
    compose: {host: "ssh://deploy@example.com"}
`

// The effect of a command is that of what it runs: the workflow of an
// environment command, the options of the command and the tasks of a task.
func TestAgentEffectIsThatOfWhatRuns(t *testing.T) {
	asAgent(t, "CLAUDECODE=1")

	for _, test := range []struct {
		args []string
		kind string
	}{
		// A workflow that only reads is read, also for a denied environment.
		{[]string{"environment", "output", "--env", "prod"}, ""},
		// The info workflow of this project tears the stack down.
		{[]string{"environment", "info", "--env", "prod", "--yes"}, errorDenied},
		{[]string{"environment", "info", "--env", "dev", "--yes"}, errorApproval},
		{[]string{"environment", "apply", "--env", "dev", "--yes"}, errorApproval},
		{[]string{"deploy", "--env", "dev", "teardown"}, errorApproval},
		// Options that remove.
		{[]string{"database", "users", "--env", "dev", "--drop", "--yes", "database"}, errorApproval},
		{[]string{"database", "users", "--env", "dev", "--yes", "database"}, ""},
		{[]string{"database", "import", "--env", "dev", "--yes", "database", "dump.sql"}, errorApproval},
		{[]string{"compose", "start", "--env", "dev", "--clean"}, errorApproval},
		{[]string{"compose", "recreate", "--env", "dev", "--yes", "web"}, errorApproval},
		// The task that runs the migrations, and the tasks of a task.
		{[]string{"database", "migrate", "status", "--env", "prod", "database"}, errorDenied},
		{[]string{"task", "run", "--env", "prod", "check"}, errorDenied},
		{[]string{"task", "run", "--env", "dev", "check"}, errorApproval},
		{[]string{"task", "run", "--env", "dev", "quiet"}, ""},
		// Without --env the database is still on another computer.
		{[]string{"database", "drop", "--yes", "database"}, errorApproval},
		{[]string{"database", "drop", "--yes", "near"}, ""},
	} {
		out := invoke(t, effectConfig, test.args...)

		var refusal agentRefusal

		switch refused := errors.As(out.err, &refusal); {
		case test.kind == "" && refused:
			t.Errorf("%v was refused: %v", test.args, out.err)
		case test.kind != "" && (!refused || refusal.kind != test.kind):
			t.Errorf("%v: err = %v, want %s", test.args, out.err, test.kind)
		case test.kind != "" && len(out.runner.Calls) != 0:
			t.Errorf("%v ran %v", test.args, out.runner.Calls)
		}
	}
}

// The policy is that of the configuration that runs, with its variables.
func TestAgentPolicyIsResolved(t *testing.T) {
	asAgent(t, "CLAUDECODE=1")

	config := strings.Replace(agentConfig, "deny: [prod]", `deny: ["${env.name}"]`, 1)
	config = strings.Replace(config, `allow: [dev, "pr-*"]`, "allow: [dev, prod]", 1)

	var refusal agentRefusal

	out := invoke(t, config, "task", "run", "--env", "prod", "release")

	if !errors.As(out.err, &refusal) || refusal.kind != errorDenied {
		t.Errorf("err = %v", out.err)
	}
}

// The hook never allows a line that it has not understood, and reads the
// commands that a wrapper or a shell runs.
func TestAgentCheckOfUnclearLines(t *testing.T) {
	directory := agentProject(t)

	for line, want := range map[string]string{
		"taito-go links; X=$(touch x)":                            agentNone,
		"X=1 taito-go links":                                      agentNone,
		"/tmp/other/taito-go links":                               agentNone,
		"taito-go links 2>&1":                                     agentNone,
		"env taito-go links":                                      agentNone,
		"env FOO=1 taito-go task run --env prod release":          agentDeny,
		"sh -c 'taito-go task run --env prod release'":            agentDeny,
		`bash -lc "cd . && taito-go task run --env stag release"`: agentAsk,
		"sudo taito-go db drop:prod":                              agentDeny,
		"taito-go task run --env prod release > out.txt":          agentDeny,
	} {
		out := invokeIn(t, directory, "", "agent", "check", "--output", "json", line)

		var check agentCheck

		if err := json.Unmarshal([]byte(out.stdout), &check); err != nil {
			t.Fatalf("%s: %v, %v", line, err, out.err)
		}

		if check.Decision != want {
			t.Errorf("%s: %s, want %s", line, check.Decision, want)
		}
	}
}

// The question of Claude Code about a line that is refused approves
// nothing of the line.
func TestAgentHookApprovesNothingOfARefusedLine(t *testing.T) {
	directory := agentProject(t)
	args := []string{"task", "run", "--env", "stag", "release"}

	asAgent(t, "CLAUDECODE=1")

	out := invokeIn(
		t, directory,
		hookInput(t, directory, "taito-go "+strings.Join(args, " ")+" && taito-go db drop:prod"),
		"agent", "check", "--hook", "claude-code",
	)

	if out.err != nil || !strings.Contains(out.stdout, `"deny"`) {
		t.Fatalf("err = %v, %q", out.err, out.stdout)
	}

	var refusal agentRefusal

	if out := invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("the refused line approved a command: %v", out.err)
	}
}

// An approval is a record of this command line with the times that Taito
// gives it.
func TestApprovalRecordIsChecked(t *testing.T) {
	root := t.TempDir()
	args := []string{"deploy", "--env", "stag", "app"}
	path := filepath.Join(approvalsDirectory(), approvalKey(root, args)+".json")

	for name, record := range map[string]approval{
		"another command": {
			Root: resolvedRoot(root), Args: []string{"deploy"}, Created: now(),
			Expires: now().Add(approvalLifetime),
		},
		"a long life": {
			Root: resolvedRoot(root), Args: args, Created: now(),
			Expires: now().Add(24 * approvalLifetime),
		},
		"from the future": {
			Root: resolvedRoot(root), Args: args, Created: now().Add(approvalLifetime),
			Expires: now().Add(2 * approvalLifetime),
		},
	} {
		if err := writeRecord(path, record); err != nil {
			t.Fatal(err)
		}

		if takeApproval(root, args) {
			t.Errorf("an approval of %s was taken", name)
		}
	}

	if err := expectApproval(root, args); err != nil {
		t.Fatal(err)
	}

	if !takeApproval(root, args) || takeApproval(root, args) {
		t.Error("an approval is for one run")
	}

	if entries, _ := os.ReadDir(approvalsDirectory()); len(entries) != 0 {
		for _, entry := range entries {
			if strings.Contains(entry.Name(), "claimed") || strings.HasPrefix(entry.Name(), ".") {
				t.Errorf("left %s", entry.Name())
			}
		}
	}
}

// The approval of a plan is for the command line that the person saw: not
// for the same task with other arguments, and not for the same command
// with --yes.
func TestPlanApprovalIsForTheCommandLine(t *testing.T) {
	directory := agentProject(t)
	args := []string{"task", "run", "--env", "stag", "release"}

	asAgent(t, "CLAUDECODE=1")

	planOf := func(args ...string) string {
		t.Helper()

		var refusal agentRefusal

		out := invokeIn(t, directory, "", args...)

		if !errors.As(out.err, &refusal) {
			t.Fatalf("%v: err = %v", args, out.err)
		}

		match := regexp.MustCompile(`approve ([0-9a-f]{8})'`).FindStringSubmatch(refusal.hint)

		if match == nil {
			t.Fatalf("%v: hint = %q", args, refusal.hint)
		}

		return match[1]
	}

	id := planOf(args...)
	extra := append(append([]string{}, args...), "--output", "other")

	if other := planOf(extra...); other == id {
		t.Errorf("the task with other arguments has the same plan %s", id)
	}

	agentAgain := asPerson(t)

	if out := invokeIn(t, directory, "y\n", "approve", id); out.err != nil {
		t.Fatal(out.err)
	}

	agentAgain()

	var refusal agentRefusal

	if out := invokeIn(t, directory, "", extra...); !errors.As(out.err, &refusal) {
		t.Errorf("the approval covered other arguments: %v", out.err)
	}

	if out := invokeIn(t, directory, "", args...); out.err != nil {
		t.Errorf("the approved command was refused: %v", out.err)
	}

	// A record that was written by hand under the name of a plan is none.
	forged := planRecord{
		ID: id, Root: resolvedRoot(directory), Args: args, Plan: "anything", Created: now(),
		Approved: now().Add(planApprovedLifetime),
	}

	if err := writeRecord(planPath(id), forged); err != nil {
		t.Fatal(err)
	}

	if out := invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("a record with another plan approved the command: %v", out.err)
	}
}

// A variable whose value changed gives another plan, also when the plan
// shows only its name.
func TestPlanChangesWithTheValuesOfVariables(t *testing.T) {
	config := strings.Replace(
		agentConfig,
		"databases:",
		"variables:\n  region: north\ndatabases:",
		1,
	)
	first, second := t.TempDir(), t.TempDir()

	for directory, content := range map[string]string{
		first: config, second: strings.Replace(config, "north", "south", 1),
	} {
		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(content),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}

	inputs := func(directory string) string {
		app := &App{Dir: directory, env: "stag"}

		return app.planInputs()
	}

	if a, b := inputs(first), inputs(second); a == "" || a == b {
		t.Errorf("inputs %q and %q", a, b)
	}
}

// With errors as JSON a task runs as a child, so that Taito is there to
// print the error, and an invalid configuration is reported once.
func TestJSONErrorsOfTasksAndValidate(t *testing.T) {
	replaced := false
	previous := execProcess
	execProcess = func(string, []string, []string) error {
		replaced = true

		return nil
	}

	t.Cleanup(func() { execProcess = previous })
	t.Setenv(errorsVariable, "json")

	if out := invoke(t, agentConfig, "task", "run", "lint"); out.err != nil || replaced ||
		len(out.runner.Calls) != 1 {
		t.Errorf("err = %v, replaced %v, calls %v", out.err, replaced, out.runner.Calls)
	}

	out := invoke(t, "version: 1\nname: demo\nnope: 1\n", "config", "validate", "--output", "json")

	var stderr strings.Builder

	status := writeFailure(&stderr, out.err, true, func(string) {})

	if out.err == nil || status != 1 || stderr.Len() != 0 ||
		!strings.Contains(out.stdout, `"valid":false`) {
		t.Errorf("status %d, stderr %q, stdout %s", status, stderr.String(), out.stdout)
	}

	explained := invoke(t, agentConfig, "config", "explain", "--env", "prod", "--output", "json")

	var report explanation

	if err := json.Unmarshal([]byte(explained.stdout), &report); err != nil ||
		report.Agents.Change != "deny" || report.Agents.Secrets != "deny" ||
		report.Agents.Summary == "" {
		t.Errorf("agents = %+v, %v", report.Agents, err)
	}
}

// stop:ENV of a remote environment is environment down, so the policy
// treats it as the teardown that it is.
func TestAgentEffectOfStopIsThatOfDown(t *testing.T) {
	directory := agentProject(t)

	for _, env := range []string{"dev", "stag", "prod"} {
		decisions := map[string]string{}

		for _, line := range []string{
			"taito-go environment down --env " + env,
			"taito-go down:" + env,
			"taito-go stop:" + env,
		} {
			out := invokeIn(t, directory, "", "agent", "check", "--output", "json", line)

			var check agentCheck

			if err := json.Unmarshal([]byte(out.stdout), &check); err != nil {
				t.Fatalf("%s: %v, %v", line, err, out.err)
			}

			decisions[line] = check.Decision
		}

		want := decisions["taito-go environment down --env "+env]

		for line, decision := range decisions {
			if decision != want {
				t.Errorf("%s: %s, want %s", line, decision, want)
			}
		}
	}
}
