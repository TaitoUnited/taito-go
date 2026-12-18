package cli

import (
	"errors"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"
)

// asPerson makes the commands of the test those of a person at a terminal,
// and returns the function that makes them those of an agent again.
func asPerson(t *testing.T) func() {
	t.Helper()

	agent := environ
	terminal := stdinIsTerminal

	environ = func() []string { return nil }
	stdinIsTerminal = func(io.Reader) bool { return true }

	return func() { environ, stdinIsTerminal = agent, terminal }
}

func TestPlanlessArgs(t *testing.T) {
	for _, test := range []struct {
		args      string
		forwarded int
		want      string
	}{
		{"task run --plan --env stag x", 1, "task run --env stag x"},
		{"-n --output json deploy --env dev app", 0, "deploy --env dev app"},
		{"deploy --output=json -o json --env dev app", 0, "deploy --env dev app"},
		{"task run x -- --plan", 3, "task run x -- --plan"},
		// What goes to the task is not an option of Taito.
		{"task run --plan x --output other -n", 4, "task run x --output other -n"},
	} {
		got := strings.Join(planlessArgs(strings.Fields(test.args), test.forwarded), " ")

		if got != test.want {
			t.Errorf("planlessArgs(%q) = %q", test.args, got)
		}
	}
}

func TestPlanApproval(t *testing.T) {
	directory := agentProject(t)
	args := []string{"task", "run", "--env", "stag", "release"}

	asAgent(t, "CLAUDECODE=1")

	// The refusal names the plan.
	var refusal agentRefusal

	out := invokeIn(t, directory, "", args...)

	if !errors.As(out.err, &refusal) || refusal.kind != errorApproval {
		t.Fatalf("err = %v", out.err)
	}

	match := regexp.MustCompile(`approve ([0-9a-f]{8})' in their own terminal`).
		FindStringSubmatch(refusal.hint)

	if match == nil {
		t.Fatalf("hint = %q", refusal.hint)
	}

	id := match[1]

	// So does the plan of the command, on stderr.
	out = invokeIn(t, directory, "", "task", "run", "--plan", "--env", "stag", "release")

	if out.err != nil ||
		!strings.Contains(out.stderr, "Plan "+id+" needs the approval of a person") ||
		!strings.Contains(out.stdout, "echo release") {
		t.Errorf("err = %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}

	// A plan in an allowed environment needs none.
	out = invokeIn(t, directory, "", "task", "run", "--plan", "--env", "dev", "release")

	if out.err != nil || strings.Contains(out.stderr, "approval") {
		t.Errorf("err = %v\n%s", out.err, out.stderr)
	}

	// An agent cannot approve.
	out = invokeIn(t, directory, "y\n", "approve", id)

	if !errors.As(out.err, &refusal) || refusal.kind != errorDenied {
		t.Errorf("an agent approved: %v", out.err)
	}

	agentAgain := asPerson(t)

	// A person sees the plan, and may decline.
	out = invokeIn(t, directory, "n\n", "approve", id)

	if !errors.Is(out.err, errCancelled) {
		t.Errorf("err = %v", out.err)
	}

	for _, want := range []string{directory, "taito-go task run --env stag release", "echo release"} {
		if !strings.Contains(out.stderr, want) {
			t.Errorf("approve does not show %q:\n%s", want, out.stderr)
		}
	}

	out = invokeIn(t, directory, "", "approve")

	if out.err != nil || !strings.Contains(out.stdout, id) ||
		!strings.Contains(out.stdout, "waits") {
		t.Errorf("err = %v\n%s", out.err, out.stdout)
	}

	out = invokeIn(t, directory, "y\n", "approve", id)

	if out.err != nil || !strings.Contains(out.stdout, "Approved plan "+id) {
		t.Fatalf("err = %v\n%s", out.err, out.stdout)
	}

	if out = invokeIn(t, directory, "", "approve"); !strings.Contains(out.stdout, "approved") {
		t.Errorf("list:\n%s", out.stdout)
	}

	if out = invokeIn(t, directory, "", "approve", "0000000f"); out.err == nil ||
		!strings.Contains(out.err.Error(), "no plan 0000000f waits") {
		t.Errorf("err = %v", out.err)
	}

	agentAgain()

	// The approval is for that plan: another command still needs its own.
	if out = invokeIn(t, directory, "", "task", "run", "--env", "stag", "wipe"); !errors.As(
		out.err, &refusal,
	) {
		t.Errorf("another command passed: %v", out.err)
	}

	// The agent runs the command once.
	if out = invokeIn(t, directory, "", args...); out.err != nil {
		t.Fatalf("the approved command was refused: %v", out.err)
	}

	if out = invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("the approval worked twice: %v", out.err)
	}
}

func TestPlanApprovalExpires(t *testing.T) {
	directory := agentProject(t)
	args := []string{"task", "run", "--env", "stag", "release"}

	asAgent(t, "CLAUDECODE=1")

	out := invokeIn(t, directory, "", args...)

	var refusal agentRefusal

	if !errors.As(out.err, &refusal) {
		t.Fatal(out.err)
	}

	id := regexp.MustCompile(`approve ([0-9a-f]{8})`).FindStringSubmatch(refusal.hint)[1]
	agentAgain := asPerson(t)

	if out = invokeIn(t, directory, "y\n", "approve", id); out.err != nil {
		t.Fatal(out.err)
	}

	agentAgain()

	previous := now

	t.Cleanup(func() { now = previous })

	now = func() time.Time { return previous().Add(planApprovedLifetime + time.Minute) }

	if out = invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("an old approval worked: %v", out.err)
	}

	// The plan waits for the person again, and is gone after a day.
	now = previous

	if out = invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("the old approval came back: %v", out.err)
	}

	now = func() time.Time { return previous().Add(planPendingLifetime + time.Minute) }

	if _, found := readPlan(id); found {
		t.Error("an old plan still waits")
	}
}

func TestPlanApprovalNeedsATerminal(t *testing.T) {
	directory := agentProject(t)

	asAgent(t, "CLAUDECODE=1")

	out := invokeIn(t, directory, "", "task", "run", "--env", "stag", "release")

	var refusal agentRefusal

	if !errors.As(out.err, &refusal) {
		t.Fatal(out.err)
	}

	id := regexp.MustCompile(`approve ([0-9a-f]{8})`).FindStringSubmatch(refusal.hint)[1]

	asAgent(t)

	var usage UsageError

	if out = invokeIn(t, directory, "y\n", "approve", id); !errors.As(out.err, &usage) {
		t.Errorf("err = %v", out.err)
	}

	// The hook keeps an agent from approving.
	out = invokeIn(t, directory, "", "agent", "check", "taito-go approve "+id)

	if out.err != nil || !strings.HasPrefix(out.stdout, "deny: agents may not approve a plan") {
		t.Errorf("err = %v\n%s", out.err, out.stdout)
	}
}
