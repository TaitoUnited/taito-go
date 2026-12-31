package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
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

// An agent gets the past lines of a log, as a command that follows never
// ends, and Terraform never asks it a question that it cannot answer.
func TestAgentCommandsDoNotWait(t *testing.T) {
	const config = `version: 1
name: shop
agents:
  allow: [dev]
deployments:
  terraform:
    app: {directory: infra}
environments:
  local:
    compose: {files: [compose.yaml]}
  dev: {}
`

	plan := func(args ...string) string {
		t.Helper()

		out := invokeWith(t, &processtest.Runner{}, config, append([]string{"--plan"}, args...)...)

		if out.err != nil {
			t.Fatal(out.err)
		}

		return out.stdout
	}

	if got := plan("compose", "logs", "web"); !strings.Contains(got, "logs --follow --tail 400") {
		t.Errorf("a person follows the logs:\n%s", got)
	}

	if got := plan("compose", "logs", "--no-follow", "web"); strings.Contains(got, "--follow") {
		t.Errorf("--no-follow:\n%s", got)
	}

	if out := invokeWith(t, &processtest.Runner{}, config,
		"compose", "logs", "--follow", "--no-follow", "web"); out.err == nil {
		t.Error("--follow with --no-follow passed")
	}

	asAgent(t, "CLAUDECODE=1")

	if got := plan("compose", "logs", "web"); strings.Contains(got, "--follow") ||
		!strings.Contains(got, "logs --tail 400") {
		t.Errorf("an agent gets the past lines:\n%s", got)
	}

	if got := plan("compose", "logs", "--follow", "web"); !strings.Contains(got, "logs --follow") {
		t.Errorf("--follow for an agent:\n%s", got)
	}

	out := invokeWith(t, &processtest.Runner{}, config, "compose", "logs", "web")

	if out.err != nil || !strings.Contains(out.stderr, "--follow follows new ones") {
		t.Errorf("no note for the agent: %q, %v", out.stderr, out.err)
	}

	// Terraform would plan and then fail on its question.
	out = invokeWith(t, &processtest.Runner{}, config,
		"terraform", "module", "apply", "--env", "dev", "app")

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.err.Error(), "pass --yes") {
		t.Errorf("apply without --yes: %v\n%v", out.err, out.runner.Lines())
	}

	out = invokeWith(t, &processtest.Runner{}, config,
		"terraform", "module", "apply", "--env", "dev", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 2 {
		t.Errorf("apply with --yes: %v\n%v", out.err, out.runner.Lines())
	}
}

// The shell of an agent program may leave stdin open and empty: a command
// that reads a value from it gives up, and tells how to give the value.
func TestAgentStdinDoesNotWaitForEver(t *testing.T) {
	previous := stdinWait
	stdinWait = 20 * time.Millisecond

	t.Cleanup(func() { stdinWait = previous })

	reader, writer := io.Pipe()

	t.Cleanup(func() { _ = writer.Close() })

	app := &App{Stdin: reader}

	// A person may take their time.
	done := make(chan error, 1)

	go func() {
		data, err := app.readPiped(context.Background(), reader, "--file PATH")

		if err == nil && string(data) != "value" {
			err = errors.New("read " + string(data))
		}

		done <- err
	}()

	time.Sleep(60 * time.Millisecond)

	_, _ = writer.Write([]byte("value"))
	_ = writer.Close()

	if err := <-done; err != nil {
		t.Errorf("a person: %v", err)
	}

	asAgent(t, "CLAUDECODE=1")

	reader, writer = io.Pipe()
	app = &App{Stdin: reader}

	t.Cleanup(func() { _ = writer.Close() })

	_, err := app.readPiped(context.Background(), reader, "--file PATH")

	if err == nil || !strings.Contains(err.Error(), "give it with --file PATH") {
		t.Errorf("an agent with an empty stdin: %v", err)
	}

	// A value that is piped arrives.
	app = &App{Stdin: strings.NewReader("piped")}

	if data, err := app.readPiped(context.Background(), app.Stdin, "--file PATH"); err != nil ||
		string(data) != "piped" {
		t.Errorf("piped: %q, %v", data, err)
	}
}

// An agent reads the result of a command that changes an environment in
// a line, and finds the output of the tools in a file.
func TestAgentGetsADigestOfToolOutput(t *testing.T) {
	const config = `version: 1
name: shop
agents:
  allow: [dev]
deployments:
  terraform:
    app: {directory: infra}
environments:
  dev: {}
`

	noisy := strings.Repeat("aws_thing.x: Creating...\n", 30)
	apply := func(fails bool, args ...string) result {
		t.Helper()

		runner := &processtest.Runner{}

		if fails {
			runner.On("terraform", "apply").Returns(noisy).Fails(1, "Error: no quota\n")
		} else {
			runner.On("terraform", "apply").Returns(noisy)
		}

		return invokeWith(t, runner, config,
			append(args, "terraform", "module", "apply", "--env", "dev", "--yes", "app")...)
	}

	if out := apply(false); out.err != nil || !strings.Contains(out.stdout, "Creating...") {
		t.Errorf("a person reads the output of the tools: %q, %v", out.stdout, out.err)
	}

	asAgent(t, "CLAUDECODE=1")

	out := apply(false)

	if out.err != nil || out.stdout != "" ||
		!strings.Contains(out.stderr, "terraform module apply succeeded in") ||
		!strings.Contains(
			out.stderr,
			"(30 lines) is in ",
		) || strings.Contains(out.stderr, "Creating") {
		t.Errorf("success: %q, %q, %v", out.stdout, out.stderr, out.err)
	}

	out = apply(true)

	if out.err == nil || out.stdout != "" ||
		!strings.Contains(out.stderr, "terraform module apply failed after") ||
		!strings.Contains(out.stderr, "Error: no quota") ||
		strings.Count(out.stderr, "Creating...") > digestTail {
		t.Errorf("failure: %q, %q, %v", out.stdout, out.stderr, out.err)
	}

	// --verbose prints the output as it comes, and a plan has none.
	if out := apply(false, "--verbose"); !strings.Contains(out.stdout, "Creating...") ||
		strings.Contains(out.stderr, "succeeded in") {
		t.Errorf("--verbose: %q, %q", out.stdout, out.stderr)
	}

	if out := apply(false, "--plan"); strings.Contains(out.stderr, "succeeded in") {
		t.Errorf("--plan: %q", out.stderr)
	}
}

