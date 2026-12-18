package cli

import (
	"errors"
	"strings"
	"testing"
)

const agentConfig = `version: 1
name: demo
agents:
  allow: [dev, "pr-*"]
  approve: [stag]
  deny: [prod]
databases:
  database:
    dialect: postgres
    host: db.example.com
    name: demo
    user: demo
    passwordEnv: PGPASSWORD
secrets:
  token:
    file: {path: token.secret}
tasks:
  lint:
    command: echo lint
    effect: read
  release:
    command: echo release
  wipe:
    command: echo wipe
    effect: destructive
environments:
  dev: {}
  stag: {}
  prod: {}
  test: {}
  pr-*: {}
`

// asAgent makes the commands of the test run as those of an AI agent.
func asAgent(t *testing.T, variables ...string) {
	t.Helper()

	previous := environ
	environ = func() []string { return variables }

	t.Cleanup(func() { environ = previous })
}

func TestAgentDetected(t *testing.T) {
	for _, test := range []struct {
		environment []string
		agent       bool
		by          string
	}{
		{nil, false, ""},
		{[]string{"HOME=/home/me"}, false, ""},
		{[]string{"CLAUDECODE=1"}, true, "CLAUDECODE"},
		{[]string{"CLAUDECODE="}, false, ""},
		{[]string{"CODEX_SANDBOX=seatbelt"}, true, "CODEX_*"},
		{[]string{"CODEX_HOME=/home/me/.codex", "CODEX_API_KEY=x"}, false, ""},
		{[]string{"TAITO_AGENT=1"}, true, "TAITO_AGENT"},
		{[]string{"TAITO_AGENT=0", "CLAUDECODE=1"}, false, ""},
	} {
		agent, by := agentDetected(test.environment)

		if agent != test.agent || by != test.by {
			t.Errorf("agentDetected(%v) = %v, %q", test.environment, agent, by)
		}
	}
}

func TestAgentPolicy(t *testing.T) {
	asAgent(t, "CLAUDECODE=1")

	for _, test := range []struct {
		args    []string
		kind    string
		message string
	}{
		// What reads, plans or changes only this computer is free.
		{[]string{"links", "--env", "prod"}, "", ""},
		{[]string{"database", "drop", "--env", "prod", "--plan", "database"}, "", ""},
		{[]string{"database", "dump", "--env", "prod", "--plan", "database"}, "", ""},
		{[]string{"task", "run", "release"}, "", ""},
		{[]string{"task", "run", "--env", "prod", "lint"}, "", ""},
		// An allowed environment, by name and by pattern.
		{[]string{"task", "run", "--env", "dev", "release"}, "", ""},
		{[]string{"task", "run", "--env", "pr-7", "release"}, "", ""},
		{
			[]string{"task", "run", "--env", "dev", "wipe"},
			errorApproval,
			"a person must approve when an agent wants to remove data or resources of dev " +
				"(the command removes data or resources)",
		},
		{
			[]string{"task", "run", "--env", "stag", "release"},
			errorApproval,
			"a person must approve when an agent wants to change stag (agents.approve in taito.yaml)",
		},
		{
			[]string{"task", "run", "--env", "test", "release"},
			errorApproval,
			"a person must approve when an agent wants to change test " +
				"(agents.allow in taito.yaml does not name it)",
		},
		{
			[]string{"task", "run", "--env", "prod", "release"},
			errorDenied,
			"agents may not change prod (agents.deny in taito.yaml)",
		},
		{
			[]string{"database", "drop", "--env", "prod", "--yes", "database"},
			errorDenied,
			"agents may not remove data or resources of prod (agents.deny in taito.yaml)",
		},
		// A short form is the command that it expands to.
		{
			[]string{"db", "drop:prod"},
			errorDenied,
			"agents may not remove data or resources of prod (agents.deny in taito.yaml)",
		},
		{
			[]string{"secret", "read", "token"},
			errorDenied,
			"agents may not print secret values (agents.secrets in taito.yaml)",
		},
	} {
		out := invoke(t, agentConfig, test.args...)

		var refusal agentRefusal

		refused := errors.As(out.err, &refusal)

		if test.kind == "" {
			if refused {
				t.Errorf("%v was refused: %v", test.args, out.err)
			}

			continue
		}

		if !refused || refusal.kind != test.kind || refusal.message != test.message {
			t.Errorf("%v: err = %v", test.args, out.err)
		}

		if len(out.runner.Calls) != 0 {
			t.Errorf("%v ran %v", test.args, out.runner.Calls)
		}

		report := reportError(out.err).Error

		if report.Kind != test.kind || report.ExitStatus != agentExitStatus || report.Hint == "" {
			t.Errorf("%v: report = %+v", test.args, report)
		}

		if code, message := exitStatus(out.err); code != agentExitStatus ||
			!strings.HasPrefix(message, test.message+"\n") {
			t.Errorf("%v: exit %d, %q", test.args, code, message)
		}
	}
}

