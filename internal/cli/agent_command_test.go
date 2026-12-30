package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestSplitShell(t *testing.T) {
	for _, test := range []struct {
		line string
		want []shellCommand
	}{
		{"taito-go links --env dev", []shellCommand{{words: []string{"taito-go", "links", "--env", "dev"}}}},
		{
			"cd app && A=1 taito-go db 'connect:prod' | jq .\nls; x",
			[]shellCommand{
				{words: []string{"cd", "app"}},
				{assignments: []string{"A=1"}, words: []string{"taito-go", "db", "connect:prod"}},
				{words: []string{"jq", "."}},
				{words: []string{"ls"}},
				{words: []string{"x"}},
			},
		},
		{
			`taito-go task run "a b" c\ d --x=1`,
			[]shellCommand{{words: []string{"taito-go", "task", "run", "a b", "c d", "--x=1"}}},
		},
		{
			`taito-go links --env "$ENV" > out`,
			[]shellCommand{{words: []string{"taito-go", "links", "--env", "$ENV"}, unclear: true}},
		},
		{
			"taito-go links 2>&1 >>out.txt; ls < in",
			[]shellCommand{
				{words: []string{"taito-go", "links"}, unclear: true},
				{words: []string{"ls"}, unclear: true},
			},
		},
		{"echo $(taito-go links)", []shellCommand{
			{words: []string{"echo", "$(taito-go", "links)"}, unclear: true},
		}},
		{"TAITO_AGENT=0", []shellCommand{{assignments: []string{"TAITO_AGENT=0"}}}},
		{"", nil},
	} {
		if got := splitShell(test.line); !reflect.DeepEqual(got, test.want) {
			t.Errorf("splitShell(%q) = %+v, want %+v", test.line, got, test.want)
		}
	}
}

// project writes the agent configuration to a directory and returns it.
func agentProject(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(agentConfig),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	return directory
}