// A command that would stop for the question of Terraform is refused
// before a person is asked for an approval, so that none is spent on it.
func TestAgentQuestionComesBeforeTheApproval(t *testing.T) {
	const config = `version: 1
name: shop
agents:
  allow: [dev]
deployments:
  terraform:
    app: {directory: infra}
    quiet: {directory: infra, applyOptions: [--auto-approve]}
environments:
  dev: {}
  stag: {}
`

	asAgent(t, "CLAUDECODE=1")

	out := invokeWith(t, &processtest.Runner{}, config,
		"terraform", "module", "apply", "--env", "stag", "app")

	if out.err == nil || !strings.Contains(out.err.Error(), "pass --yes") ||
		strings.Contains(
			out.err.Error(),
			"-auto-approve",
		) || strings.Contains(out.stderr, "approve") {
		t.Errorf("apply without --yes in stag: %v\n%s", out.err, out.stderr)
	}

	// With --yes the plan waits for the person, as before.
	out = invokeWith(t, &processtest.Runner{}, config,
		"terraform", "module", "apply", "--env", "stag", "--yes", "app")

	if out.err == nil || !strings.Contains(out.stderr+out.err.Error(), "approve") {
		t.Errorf("apply with --yes in stag: %v\n%s", out.err, out.stderr)
	}

	// The plan of the agent tells what the run needs.
	out = invokeWith(t, &processtest.Runner{}, config,
		"--plan", "terraform", "module", "apply", "--env", "dev", "app")

	if out.err != nil || !strings.Contains(out.stderr, "pass --yes") {
		t.Errorf("plan without --yes: %v\n%s", out.err, out.stderr)
	}

	// An option of the module answers the question in each of its forms.
	out = invokeWith(t, &processtest.Runner{}, config,
		"terraform", "module", "apply", "--env", "dev", "quiet")

	if out.err != nil {
		t.Errorf("a module with --auto-approve: %v", out.err)
	}
}

func TestDigestReadsErrorsAndOutputs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tools.log")
	text := "aws_api.error_page: Creating...\n│ Error: quota exceeded\n" +
		strings.Repeat("noise\n", 30) + "psql:a.sql:3: ERROR:  syntax\n" +
		"Apply complete!\n\nOutputs:\n\nurl = \"https://example.com\"\n"

	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	read := (&digest{path: path}).read()

	if read.lines != 38 || len(read.tail) != digestTail ||
		!slices.Equal(read.errors, []string{"│ Error: quota exceeded"}) ||
		!slices.Equal(read.outputs, []string{`url = "https://example.com"`}) {
		t.Errorf("read: %+v", read)
	}
}

// The tools of the database commands write to the digest too, and a
// repository without the ignore rule of Taito does not see the logs.
func TestAgentDigestCoversDatabaseTools(t *testing.T) {
	const config = `version: 1
name: shop
databases:
  app: {dialect: postgres, host: db, name: demo, user: admin, passwordEnv: TAITO_TEST_DB_PASSWORD}
`

	t.Setenv("TAITO_TEST_DB_PASSWORD", "import-password")
	asAgent(t, "CLAUDECODE=1")

	runner := &processtest.Runner{}
	runner.On("psql").Returns("INSERT 0 1\nINSERT 0 1\n")

	out := invokeWith(t, runner, config, "database", "import", "--yes", "app", "fix.sql")

	if out.err != nil || out.stdout != "" ||
		!strings.Contains(out.stderr, "database import succeeded") ||
		!strings.Contains(out.stderr, "(2 lines)") {
		t.Errorf("import: %q, %q, %v", out.stdout, out.stderr, out.err)
	}
}

// --timings tells how long each external program took, on stderr, and
// as JSON where errors are JSON.
func TestTimings(t *testing.T) {
	const config = `version: 1
name: shop
deployments:
  terraform:
    app: {directory: infra}
environments:
  dev: {}
`

	apply := func(args ...string) result {
		return invokeWith(t, &processtest.Runner{}, config,
			append(args, "terraform", "module", "apply", "--env", "dev", "--yes", "app")...)
	}

	out := apply("--timings")

	if out.err != nil || !strings.Contains(out.stderr, "Timings") ||
		!strings.Contains(out.stderr, "terraform init") ||
		!strings.Contains(out.stderr, "terraform apply  1 run") ||
		!strings.Contains(out.stderr, "total") || strings.Contains(out.stdout, "Timings") {
		t.Errorf("--timings: %q, %q, %v", out.stdout, out.stderr, out.err)
	}

	t.Setenv("TAITO_TIMINGS", "1")
	t.Setenv("TAITO_ERRORS", "json")

	if out := apply(); !strings.Contains(out.stderr, `{"timings":[{"program":"terraform init"`) {
		t.Errorf("TAITO_TIMINGS as JSON: %q", out.stderr)
	}

	// A plan runs nothing, and has nothing to time.
	if out := apply("--plan"); strings.Contains(out.stderr, "timings") {
		t.Errorf("--plan: %q", out.stderr)
	}
}