func TestAgentPolicyOnlyForAgents(t *testing.T) {
	asAgent(t, "TAITO_AGENT=0", "CLAUDECODE=1")

	out := invoke(t, agentConfig, "task", "run", "--env", "prod", "release")

	if out.err != nil {
		t.Error(out.err)
	}
}

func TestAgentDefaultPolicy(t *testing.T) {
	asAgent(t, "TAITO_AGENT=1")

	config := strings.Replace(
		agentConfig,
		"agents:\n  allow: [dev, \"pr-*\"]\n  approve: [stag]\n  deny: [prod]\n",
		"",
		1,
	)

	var refusal agentRefusal

	if out := invoke(t, config, "task", "run", "release"); out.err != nil {
		t.Error(out.err)
	}

	out := invoke(t, config, "task", "run", "--env", "dev", "release")

	if !errors.As(out.err, &refusal) || refusal.kind != errorApproval {
		t.Errorf("err = %v", out.err)
	}

	// An environment that taito.yaml lacks is reported as that.
	out = invoke(t, config, "task", "run", "--env", "nope", "release")

	if errors.As(out.err, &refusal) || out.err == nil {
		t.Errorf("err = %v", out.err)
	}

	// The secret may be printed when the policy says so, and written to a
	// file in any case.
	out = invoke(t, config, "secret", "read", "token")

	if !errors.As(out.err, &refusal) {
		t.Errorf("err = %v", out.err)
	}

	for _, args := range [][]string{
		{"secret", "read", "--file", "out.txt", "token"},
	} {
		if out := invoke(t, config, args...); errors.As(out.err, &refusal) {
			t.Errorf("%v was refused: %v", args, out.err)
		}
	}

	allowed := strings.Replace(config, "databases:", "agents:\n  secrets: allow\ndatabases:", 1)

	if out := invoke(t, allowed, "secret", "read", "token"); errors.As(out.err, &refusal) {
		t.Errorf("err = %v", out.err)
	}
}

func TestAgentPolicyInConfigExplain(t *testing.T) {
	for environment, want := range map[string]string{
		"":     "an AI agent may change local; it may not print secret values",
		"dev":  "an AI agent may change dev (agents.allow); a person approves what removes data or resources",
		"stag": "a person approves each change of stag by an AI agent (agents.approve)",
		"test": "a person approves each change of test by an AI agent (agents.allow does not name it)",
		"prod": "an AI agent may not change prod (agents.deny)",
	} {
		args := []string{"config", "explain"}

		if environment != "" {
			args = append(args, "--env", environment)
		}

		if out := invoke(t, agentConfig, args...); out.err != nil ||
			!strings.Contains(out.stdout, want) {
			t.Errorf("explain of %q lacks %q: %v\n%s", environment, want, out.err, out.stdout)
		}
	}
}

func TestAgentsIsRootOnly(t *testing.T) {
	config := strings.Replace(agentConfig, "  dev: {}", "  dev:\n    agents:\n      deny: [dev]", 1)
	out := invoke(t, config, "config", "validate")

	if out.err == nil ||
		!strings.Contains(out.stdout+out.stderr+out.err.Error(), "cannot set agents") {
		t.Errorf("err = %v\n%s%s", out.err, out.stdout, out.stderr)
	}
}