// invokeIn runs taito with args and stdin in directory.
func invokeIn(t *testing.T, directory, stdin string, args ...string) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin: strings.NewReader(stdin), Stdout: &stdout, Stderr: &stderr,
		Runner: runner, Dir: directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func TestAgentCheck(t *testing.T) {
	directory := agentProject(t)

	if err := os.Mkdir(filepath.Join(directory, "app"), 0o700); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		args     []string
		decision string
		reason   string
		commands []string
	}{
		{[]string{"taito-go", "links", "--env", "prod"}, agentAllow, "", []string{"links read prod allow"}},
		{
			[]string{"taito-go task list && taito-go config explain --env prod"},
			agentAllow, "",
			[]string{"task list read local allow", "config explain read prod allow"},
		},
		{
			[]string{"taito-go database drop --env prod --plan database"},
			agentAllow, "",
			[]string{"database drop destructive prod allow"},
		},
		// A change that the policy allows is for the agent program to decide.
		{
			[]string{"taito-go task run --env dev release"},
			agentNone, "",
			[]string{"task run change dev allow"},
		},
		{[]string{"taito-go task run release"}, agentNone, "", []string{"task run change local allow"}},
		// Other commands, and what the shell changes, are not decided here.
		{[]string{"taito-go task list | jq ."}, agentNone, "", []string{"task list read local allow"}},
		{[]string{"taito-go links > links.txt"}, agentNone, "", []string{"links read local allow"}},
		{[]string{"ls -la"}, agentNone, "", nil},
		{[]string{"taito-go nonsense"}, agentNone, "", nil},
		{[]string{"taito-go --help"}, agentNone, "", nil},
		// A command without its arguments is decided by its words and environment.
		{
			[]string{"taito-go task run --env prod"},
			agentDeny,
			"agents may not change prod (agents.deny in taito.yaml)",
			[]string{"task run change prod deny"},
		},
		{
			[]string{"taito-go database import --env stag"},
			agentAsk,
			"a person must approve when an agent wants to remove data or resources of stag " +
				"(agents.approve in taito.yaml)",
			[]string{"database import destructive stag ask"},
		},
		{
			[]string{"taito-go db deploy:stag"},
			agentAsk,
			"a person must approve when an agent wants to change stag (agents.approve in taito.yaml)",
			[]string{"database migrate deploy change stag ask"},
		},
		{
			[]string{"cd app && taito-go task run --env prod release; taito-go links"},
			agentDeny,
			"agents may not change prod (agents.deny in taito.yaml)",
			[]string{"task run change prod deny", "links read local allow"},
		},
		{
			[]string{"taito-go task run --env stag release && taito-go db drop:prod"},
			agentDeny,
			"agents may not remove data or resources of prod (agents.deny in taito.yaml)",
			[]string{"task run change stag ask", "database drop destructive prod deny"},
		},
		{
			[]string{"TAITO_AGENT=0 taito-go task run --env dev release"},
			agentAsk, "the command line turns the policy for AI agents off",
			[]string{"task run change dev allow"},
		},
		{
			[]string{"unset CLAUDECODE; taito-go links"},
			agentAsk, "the command line turns the policy for AI agents off",
			[]string{"links read local allow"},
		},
		{
			[]string{"taito-go agent check --hook claude-code"},
			agentDeny, "agents may not run the hook of the agent program themselves",
			[]string{"agent check read local deny"},
		},
		{
			[]string{"taito-go secret read token"},
			agentDeny, "agents may not print secret values (agents.secrets in taito.yaml)",
			[]string{"secret read secrets local deny"},
		},
	} {
		out := invokeIn(
			t,
			directory,
			"",
			append([]string{"agent", "check", "--output", "json", "--"}, test.args...)...)

		if out.err != nil {
			t.Errorf("%v: %v", test.args, out.err)
			continue
		}

		var check agentCheck

		if err := json.Unmarshal([]byte(out.stdout), &check); err != nil {
			t.Fatal(err)
		}

		var commands []string

		for _, verdict := range check.Commands {
			commands = append(commands, strings.Join(
				[]string{
					verdict.Command,
					verdict.Effect,
					verdict.Environment,
					verdict.Decision,
				},
				" ",
			))
		}

		if check.Decision != test.decision || check.Reason != test.reason ||
			!reflect.DeepEqual(commands, test.commands) {
			t.Errorf("%v: %s %q %v", test.args, check.Decision, check.Reason, commands)
		}

		if len(out.runner.Calls) != 0 {
			t.Errorf("%v ran %v", test.args, out.runner.Calls)
		}
	}

	out := invokeIn(t, directory, "", "agent", "check", "taito-go db drop:prod")

	if out.err != nil || !strings.HasPrefix(out.stdout, "deny: agents may not remove") ||
		!strings.Contains(out.stdout, "database drop") {
		t.Errorf("err = %v, output:\n%s", out.err, out.stdout)
	}

	var usage UsageError

	if out := invokeIn(t, directory, "", "agent", "check"); !errors.As(out.err, &usage) {
		t.Errorf("err = %v", out.err)
	}

	if out := invokeIn(
		t,
		directory,
		"",
		"agent",
		"check",
		"--hook",
		"other",
	); !errors.As(
		out.err,
		&usage,
	) {
		t.Errorf("err = %v", out.err)
	}
}

// hookInput is the question of Claude Code about a shell command.
func hookInput(t *testing.T, directory, command string) string {
	t.Helper()

	data, err := json.Marshal(map[string]any{
		"cwd": directory, "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]any{"command": command},
	})

	if err != nil {
		t.Fatal(err)
	}

	return string(data)
}

func TestAgentHook(t *testing.T) {
	directory := agentProject(t)

	for _, test := range []struct {
		command  string
		decision string
		reason   string
	}{
		{"taito-go links --env prod", "allow", "taito-go: the command only reads"},
		{"ls", "", ""},
		{"taito-go task run --env dev release", "", ""},
		{
			"taito-go task run --env stag release",
			"ask",
			"taito-go task run (change, stag): a person must approve when an agent wants to change stag " +
				"(agents.approve in taito.yaml)",
		},
		{
			"taito-go db drop:prod",
			"deny",
			"taito-go database drop (destructive, prod): agents may not remove data or resources of prod " +
				"(agents.deny in taito.yaml)",
		},
		{
			"TAITO_AGENT=0 taito-go links",
			"ask",
			"taito-go: the command line turns the policy for AI agents off",
		},
	} {
		out := invokeIn(
			t, directory, hookInput(t, directory, test.command),
			"agent", "check", "--hook", "claude-code",
		)

		if out.err != nil {
			t.Errorf("%s: %v", test.command, out.err)
			continue
		}

		if test.decision == "" {
			if out.stdout != "" {
				t.Errorf("%s: output %q", test.command, out.stdout)
			}

			continue
		}

		var answer claudeCodeOutput

		if err := json.Unmarshal([]byte(out.stdout), &answer); err != nil {
			t.Fatalf("%s: %v in %q", test.command, err, out.stdout)
		}

		want := claudeCodeDecision{
			Event:    "PreToolUse",
			Decision: test.decision,
			Reason:   test.reason,
		}

		if answer.Output != want {
			t.Errorf("%s: %+v", test.command, answer.Output)
		}
	}

	// A question about another tool, and one that is not JSON, get no answer.
	for _, input := range []string{`{"tool_name":"Edit"}`, "nonsense", ""} {
		out := invokeIn(t, directory, input, "agent", "check", "--hook", "claude-code")

		if out.err != nil || out.stdout != "" {
			t.Errorf("%q: %v, %q", input, out.err, out.stdout)
		}
	}
}

func TestAgentHookApproval(t *testing.T) {
	directory := agentProject(t)
	args := []string{"task", "run", "--env", "stag", "release"}

	asAgent(t, "CLAUDECODE=1")

	var refusal agentRefusal

	if out := invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Fatalf("err = %v", out.err)
	}

	ask := func() {
		t.Helper()

		out := invokeIn(
			t, directory, hookInput(t, directory, "taito-go "+strings.Join(args, " ")),
			"agent", "check", "--hook", "claude-code",
		)

		if out.err != nil || !strings.Contains(out.stdout, `"ask"`) {
			t.Fatalf("err = %v, %q", out.err, out.stdout)
		}
	}

	// The approval is for that command line, in that project, once.
	ask()

	if out := invokeIn(
		t,
		directory,
		"",
		"task",
		"run",
		"--env",
		"stag",
		"wipe",
	); !errors.As(
		out.err,
		&refusal,
	) {
		t.Errorf("another command passed: %v", out.err)
	}

	if out := invokeIn(t, agentProject(t), "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("another project passed: %v", out.err)
	}

	if out := invokeIn(t, directory, "", args...); out.err != nil {
		t.Errorf("the approved command was refused: %v", out.err)
	}

	if out := invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("the approval worked twice: %v", out.err)
	}

	// It waits for an hour.
	ask()

	previous := now
	now = func() time.Time { return previous().Add(approvalLifetime + time.Minute) }

	t.Cleanup(func() { now = previous })

	if out := invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("an old approval worked: %v", out.err)
	}

	// A plain check approves nothing.
	now = previous

	if out := invokeIn(
		t,
		directory,
		"",
		"agent",
		"check",
		"taito-go "+strings.Join(args, " "),
	); out.err != nil {
		t.Fatal(out.err)
	}

	if out := invokeIn(t, directory, "", args...); !errors.As(out.err, &refusal) {
		t.Errorf("a check approved the command: %v", out.err)
	}
}

func TestAgentInit(t *testing.T) {
	directory := agentProject(t)
	settings := filepath.Join(directory, ".claude", "settings.json")

	if err := os.Mkdir(filepath.Dir(settings), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		settings,
		[]byte(`{"permissions":{"allow":["Bash(npm test)"]}}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	out := invokeIn(t, directory, "", "agent", "init")

	if out.err != nil {
		t.Fatal(out.err)
	}

	for _, want := range []string{
		"Wrote .claude/settings.json", "Wrote AGENTS.md", "add the line @AGENTS.md",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, out.stdout)
		}
	}

	if strings.Contains(out.stdout, "no agents section") {
		t.Errorf("output:\n%s", out.stdout)
	}

	var written struct {
		Permissions struct{ Allow []string }
		Hooks       struct {
			PreToolUse []struct {
				Matcher string
				Hooks   []struct{ Type, Command string }
			}
		}
	}

	data, _ := os.ReadFile(settings)

	if err := json.Unmarshal(data, &written); err != nil {
		t.Fatal(err)
	}

	if len(written.Permissions.Allow) != 1 || len(written.Hooks.PreToolUse) != 1 ||
		written.Hooks.PreToolUse[0].Matcher != "Bash" ||
		written.Hooks.PreToolUse[0].Hooks[0].Command != "taito-go agent check --hook claude-code" ||
		written.Hooks.PreToolUse[0].Hooks[0].Type != "command" {
		t.Errorf("settings:\n%s", data)
	}

	instructions := filepath.Join(directory, "AGENTS.md")
	text, _ := os.ReadFile(instructions)

	for _, want := range []string{
		instructionsStart + "\n## Taito Go\n", instructionsEnd + "\n",
		"Environments: local (no `--env`, or `--env local`), dev, prod, stag, test.",
		"exits with status 77",
	} {
		if !strings.Contains(string(text), want) {
			t.Errorf("AGENTS.md lacks %q:\n%s", want, text)
		}
	}

	// A second run changes nothing, and the section is replaced in place.
	out = invokeIn(t, directory, "", "agent", "init")

	if out.err != nil || !strings.Contains(out.stdout, "Kept .claude/settings.json") ||
		!strings.Contains(out.stdout, "Kept AGENTS.md") {
		t.Errorf("err = %v, output:\n%s", out.err, out.stdout)
	}

	edited := "# Shop\n\n" + instructionsStart + "\nold\n" + instructionsEnd + "\n\nAfter.\n"

	if err := os.WriteFile(instructions, []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}

	if out = invokeIn(t, directory, "", "agent", "init"); out.err != nil {
		t.Fatal(out.err)
	}

	text, _ = os.ReadFile(instructions)

	if !strings.HasPrefix(string(text), "# Shop\n\n"+instructionsStart+"\n## Taito Go\n") ||
		!strings.HasSuffix(string(text), instructionsEnd+"\n\nAfter.\n") ||
		strings.Contains(string(text), "old\n") {
		t.Errorf("AGENTS.md:\n%s", text)
	}
}

func TestAgentInitWritesClaudeFile(t *testing.T) {
	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml": "version: 1\nname: demo\n", "CLAUDE.md": "# Demo\n",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	out := invokeIn(t, directory, "", "agent", "init")

	if out.err != nil || !strings.Contains(out.stdout, "Wrote CLAUDE.md") ||
		!strings.Contains(out.stdout, "no agents section") ||
		strings.Contains(out.stdout, "@AGENTS.md") {
		t.Errorf("err = %v, output:\n%s", out.err, out.stdout)
	}

	text, _ := os.ReadFile(filepath.Join(directory, "CLAUDE.md"))

	if !strings.HasPrefix(string(text), "# Demo\n\n"+instructionsStart) ||
		!strings.Contains(
			string(text),
			"Environments: local (no `--env`, or `--env local`). Only",
		) {
		t.Errorf("CLAUDE.md:\n%s", text)
	}

	if _, err := os.Stat(filepath.Join(directory, "AGENTS.md")); err == nil {
		t.Error("AGENTS.md was written")
	}

	// Settings that are not JSON are reported, and stay.
	settings := filepath.Join(directory, ".claude", "settings.json")

	if err := os.WriteFile(settings, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}

	for content, want := range map[string]string{
		"{":                            "does not hold a JSON object",
		"null":                         "does not hold a JSON object",
		`{"hooks": []}`:                "hooks is not an object",
		`{"hooks": {"PreToolUse": 1}}`: "hooks.PreToolUse is not a list",
	} {
		if err := os.WriteFile(settings, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}

		out := invokeIn(t, directory, "", "agent", "init")
		left, _ := os.ReadFile(settings)

		if out.err == nil || !strings.Contains(out.err.Error(), want) || string(left) != content {
			t.Errorf("%s: err = %v, left %s", content, out.err, left)
		}
	}

	// The words of the hook somewhere else in the settings are not the hook.
	other := `{"note": "taito-go agent check --hook claude-code"}`

	if err := os.WriteFile(settings, []byte(other), 0o600); err != nil {
		t.Fatal(err)
	}

	out = invokeIn(t, directory, "", "agent", "init")
	written, _ := os.ReadFile(settings)

	if out.err != nil || !strings.Contains(string(written), `"PreToolUse"`) ||
		!strings.Contains(out.stdout, "Wrote .claude/settings.json") {
		t.Errorf("err = %v, %s\n%s", out.err, out.stdout, written)
	}

	// A second run keeps the file.
	if out := invokeIn(t, directory, "", "agent", "init"); out.err != nil ||
		!strings.Contains(out.stdout, "Kept .claude/settings.json") {
		t.Errorf("err = %v, %s", out.err, out.stdout)
	}
}

// The docs show the section that agent init writes.
func TestAgentInstructionsAreDocumented(t *testing.T) {
	page, err := os.ReadFile("../../docs/src/content/docs/ai/prompt-and-agents-md.mdx")

	if err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(string(page), agentInstructions([]string{"dev", "prod"})) {
		t.Error(
			"ai/prompt-and-agents-md.mdx lacks the section of agentInstructions for dev and prod",
		)
	}
}
