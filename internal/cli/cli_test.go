package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

const fixtureConfig = `version: 1
tasks:
  lint:
    command: [echo, lint]
compose:
  projectName: demo
  targets:
    web: app
kubernetes:
  context: ctx
  namespace: ns
  selector: app=demo
  targets:
    web:
      selector: app=web
      controller: deployment/web
environments:
  dev:
    kubernetes:
      context: dev-ctx
`

type result struct {
	stdout, stderr string
	err            error
	runner         *processtest.Runner
}

// invoke runs taito with args in a project created from config.
func invoke(t *testing.T, config string, args ...string) result {
	t.Helper()
	directory := t.TempDir()

	if config != "" {
		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func TestRootHelpListsEveryNativeCommand(t *testing.T) {
	out := invoke(t, "", "--help")

	if out.err != nil {
		t.Fatal(out.err)
	}

	root := newRoot(&App{})

	for _, cmd := range entries(root) {
		if !strings.Contains(out.stdout, synopsis(cmd)) {
			t.Errorf("help lacks %q", synopsis(cmd))
		}
	}

	for _, want := range []string{"task run NAME [ARG ...]", "kubernetes exec TARGET [INDEX] COMMAND [ARG ...]", "--plan", "--legacy-help"} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("help lacks %q", want)
		}
	}
}

func TestRouting(t *testing.T) {
	root := newRoot(&App{})

	for _, test := range []struct {
		args   []string
		native bool
	}{
		{[]string{"task", "run", "x"}, true},
		{[]string{"task"}, true},
		{[]string{"kubernetes", "exec", "--env", "dev", "web", "sh"}, true},
		{[]string{"config", "validate"}, true},
		{[]string{"terraform", "module", "plan", "app"}, true},
		{[]string{"secret", "read", "x"}, true},
		{[]string{"database", "migrate", "deploy", "db"}, true},
		// Names that also exist in the Bash CLI stay there.
		{[]string{"config"}, false},
		{[]string{"config", "show"}, false},
		{[]string{"terraform", "apply"}, false},
		{[]string{"secret", "show:dev"}, false},
		{[]string{"secret", "show", "--help"}, false},
		{[]string{"env", "merge:dev"}, false},
		{[]string{"-v", "status:dev"}, false},
		// Global options may precede the command words.
		{[]string{"--env", "dev", "links"}, true},
		{[]string{"--env=dev", "-n", "-o", "json", "compose", "status"}, true},
		{[]string{"-e", "dev", "-v", "config", "explain"}, true},
		{[]string{"-q", "--plan", "task", "run", "lint"}, true},
		// Combined shorthands, as pflag reads them.
		{[]string{"-nv", "task", "run", "lint"}, true},
		{[]string{"-ve", "dev", "links"}, true},
		{[]string{"-vedev", "links"}, true},
		{[]string{"-n=false", "links"}, true},
		{[]string{"-ve"}, false},
		{[]string{"-vd", "links"}, false},
		{[]string{"--env", "dev", "status:dev"}, false},
		{[]string{"--env", "dev", "config"}, false},
		{[]string{"--env"}, false},
		{[]string{"--env", "dev"}, false},
		// Options of the Bash launcher end the global options.
		{[]string{"-d", "links"}, false},
		{[]string{"--env", "dev", "-c", "links"}, false},
		// Groups that share their name with Bash commands show Go help.
		{[]string{"config", "--help"}, true},
		{[]string{"secret", "-h"}, true},
		{[]string{"terraform", "--help"}, true},
		{[]string{"--env", "dev", "secret", "--help"}, true},
		// The bare name too, where the Bash CLI has no such command.
		{[]string{"secret"}, true},
		{[]string{"terraform"}, true},
	} {
		if got := isNative(root, test.args); got != test.native {
			t.Errorf("isNative(%q) = %v, want %v", test.args, got, test.native)
		}
	}
}

func TestSharedGroupsShowNativeHelp(t *testing.T) {
	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{"config", "--help"}, []string{"Usage: taito-go config ACTION", "validate", "explain", "migrate", "Without an action"}},
		{[]string{"secret", "-h"}, []string{"Usage: taito-go secret ACTION", "read", "write", "--legacy-help"}},
		{[]string{"secret"}, []string{"Usage: taito-go secret ACTION"}},
		{[]string{"--env", "dev", "terraform"}, []string{"Usage: taito-go terraform ACTION", "module"}},
	} {
		out := invoke(t, "", test.args...)

		if out.err != nil {
			t.Errorf("%q: %v", test.args, out.err)
			continue
		}

		for _, want := range test.want {
			if !strings.Contains(out.stdout, want) {
				t.Errorf("%q lacks %q:\n%s", test.args, want, out.stdout)
			}
		}
	}
}

func TestGlobalOptionsBeforeTheCommand(t *testing.T) {
	for _, args := range [][]string{
		{"--env", "dev", "-o", "json", "--plan", "kubernetes", "status"},
		{"--env=dev", "--output=json", "-n", "kubernetes", "status"},
		{"kubernetes", "status", "--env", "dev", "-o", "json", "--plan"},
	} {
		out := invoke(t, fixtureConfig, args...)

		if out.err != nil {
			t.Fatalf("%q: %v", args, out.err)
		}

		for _, want := range []string{`"environment":"dev"`, `"context":"dev-ctx"`, `"action":"status"`} {
			if !strings.Contains(out.stdout, want) {
				t.Errorf("%q lacks %s:\n%s", args, want, out.stdout)
			}
		}
	}

	out := invoke(t, fixtureConfig, "--output", "yaml", "task", "list")

	if code, _ := exitStatus(out.err); code != 2 {
		t.Errorf("--output yaml task list: exit %d, %v", code, out.err)
	}
}

func TestEveryNativeCommandHasHelp(t *testing.T) {
	root := newRoot(&App{})

	for _, cmd := range entries(root) {
		args := append(strings.Fields(strings.TrimPrefix(cmd.CommandPath(), rootName)), "--help")
		out := invoke(t, "", args...)

		if out.err != nil {
			t.Errorf("%s: %v", strings.Join(args, " "), out.err)
			continue
		}

		if !strings.Contains(
			out.stdout,
			"Usage: "+rootName+" "+strings.Join(args[:len(args)-1], " "),
		) {
			t.Errorf("%s printed:\n%s", strings.Join(args, " "), out.stdout)
		}
	}
}

func TestUsageErrorsExitWithStatusTwo(t *testing.T) {
	for _, args := range [][]string{
		{"kubernetes", "nope"},
		{"kubernetes", "scale", "web"},
		{"compose", "start", "--unknown"},
		{"task", "run"},
		{"task", "list", "--output=yaml"},
		{"task", "list", "--env=bad name"},
		{"doctor", "--plan"},
		{"environment", "apply", "--output=json"},
		{"version", "--notes", "--output=json"},
		{"compose", "stop", "-o", "json"},
		{"database", "proxy", "db", "--"},
	} {
		out := invoke(t, fixtureConfig, args...)
		code, message := exitStatus(out.err)

		if code != 2 || !strings.Contains(message, "--help' for usage") {
			t.Errorf("%q: exit %d, %q", args, code, message)
		}
	}
}

func TestPlanPrintsShellCommandsWithoutRunningThem(t *testing.T) {
	out := invoke(
		t,
		fixtureConfig,
		"compose",
		"exec",
		"--plan",
		"--index=1",
		"web",
		"printf",
		"%s",
		"two words",
	)

	if out.err != nil {
		t.Fatal(out.err)
	}

	if len(out.runner.Calls) != 0 {
		t.Fatalf("plan ran %s", out.runner.Text())
	}

	if !strings.Contains(
		out.stdout,
		"docker compose --project-name demo exec --index 2 -T -- app printf %s 'two words'",
	) {
		t.Fatalf("plan output:\n%s", out.stdout)
	}

	out = invoke(t, fixtureConfig, "compose", "--output=json", "-n", "stop")

	var report struct {
		Steps []struct{ Arguments []string } `json:"steps"`
	}

	if err := json.Unmarshal([]byte(out.stdout), &report); err != nil || len(report.Steps) != 1 {
		t.Fatalf("json plan %q: %v", out.stdout, err)
	}
}

func TestLoadImageArchives(t *testing.T) {
	want := []string{"docker load --input 'web tester.docker'", "docker load --input web.docker"}

	for _, mode := range []string{"run", "plan"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"image", "load", "web tester.docker", "web.docker"}

			if mode == "plan" {
				args = append(args, "--plan", "--output=json")
			}

			out := invoke(t, fixtureConfig, args...)

			if out.err != nil {
				t.Fatal(out.err)
			}

			if mode == "run" {
				if got := out.runner.Lines(); !slices.Equal(got, want) {
					t.Fatalf("ran %v, want %v", got, want)
				}

				return
			}

			var report struct {
				Steps []struct{ Arguments []string } `json:"steps"`
			}

			if err := json.Unmarshal([]byte(out.stdout), &report); err != nil {
				t.Fatal(err)
			}

			if len(out.runner.Calls) != 0 || len(report.Steps) != len(want) ||
				!slices.Equal(
					report.Steps[0].Arguments,
					[]string{"docker", "load", "--input", "web tester.docker"},
				) {
				t.Fatalf("calls: %v, plan: %s", out.runner.Lines(), out.stdout)
			}
		})
	}
}

func TestLocalDatabaseProxy(t *testing.T) {
	config := `version: 1
databases:
  app:
    dialect: postgres
    host: db
    name: demo
    user: app
    proxy:
      local:
        port: 15432
`

	for _, test := range []struct {
		name string
		args []string
		text string
		runs []string
	}{
		{name: "published", text: "- port: 15432"},
		{name: "json", args: []string{"--output=json"}, text: `"host":"127.0.0.1","port":15432,"database":"demo"}`},
		{name: "run", args: []string{"--", "client", "two words"}, runs: []string{"client 'two words'"}},
		{name: "plan", args: []string{"--plan", "--output=json", "--", "client", "two words"}, text: `"arguments":["client","two words"]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := invoke(t, config, append([]string{"database", "proxy", "app"}, test.args...)...)

			if out.err != nil {
				t.Fatal(out.err)
			}

			if !strings.Contains(out.stdout, test.text) ||
				!slices.Equal(out.runner.Lines(), test.runs) {
				t.Fatalf("output %q, ran %v", out.stdout, out.runner.Lines())
			}

			// The command runs in the current directory, as with the other proxies.
			if strings.Contains(out.stdout, `"directory"`) ||
				len(out.runner.Calls) > 0 && out.runner.Calls[0].Directory != "" {
				t.Fatalf(
					"command does not run in the current directory: %q, %+v",
					out.stdout,
					out.runner.Calls,
				)
			}
		})
	}

	out := invoke(t, config, "database", "proxy", "app", "--output=json")

	if !strings.HasPrefix(out.stdout, `{"schemaVersion":1,"configPath":`) {
		t.Errorf("JSON without a schema version and configuration: %q", out.stdout)
	}

	// The other database commands connect where the proxy says, not to the
	// host inside the Compose network.
	for _, command := range []string{"connect", "status", "dump", "create", "drop", "kill"} {
		args := []string{"database", command, "--plan", "app"}

		if command == "dump" {
			args = append(args, "dump.sql")
		}

		out := invoke(t, config, args...)

		if out.err != nil || !strings.Contains(out.stdout, "-h 127.0.0.1 -p 15432") ||
			strings.Contains(out.stdout, "-h db") {
			t.Errorf("%s: %q, %v", command, out.stdout, out.err)
		}
	}

	// Nothing forwards another port to a local proxy.
	var usage UsageError

	if out := invoke(
		t, config, "database", "proxy", "app", "15433",
	); !errors.As(out.err, &usage) || out.stdout != "" {
		t.Errorf("PORT for a local proxy: %q, %v", out.stdout, out.err)
	}
}

func TestDatabaseImportStopsAtTheFirstError(t *testing.T) {
	const config = `version: 1
databases:
  app: {dialect: postgres, host: db, name: demo, user: admin, passwordEnv: TAITO_TEST_DB_PASSWORD}
  shop: {dialect: mysql, host: db, name: shop, user: admin, passwordEnv: TAITO_TEST_DB_PASSWORD}
`

	t.Setenv("TAITO_TEST_DB_PASSWORD", "import-password")

	out := invoke(t, config, "database", "import", "--single-transaction", "app", "fix.sql")

	if out.err != nil || !strings.Contains(out.runner.Text(), "-v ON_ERROR_STOP=1 -f ") ||
		!strings.HasSuffix(out.runner.Text(), "fix.sql --single-transaction") {
		t.Fatalf("ran %q: %v", out.runner.Text(), out.err)
	}

	var usage UsageError

	if out := invoke(
		t, config, "database", "import", "--single-transaction", "shop", "fix.sql",
	); !errors.As(out.err, &usage) || len(out.runner.Calls) > 0 {
		t.Fatalf("mysql: ran %q: %v", out.runner.Text(), out.err)
	}
}

func TestDatabaseImportAndRestoreConfirmOutsideLocal(t *testing.T) {
	const config = `version: 1
databases:
  app: {dialect: postgres, host: db, name: demo, user: admin, passwordEnv: TAITO_TEST_DB_PASSWORD}
environments:
  local: {}
  dev: {}
`

	t.Setenv("TAITO_TEST_DB_PASSWORD", "import-password")

	for _, action := range []string{"import", "restore"} {
		// Without a terminal, a remote environment needs --yes.
		out := invoke(t, config, "database", action, "--env", "dev", "app", "data.file")

		if code, message := exitStatus(
			out.err,
		); code != 2 || !strings.Contains(message, "--yes") ||
			len(out.runner.Calls) != 0 {
			t.Errorf("%s in dev: ran %q: %v", action, out.runner.Text(), out.err)
		}

		for _, args := range [][]string{
			{"database", action, "--env", "dev", "--yes", "app", "data.file"},
			{"database", action, "--env", "local", "app", "data.file"},
			{"database", action, "app", "data.file"},
		} {
			if out := invoke(t, config, args...); out.err != nil || len(out.runner.Calls) != 1 {
				t.Errorf("%q: ran %q: %v", args, out.runner.Text(), out.err)
			}
		}
	}

	// CI/CD needs --yes too on a terminal, rather than cancelling.
	t.Setenv("TAITO_CONTEXT", "")
	t.Setenv("taito_mode", "ci")

	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }

	t.Cleanup(func() { stdinIsTerminal = previous })

	out := invoke(t, config, "database", "import", "--env", "dev", "app", "data.file")

	if code, message := exitStatus(
		out.err,
	); code != 2 || !strings.Contains(message, "pass --yes to confirm in CI/CD") ||
		len(out.runner.Calls) != 0 {
		t.Errorf("import in CI/CD: ran %q: %v", out.runner.Text(), out.err)
	}
}

func TestDatabaseCommandsPrintPlans(t *testing.T) {
	// The password variable is not set: a plan needs no credentials.
	const config = `version: 1
databases:
  app: {dialect: postgres, host: db, name: demo, user: admin, passwordEnv: TAITO_TEST_UNSET_PASSWORD, migrationsDirectory: migrations}
  shop: {dialect: mysql, host: db, name: shop, user: admin, passwordEnv: TAITO_TEST_UNSET_PASSWORD}
environments:
  dev: {}
`

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"status", "app"}, "psql -h db -p 5432 -d demo -U admin -X -v ON_ERROR_STOP=1 -c "},
		{[]string{"dump", "app", "out.sql"}, "pg_dump -h db -p 5432 -d demo -U admin -f "},
		{[]string{"dump", "shop", "out.sql"}, "mysqldump --single-transaction --quick --lock-tables=false -h db -P 3306 -u admin -- shop"},
		// A plan asks for no confirmation outside the local environment.
		{[]string{"import", "--env", "dev", "--single-transaction", "app", "fix.sql"}, "fix.sql --single-transaction"},
		{[]string{"import", "shop", "fix.sql"}, "mysql -h db -P 3306 -D shop -u admin"},
		{[]string{"restore", "--env", "dev", "app", "backup.dump"}, "pg_restore -h db -p 5432 -d demo -U admin -- "},
	} {
		out := invoke(t, config, append([]string{"database", "--plan"}, test.args...)...)

		if out.err != nil || len(out.runner.Calls) != 0 ||
			!strings.Contains(out.stdout, test.want) ||
			strings.Contains(out.stdout, "PASSWORD") {
			t.Errorf("%q: plan %q, ran %q: %v", test.args, out.stdout, out.runner.Text(), out.err)
		}
	}

	out := invoke(t, config, "database", "connect", "--plan", "--output=json", "app")

	var plan struct{ Steps []process.Command }

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&plan,
	); out.err != nil || err != nil || len(plan.Steps) != 1 ||
		len(out.runner.Calls) != 0 {
		t.Fatalf("json plan %q: %v, %v", out.stdout, out.err, err)
	}

	// Migrations need the Sqitch configuration, in a plan too.
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), config)

	migrate := func(args ...string) (string, *processtest.Runner, error) {
		var stdout bytes.Buffer

		runner := &processtest.Runner{}
		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &bytes.Buffer{},
			Runner: runner,
			Dir:    directory,
		}
		err := run(context.Background(), app, append([]string{"database", "migrate"}, args...))

		return stdout.String(), runner, err
	}

	if _, _, err := migrate(
		"deploy",
		"--plan",
		"app",
	); err == nil ||
		!strings.Contains(err.Error(), "Sqitch configuration") {
		t.Fatalf("plan without sqitch.conf: %v", err)
	}

	writeFile(t, filepath.Join(directory, "migrations", "sqitch.conf"), "[core]\n")

	stdout, runner, err := migrate("deploy", "--env", "dev", "--plan", "app", "--to", "users")

	if err != nil || len(runner.Calls) != 0 ||
		!strings.Contains(stdout, "sqitch -h db -p 5432 -d demo -u admin deploy --to users") ||
		strings.Contains(stdout, "PASSWORD") {
		t.Fatalf("migrate plan %q, ran %q: %v", stdout, runner.Text(), err)
	}

	if stdout, _, err := migrate(
		"add", "--plan", "app", "users",
	); err != nil || !strings.Contains(stdout, "sqitch add users") {
		t.Fatalf("add plan %q: %v", stdout, err)
	}
}

func TestSecretAndKubernetesProxyPlans(t *testing.T) {
	const config = `version: 1
kubernetes:
  context: ctx
  namespace: ns
  targets:
    postgres: {selector: app=postgres}
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5433
    name: demo
    proxy: {kubernetes: {target: postgres, port: 5432}}
secrets:
  token: {google: {project: demo-dev, name: registry-token}}
  jwt: {kubernetes: {name: demo-server, key: JWT_SECRET}}
`

	for _, test := range []struct {
		args []string
		want []string
	}{
		{[]string{"secret", "read", "--env", "local", "--plan", "token"}, []string{"gcloud --project=demo-dev secrets versions access latest --secret=registry-token"}},
		{[]string{"secret", "read", "--env", "local", "--plan", "jwt"}, []string{"kubectl --context ctx --namespace ns get secret --ignore-not-found -o json -- demo-server"}},
		{[]string{"secret", "write", "--env", "local", "--plan", "token"}, []string{"gcloud --project=demo-dev secrets versions add registry-token --data-file=-"}},
		{[]string{"secret", "write", "--env", "local", "--plan", "jwt"}, []string{"kubectl --context ctx --namespace ns patch secret --type=merge --patch-file=/dev/stdin -- demo-server"}},
		{[]string{"database", "proxy", "--env", "local", "--plan", "app", "6000", "--", "client"}, []string{
			"kubectl --context ctx --namespace ns get pods -o json --selector app=postgres\n",
			"kubectl --context ctx --namespace ns port-forward POD 6000:5432 --address 127.0.0.1\n",
			"client\n",
		}},
	} {
		out := invoke(t, config, test.args...)

		if out.err != nil || len(out.runner.Calls) != 0 {
			t.Errorf("%q: ran %q: %v", test.args, out.runner.Text(), out.err)
		}

		for _, want := range test.want {
			if !strings.Contains(out.stdout, want) {
				t.Errorf("%q: plan %q lacks %q", test.args, out.stdout, want)
			}
		}
	}

	if out := invoke(t, config, "secret", "read", "--plan", "nope"); out.err == nil {
		t.Error("planned an unknown secret")
	}
}

// A task replaces taito, so --verbose prints it before, as the runner does
// for other commands, with secret values hidden.
func TestVerboseTaskIsTraced(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("TAITO_VERBOSE", "")

	var executed []string

	previous := execProcess
	execProcess = func(_ string, argv, _ []string) error {
		executed = argv
		return nil
	}

	t.Cleanup(func() { execProcess = previous })

	out := invoke(t, fixtureConfig, "--verbose", "task", "run", "lint")

	if out.err != nil || !slices.Equal(executed, []string{"echo", "lint"}) ||
		!strings.Contains(out.stderr, "+ cd ") ||
		!strings.Contains(out.stderr, " && TAITO_ENV=local echo lint\n") {
		t.Errorf("ran %q: %v\n%s", executed, out.err, out.stderr)
	}

	if out := invoke(
		t, fixtureConfig, "task", "run", "lint",
	); out.err != nil || strings.Contains(out.stderr, "echo lint") {
		t.Errorf("traced without --verbose: %v\n%s", out.err, out.stderr)
	}

	plan := taskPlan{directory: "/project", config: project.Effective{Environment: "dev"}}
	trace := plan.trace([]string{"run", "--token-file", "x"}, map[string]string{"API_TOKEN": "s3cret"}).
		String()

	if trace != "cd /project && TAITO_ENV=dev API_TOKEN=*** run --token-file x" {
		t.Errorf("trace = %q", trace)
	}
}

func TestTaskEnvironmentHasTheSelectedEnvironment(t *testing.T) {
	t.Setenv("TAITO_ENV", "stale")

	for env, want := range map[string]string{"": "TAITO_ENV=", "dev": "TAITO_ENV=dev"} {
		plan := taskPlan{directory: "/project", config: project.Effective{Environment: env}}
		environment := plan.environment(nil)

		if !slices.Contains(environment, want) || slices.Contains(environment, "TAITO_ENV=stale") {
			t.Errorf("%q: environment lacks %s or keeps the inherited value", env, want)
		}
	}

	out := invoke(t, fixtureConfig, "task", "run", "--env", "dev", "--plan", "lint")

	if out.err != nil || !strings.Contains(out.stdout, "TAITO_ENV=dev echo lint") {
		t.Errorf("plan = %q, %v", out.stdout, out.err)
	}
}

func TestJSONOutputOfProjectCommands(t *testing.T) {
	decode := func(t *testing.T, out result, value any) {
		t.Helper()

		if err := json.Unmarshal([]byte(out.stdout), value); err != nil {
			t.Fatalf("output %q: %v (command error: %v)", out.stdout, err, out.err)
		}
	}

	t.Run("config validate", func(t *testing.T) {
		var report validationReport

		out := invoke(t, fixtureConfig, "config", "validate", "--output", "json")
		decode(t, out, &report)

		if out.err != nil || !report.Valid || report.Error != "" ||
			filepath.Base(report.ConfigPath) != "taito.yaml" {
			t.Errorf("valid: %+v, %v", report, out.err)
		}

		// An invalid environment is reported on stdout, with exit status 1
		// and no message on stderr.
		out = invoke(
			t,
			fixtureConfig+"  prod:\n    kubernetes:\n      nope: true\n",
			"config",
			"validate",
			"--output=json",
		)
		report = validationReport{}
		decode(t, out, &report)

		if code, message := exitStatus(
			out.err,
		); code != 1 || message != "" || report.Valid ||
			!strings.Contains(report.Error, "nope") {
			t.Errorf("invalid: exit %d, message %q, report %+v", code, message, report)
		}

		// So is a file that does not load.
		out = invoke(t, "version: 1\nnope: true\n", "config", "validate", "--output=json")
		report = validationReport{}
		decode(t, out, &report)

		if code, _ := exitStatus(
			out.err,
		); code != 1 || report.Valid ||
			!strings.Contains(report.Error, "nope") {
			t.Errorf("unloadable: exit %d, report %+v", code, report)
		}

		// The text form still reports the error as before.
		out = invoke(t, "version: 1\nnope: true\n", "config", "validate")

		if _, message := exitStatus(
			out.err,
		); !strings.Contains(message, "nope") ||
			out.stdout != "" {
			t.Errorf("text: %q, %q", message, out.stdout)
		}
	})

	t.Run("config explain", func(t *testing.T) {
		var report struct {
			Environment string
			Directory   string

			Config struct {
				Kubernetes struct {
					Context string
					Targets map[string]struct{ Selector, Controller string }
				}

				Tasks map[string]struct {
					Command []string
					Sources []string
				}
			}
		}

		out := invoke(t, fixtureConfig, "config", "explain", "--env", "dev", "--output", "json")
		decode(t, out, &report)

		if out.err != nil || report.Environment != "dev" || report.Directory == "" ||
			report.Config.Kubernetes.Context != "dev-ctx" ||
			report.Config.Kubernetes.Targets["web"].Controller != "deployment/web" {
			t.Errorf("explain: %+v, %v", report, out.err)
		}

		if task := report.Config.Tasks["lint"]; !slices.Equal(
			task.Command,
			[]string{"echo", "lint"},
		) ||
			len(task.Sources) == 0 {
			t.Errorf("task: %+v in %s", task, out.stdout)
		}

		for _, section := range []string{`"plugins"`, `"legacy"`, `"zone"`} {
			if strings.Contains(out.stdout, section) {
				t.Errorf("explain prints %s", section)
			}
		}
	})

	t.Run("task list", func(t *testing.T) {
		var list taskList

		out := invoke(t, fixtureConfig, "task", "list", "--output", "json")
		decode(t, out, &list)

		if out.err != nil || len(list.Tasks) != 1 || list.Tasks[0].Name != "lint" ||
			list.SchemaVersion != 1 {
			t.Errorf("list: %+v, %v", list, out.err)
		}

		// Without tasks the list is empty, not null.
		out = invoke(t, "version: 1\n", "task", "list", "--output", "json")

		if !strings.Contains(out.stdout, `"tasks":[]`) {
			t.Errorf("empty list: %s", out.stdout)
		}
	})

	t.Run("version", func(t *testing.T) {
		var report struct {
			SchemaVersion int
			Version       string
		}

		out := invoke(t, "", "version", "--output", "json")
		decode(t, out, &report)

		if out.err != nil || report.SchemaVersion != 1 || report.Version == "" {
			t.Errorf("version: %+v, %v", report, out.err)
		}
	})
}

func TestKubernetesStatusWithoutSelector(t *testing.T) {
	const config = `version: 1
kubernetes:
  context: ctx
  namespace: ns
`

	out := invoke(t, config, "kubernetes", "status", "--env", "local", "--plan")

	if out.err != nil || !strings.Contains(out.stdout, "ns") {
		t.Errorf("plan = %q, %v", out.stdout, out.err)
	}

	out = invoke(t, config, "kubernetes", "status", "--env", "local", "--all-namespaces", "--plan")

	if code, message := exitStatus(
		out.err,
	); code != 2 ||
		!strings.Contains(message, "kubernetes.selector") {
		t.Errorf("--all-namespaces: exit %d, %q", code, message)
	}
}

func TestConfigExplainNamesTheTerraformState(t *testing.T) {
	const config = `version: 1
deployments:
  terraform:
    app: {directory: infra}
    data: {directory: data, state: data.tfstate}
`

	out := invoke(t, config, "config", "explain")

	for _, want := range []string{"app (infra, backend state)", "data (data, state data.tfstate)"} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("explain lacks %q: %q, %v", want, out.stdout, out.err)
		}
	}
}

func TestDatabaseLifecyclePlanAndConfirmation(t *testing.T) {
	const config = `version: 1
databases:
  app: {dialect: postgres, host: db, name: demo, user: admin, passwordEnv: TAITO_TEST_DB_PASSWORD}
`

	t.Setenv("TAITO_TEST_DB_PASSWORD", "lifecycle-password")

	for _, test := range []struct {
		name           string
		options        []string
		expectArgument string
		wantCalls      bool
		wantError      bool
	}{
		{name: "preview", options: []string{"--plan", "--output=json"}, expectArgument: "DROP DATABASE IF EXISTS"},
		{name: "confirmed", options: []string{"--yes"}, expectArgument: "DROP DATABASE IF EXISTS", wantCalls: true},
		{name: "batch without confirmation", wantError: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			out := invoke(
				t,
				config,
				append([]string{"database", "recreate", "app"}, test.options...)...)

			if (out.err != nil) != test.wantError ||
				(len(out.runner.Calls) != 0) != test.wantCalls {
				t.Fatalf("ran %v and returned %v", out.runner.Lines(), out.err)
			}

			if !strings.Contains(out.stdout+out.runner.Text(), test.expectArgument) ||
				strings.Contains(out.stdout, "lifecycle-password") {
				t.Fatalf("output %q, ran %v", out.stdout, out.runner.Lines())
			}

			if test.wantCalls &&
				!slices.Contains(out.runner.Calls[0].Secrets, "PGPASSWORD=lifecycle-password") {
				t.Fatal("authenticated execution did not receive the password")
			}
		})
	}
}

// TestDatabaseLifecycleConfirmationNamesTheClientEndpoint asks about the
// address that the command connects to: for a local proxy, the published
// port on 127.0.0.1 rather than the host inside the Compose network.
func TestDatabaseLifecycleConfirmationNamesTheClientEndpoint(t *testing.T) {
	const config = `version: 1
databases:
  app: {dialect: postgres, host: db, name: demo, user: admin, proxy: {local: {port: 15432}}}
`

	t.Setenv("TAITO_CONTEXT", "")
	t.Setenv("taito_mode", "")

	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }

	t.Cleanup(func() { stdinIsTerminal = previous })

	out := invoke(t, config, "database", "drop", "app")

	if !errors.Is(out.err, errCancelled) || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stderr, `drop database "demo" at 127.0.0.1:15432?`) {
		t.Errorf("drop: %q, ran %q: %v", out.stderr, out.runner.Text(), out.err)
	}
}

func TestDatabaseLifecycleWithManagedUsers(t *testing.T) {
	const config = `version: 1
databases:
  app:
    dialect: postgres
    host: db
    name: demo
    user: demo_app
    passwordEnv: TAITO_TEST_APP_PASSWORD
    masterUser: postgres
    masterPasswordEnv: TAITO_TEST_MASTER_PASSWORD
    roles:
      manager: {user: demo, passwordEnv: TAITO_TEST_MANAGER_PASSWORD}
      app: {user: demo_app, passwordEnv: TAITO_TEST_APP_PASSWORD}
`

	// A plan reads no password.
	out := invoke(t, config, "database", "create", "--plan", "app")

	if out.err != nil || len(out.runner.Calls) != 0 {
		t.Fatalf("plan: %v", out.err)
	}

	for _, want := range []string{"psql -h db -p 5432 -d postgres -U postgres ", "-q -f -\n", "psql -h db -p 5432 -d postgres -U demo ",
		`CREATE DATABASE "demo"`, `ON TABLES TO "demo_app"`} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	t.Setenv("TAITO_TEST_MASTER_PASSWORD", "master-password")
	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "manager-password")
	t.Setenv("TAITO_TEST_APP_PASSWORD", "app-password")

	// The master user creates the users, and the manager the database.
	out = invoke(t, config, "database", "create", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 2 {
		t.Fatalf("create: %v: %v", out.err, out.runner.Lines())
	}

	users, create := out.runner.Calls[0], out.runner.Calls[1]

	if !slices.Contains(users.Secrets, "PGPASSWORD=master-password") ||
		!slices.Contains(create.Secrets, "PGPASSWORD=manager-password") {
		t.Errorf("passwords: %v, %v", users.Secrets, create.Secrets)
	}

	// The statements carry the verifiers of the passwords.
	if input := out.runner.Inputs[0]; !strings.Contains(
		input,
		`ALTER ROLE "demo" WITH LOGIN PASSWORD E'SCRAM-SHA-256$4096:`,
	) ||
		!strings.Contains(
			input,
			`ALTER ROLE "demo_app" WITH LOGIN PASSWORD E'SCRAM-SHA-256$4096:`,
		) ||
		strings.Contains(input, "-password") {
		t.Errorf("users: %s", input)
	}

	if text := out.runner.Text() + out.stdout + out.stderr; strings.Contains(text, "-password") {
		t.Errorf("a password in the commands or output: %s", text)
	}

	// The manager drops the database and creates it with its privileges.
	out = invoke(t, config, "database", "recreate", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 2 ||
		!strings.Contains(out.runner.Lines()[0], "-U demo ") ||
		!strings.Contains(out.runner.Lines()[0], "DROP DATABASE") ||
		!strings.Contains(out.runner.Lines()[1], "CREATE DATABASE") {
		t.Fatalf("recreate: %v: %v", out.err, out.runner.Lines())
	}
}

func TestEnvironmentOptionWorksAnywhereBeforeTheTarget(t *testing.T) {
	for _, args := range [][]string{
		{"--env", "dev", "kubernetes", "scale", "web", "3"},
		{"kubernetes", "--env=dev", "scale", "web", "3"},
		{"kubernetes", "scale", "-e", "dev", "web", "3"},
		{"kubernetes", "scale", "web", "3", "--env=dev"},
	} {
		if args[0] == "--env" {
			// Options before the command name belong to the Bash CLI.
			continue
		}

		out := invoke(t, fixtureConfig, args...)

		if out.err != nil {
			t.Fatalf("%q: %v", args, out.err)
		}

		if got := out.runner.Text(); got != "kubectl --context dev-ctx --namespace ns scale --replicas=3 deployment/web" {
			t.Errorf("%q ran %s", args, got)
		}
	}
}

func TestPassthroughKeepsToolOptions(t *testing.T) {
	for _, test := range []struct {
		args []string
		ran  string
		warn bool
	}{
		{[]string{"compose", "run", "web", "npm", "--output=json", "--env-file", "x"}, "--entrypoint npm -- app --output=json --env-file x", true},
		{[]string{"compose", "run", "web", "docker", "run", "--env", "A=1", "--env=application"}, "--entrypoint docker -- app run --env A=1 --env=application", true},
		{[]string{"compose", "run", "web", "npm", "--", "--plan", "--env", "dev"}, "--entrypoint npm -- app -- --plan --env dev", false},
		{[]string{"compose", "run", "--", "web", "npm", "--plan"}, "--entrypoint npm -- app --plan", false},
		// The shorthands are too common in tools to warn about.
		{[]string{"compose", "run", "web", "sed", "-n", "1p"}, "--entrypoint sed -- app -n 1p", false},
		{[]string{"compose", "run", "web", "grep", "-e", "x", "-o"}, "--entrypoint grep -- app -e x -o", false},
	} {
		out := invoke(t, fixtureConfig, test.args...)

		if out.err != nil {
			t.Fatalf("%q: %v", test.args, out.err)
		}

		if got := out.runner.Text(); !strings.HasSuffix(got, test.ran) {
			t.Errorf("%q ran %s", test.args, got)
		}

		if warned := strings.Contains(
			out.stderr,
			"is passed on to the command; put it before web",
		); warned != test.warn {
			t.Errorf("%q: warning %q", test.args, out.stderr)
		}
	}
}

func TestPassthroughRefusesMisplacedTaitoOptions(t *testing.T) {
	for _, test := range []struct {
		args      []string
		corrected string
	}{
		{[]string{"task", "run", "lint", "--plan"}, "taito-go task run --plan lint"},
		{[]string{"kubernetes", "exec", "web", "--plan", "ls"}, "taito-go kubernetes exec --plan web ls"},
		{[]string{"compose", "exec", "--index", "1", "web", "env", "--env", "dev"}, "taito-go compose exec --index=1 --env dev web env"},
		{[]string{"compose", "run", "web", "npm", "test", "--env=dev"}, "taito-go compose run --env=dev web npm test"},
		{[]string{"task", "run", "lint", "-e", "dev"}, "taito-go task run -e dev lint"},
		{[]string{"compose", "run", "web", "npm", "test", "-e=dev"}, "taito-go compose run -e=dev web npm test"},
	} {
		out := invoke(t, fixtureConfig, test.args...)

		var usage UsageError

		if !errors.As(out.err, &usage) ||
			!strings.Contains(out.err.Error(), "\n  "+test.corrected+"\n") {
			t.Errorf("%q: %v", test.args, out.err)
		}

		if ran := out.runner.Text(); ran != "" {
			t.Errorf("%q ran %s", test.args, ran)
		}
	}
}

func TestExitStatus(t *testing.T) {
	step := &process.StepError{
		Index:   2,
		Total:   3,
		Command: process.New("", "helm", "upgrade", "app"),
		Err:     processtest.ExitError(4),
	}

	for _, test := range []struct {
		err     error
		code    int
		message string
	}{
		{processtest.ExitError(4), 4, ""},
		{step, 4, "step 2 of 3 failed: helm upgrade app"},
		{process.Interrupted{Signal: syscall.SIGINT}, 130, ""},
		{errors.New("boom"), 1, "boom"},
	} {
		code, message := exitStatus(test.err)

		if code != test.code || message != test.message {
			t.Errorf("exitStatus(%v) = %d, %q", test.err, code, message)
		}
	}
}

func TestCompletion(t *testing.T) {
	for _, test := range []struct {
		prefix string
		want   []string
		absent []string
	}{
		{"kubernetes", []string{"kubernetes exec", "kubernetes status"}, nil},
		{"kubernetes sc", []string{"kubernetes scale"}, nil},
		{"kubernetes scale", []string{"kubernetes scale --env=dev", "kubernetes scale web"}, nil},
		{"kubernetes scale --env=d", []string{"kubernetes scale --env=dev"}, nil},
		{"kubernetes scale --env=dev w", []string{"kubernetes scale --env=dev web"}, nil},
		{"task run", []string{"task run lint"}, nil},
		{"compose down", []string{"compose down --env=dev"}, nil},
		{"kubernetes scale -e dev", []string{"kubernetes scale -e dev web"}, []string{"kubernetes scale -e dev --env=dev"}},
		{"kubernetes scale -e d", []string{"kubernetes scale -e dev"}, nil},
		{"kubernetes scale -edev w", []string{"kubernetes scale -edev web"}, nil},
		{"kubernetes scale --env", []string{"kubernetes scale --env dev"}, nil},
		{"compose logs --index 1 w", []string{"compose logs --index 1 web"}, nil},
		{"compose logs --index", nil, []string{"compose logs --index web"}},
	} {
		out := invoke(t, fixtureConfig, "-q", "autocomplete", test.prefix)

		if out.err != nil {
			t.Fatalf("%q: %v", test.prefix, out.err)
		}

		lines := strings.Split(strings.TrimSpace(out.stdout), "\n")

		for _, want := range test.want {
			found := false

			for _, line := range lines {
				found = found || line == want
			}

			if !found {
				t.Errorf("autocomplete %q lacks %q:\n%s", test.prefix, want, out.stdout)
			}
		}

		for _, unwanted := range test.absent {
			if slices.Contains(lines, unwanted) {
				t.Errorf("autocomplete %q suggests %q:\n%s", test.prefix, unwanted, out.stdout)
			}
		}
	}
}

func TestBinaryDetection(t *testing.T) {
	for value, want := range map[string]bool{"token\n": false, "tab\tand\r\n": false, "äö": false, "\x00\x01": true, "\xff": true, "\x1b[2J": true} {
		if got := binary([]byte(value)); got != want {
			t.Errorf("binary(%q) = %v", value, got)
		}
	}
}

func TestDoctorStrictChecksVersions(t *testing.T) {
	bin := t.TempDir()

	for _, name := range []string{"docker", "git", "helm", "kubectl"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("PATH", bin)
	t.Setenv("TAITO_GO_CONTAINER_RUNNER", filepath.Join(bin, "git"))

	config := fixtureConfig + "deployments:\n  helm:\n    app: {name: app, chart: chart}\n"

	for _, test := range []struct {
		helm string
		ok   bool
	}{{"v3.18.6+gabc", true}, {"v2.17.0", false}} {
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		var stdout bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("helm", "version").Returns(test.helm + "\n")
		runner.On("kubectl", "version").Returns("Client Version: v1.31.0\n")
		runner.On("docker", "compose", "version").Returns("2.29.1\n")
		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &bytes.Buffer{},
			Runner: runner,
			Dir:    directory,
		}
		err := run(context.Background(), app, []string{"doctor", "--strict"})

		if (err == nil) != test.ok {
			t.Errorf("helm %s: err = %v\n%s", test.helm, err, stdout.String())
		}

		if !strings.Contains(stdout.String(), "("+test.helm+")") {
			t.Errorf("helm %s: version missing:\n%s", test.helm, stdout.String())
		}
	}

	// Without --strict no tool runs and problems do not fail the command.
	out := invoke(
		t,
		fixtureConfig+"deployments:\n  helm:\n    app: {name: app, chart: chart}\n",
		"doctor",
	)

	if out.err != nil || len(out.runner.Calls) != 0 {
		t.Fatalf("doctor: %v, ran %s", out.err, out.runner.Text())
	}
}

func TestDoctorChecksRequiredVersions(t *testing.T) {
	bin := t.TempDir()

	for _, name := range []string{"git", "terraform", "mysql"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("PATH", bin)

	config := "version: 1\ntools:\n  versions:\n    terraform: \"1.15\"\n    mysql: \"10\"\n    helm: \"4\"\n"

	for _, test := range []struct {
		terraform string
		problems  int
	}{
		// helm is missing in both cases.
		{"Terraform v1.15.8\non darwin_arm64\n", 1},
		{"Terraform v1.16.0\n", 2},
	} {
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		var stdout bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("terraform", "version").Returns(test.terraform)
		runner.On("mysql", "--version").
			Returns("mysql  Ver 15.1 Distrib 10.11.18-MariaDB, for debian-linux-gnu\n")
		runner.On("git", "--version").Returns("git version 2.50.1\n")
		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &bytes.Buffer{},
			Runner: runner,
			Dir:    directory,
		}
		err := run(context.Background(), app, []string{"doctor", "--strict", "--output", "json"})

		if want := fmt.Sprintf(
			"doctor found %d problem(s)",
			test.problems,
		); err == nil ||
			err.Error() != want {
			t.Errorf("%q: err = %v, want %s\n%s", test.terraform, err, want, stdout.String())
		}

		var report doctorReport

		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatal(err)
		}

		tools := map[string]toolCheck{}

		for _, tool := range report.Tools {
			tools[tool.Name] = tool
		}

		if tool := tools["helm"]; tool.Path != "" || tool.Required != "4" ||
			tool.Install != installHint("helm", runtime.GOOS) ||
			tool.Install == "" {
			t.Errorf("helm: %+v", tool)
		}

		if tool := tools["mysql"]; tool.Problem != "" || tool.Required != "10" {
			t.Errorf("mysql: %+v", tool)
		}

		tool := tools["terraform"]

		if (tool.Problem == "the project requires version 1.15") != (test.problems == 2) {
			t.Errorf("terraform %q: %+v", test.terraform, tool)
		}
	}

	// Without --strict the required version is shown but not checked.
	out := invoke(t, config, "doctor")

	if out.err != nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout, "(the project requires 1.15; --strict checks it)") ||
		!strings.Contains(out.stdout, " (the project requires 4)\n") {
		t.Fatalf("doctor: %v, ran %s\n%s", out.err, out.runner.Text(), out.stdout)
	}

	// A version check that fails under --strict gets no hint to use --strict.
	{
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"),
			[]byte(config),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		var stdout bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("terraform", "version").Fails(1, "boom")
		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &bytes.Buffer{},
			Runner: runner,
			Dir:    directory,
		}
		_ = run(context.Background(), app, []string{"doctor", "--strict"})

		if strings.Contains(stdout.String(), "--strict checks it") ||
			!strings.Contains(
				stdout.String(),
				"(the project requires 1.15): version check failed",
			) {
			t.Errorf("failed version check:\n%s", stdout.String())
		}
	}

	for config, want := range map[string]string{
		"version: 1\ntools:\n  versions:\n    nginx: \"1\"\n":          `unknown tool "nginx"`,
		"version: 1\ntools:\n  versions:\n    terraform: \">=1.15\"\n": "tools.versions.terraform must be a version",
	} {
		out := invoke(t, config, "config", "validate")

		if out.err == nil || !strings.Contains(out.stderr+out.err.Error(), want) {
			t.Errorf("config validate: %v\n%s", out.err, out.stderr)
		}
	}
}

func TestInstallHints(t *testing.T) {
	if got := installHint("psql", "darwin"); got != "brew install libpq" {
		t.Errorf("psql on macOS: %q", got)
	}

	if got := installHint("psql", "linux"); got != "https://www.postgresql.org/download/" {
		t.Errorf("psql on Linux: %q", got)
	}

	if got := installHint("bash", "linux"); got != "" {
		t.Errorf("bash: %q", got)
	}
}

func TestVerboseTracesTheInjectedRunner(t *testing.T) {
	out := invoke(t, fixtureConfig, "kubernetes", "scale", "--env", "local", "-v", "web", "3")

	if out.err != nil {
		t.Fatal(out.err)
	}

	if len(out.runner.Calls) != 1 || !strings.Contains(out.stderr, "kubectl --context ctx") {
		t.Fatalf("ran %v, stderr %q", out.runner.Lines(), out.stderr)
	}
}

func TestReportAlignsValues(t *testing.T) {
	var out bytes.Buffer

	report := newReport(&out)
	report.text("Heading")
	report.line("Short", "a\tb")
	report.line("A longer label", 1)

	if err := report.flush(); err != nil {
		t.Fatal(err)
	}

	if want := "Heading\nShort           a\tb\nA longer label  1\n"; out.String() != want {
		t.Fatalf("report:\n%q\nwant\n%q", out.String(), want)
	}
}

func TestPluginTasksFollowEnvironments(t *testing.T) {
	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml": "version: 1\nplugins: [{path: acme.yaml, environments: [dev]}]\nenvironments: {dev: {}, prod: {}}\n",
		"acme.yaml":  "version: 1\nname: acme\ntasks: {seed: {command: [pwd]}}\n",
	} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	invokeIn := func(args ...string) result {
		var stdout, stderr bytes.Buffer

		runner := &processtest.Runner{}
		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}
		err := run(context.Background(), app, args)

		return result{stdout.String(), stderr.String(), err, runner}
	}

	for environment, listed := range map[string]bool{"dev": true, "prod": false} {
		for _, args := range [][]string{{"task", "list"}, {"config", "explain"}} {
			out := invokeIn(append(args, "--env="+environment)...)

			if out.err != nil || strings.Contains(out.stdout, "acme.seed") != listed {
				t.Errorf("%s %v: %q, %v", environment, args, out.stdout, out.err)
			}
		}
	}

	out := invokeIn("task", "run", "--env=prod", "acme.seed")

	if want := `task "acme.seed" is from plugin acme, which is not enabled in prod; it is enabled in dev`; out.err == nil ||
		out.err.Error() != want ||
		len(out.runner.Calls) != 0 {
		t.Fatalf("error %v, ran %v", out.err, out.runner.Lines())
	}

	if out := invokeIn("config", "validate"); out.err != nil {
		t.Fatal(out.err)
	}
}

func TestVersionAndExtensionMigrateNeedNoRuntime(t *testing.T) {
	// The test binary is not in a checkout's bin/, and this names no runtime.
	t.Setenv("TAITO_LEGACY_ROOT", filepath.Join(t.TempDir(), "missing"))

	if out := invoke(
		t, "", "version", "--notes",
	); out.err != nil || !strings.HasPrefix(out.stdout, "# Release notes") {
		t.Errorf("notes %q: %v", out.stdout, out.err)
	}

	// taito version prints the stamped version, as taito --version does,
	// not the newest heading of the changelog.
	stamped := runtimeVersion
	runtimeVersion = "9.8.7"

	t.Cleanup(func() { runtimeVersion = stamped })

	if out := invoke(t, "", "version"); out.err != nil || out.stdout != "9.8.7\n" {
		t.Errorf("version %q: %v", out.stdout, out.err)
	}

	var report struct{ Version string }

	out := invoke(t, "", "version", "--output", "json")

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&report,
	); err != nil || out.err != nil ||
		report.Version != "9.8.7" {
		t.Errorf("version json %+v: %v", report, out.err)
	}

	plugin := filepath.Join(t.TempDir(), "acme")
	writeFile(t, filepath.Join(plugin, "env-apply-25"), "#!/bin/bash -e\ntaito::call_next \"$@\"\n")

	out = invoke(t, "", "extension", "migrate", filepath.Dir(plugin))

	// The anchors come from the Go steps of the built-in plugins, which
	// need no runtime.
	if out.err != nil || !strings.Contains(out.stdout, "name: acme") ||
		!strings.Contains(out.stdout, "after: generate-secrets/secrets.generate") {
		t.Errorf("migrate %q %q: %v", out.stdout, out.stderr, out.err)
	}
}

const legacyComposeConfig = `version: 1
compose:
  files: [docker-compose.yaml]
legacy:
  project: demo
  variables:
    taito_default_password: local-default-pw
    db_database_name: demo_dev
environments:
  dev: {}
  local:
    legacy:
      variables:
        db_database_name: demo_local
`

func TestComposeGetsLegacyVariables(t *testing.T) {
	out := invoke(t, legacyComposeConfig, "compose", "start", "--detach", "--env", "local")

	// The check of the variables gets the same variables as up.
	if out.err != nil || len(out.runner.Calls) != 2 ||
		out.runner.Calls[0].Label != "docker compose config" ||
		!slices.Equal(out.runner.Calls[0].Inherited, out.runner.Calls[1].Inherited) {
		t.Fatalf("error %v, calls %s", out.err, out.runner.Text())
	}

	call := out.runner.Calls[1]

	for _, want := range []string{"taito_project=demo", "db_database_name=demo_local", "taito_default_password=local-default-pw"} {
		if !slices.Contains(call.Inherited, want) {
			t.Errorf("compose lacks %q: %q", want, call.Inherited)
		}
	}

	for _, want := range []string{"taito_env=local", "taito_target_env=local", "dockerfile=Dockerfile"} {
		if !slices.Contains(call.Environment, want) {
			t.Errorf("compose lacks %q: %q", want, call.Environment)
		}
	}

	// Every action gets the same variables: Compose interpolates the file
	// on each. Without --env they are those of local.
	out = invoke(t, legacyComposeConfig, "compose", "logs", "web")

	if out.err != nil || len(out.runner.Calls) != 1 ||
		!slices.Contains(out.runner.Calls[0].Inherited, "db_database_name=demo_local") ||
		!slices.Contains(out.runner.Calls[0].Environment, "taito_env=local") {
		t.Fatalf("error %v, calls %+v", out.err, out.runner.Calls)
	}
}

// TestComposeRunsInLocalOrOnAServer checks that an environment without
// compose.host is refused: dev of legacyComposeConfig sets none.
func TestComposeRunsInLocalOrOnAServer(t *testing.T) {
	actions := [][]string{
		{
			"start",
			"--detach",
		},
		{"restart"},
		{"stop"},
		{"status"},
		{"recreate", "web"},
		{"exec", "web", "env"},
		{"run", "web", "env"},
		{"shell", "web"},
		{"logs", "web"},
		{"copy-to", "web", "a", "b"},
		{"copy-from", "web", "a", "b"},
		{"down"},
		{"copy-secrets"},
	}

	for _, action := range actions {
		for _, plan := range []bool{false, true} {
			args := []string{"compose", action[0], "--env", "dev"}

			if plan {
				args = append(args, "--plan")
			}

			out := invoke(t, legacyComposeConfig, append(args, action[1:]...)...)

			var usage UsageError

			if !errors.As(out.err, &usage) || usage.ExitCode() != 2 || len(out.runner.Calls) != 0 ||
				out.stdout != "" ||
				out.err.Error() != "compose commands run in local, or in an environment with compose.host; leave out --env dev, "+
					"set environments.dev.compose.host to run Compose on a server over SSH, or use the kubernetes or cloud-run commands for dev" {
				t.Errorf(
					"%q: error %v, stdout %q, calls %s",
					args,
					out.err,
					out.stdout,
					out.runner.Text(),
				)
			}
		}
	}

	// Without --env and with --env local nothing changes.
	for _, args := range [][]string{{"compose", "status"}, {"compose", "status", "--env", "local"}} {
		if out := invoke(
			t,
			legacyComposeConfig,
			args...); out.err != nil ||
			len(out.runner.Calls) != 1 {
			t.Errorf("%q: error %v, calls %s", args, out.err, out.runner.Text())
		}
	}
}

func TestComposePlanHidesLegacyVariables(t *testing.T) {
	out := invoke(t, legacyComposeConfig, "compose", "start", "--plan", "--env", "local")

	if out.err != nil || len(out.runner.Calls) != 0 {
		t.Fatalf("error %v, calls %s", out.err, out.runner.Text())
	}

	for _, want := range []string{"# Variables", "more from taito.yaml, values not shown", "taito_env=local taito_target_env=local dockerfile=Dockerfile"} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	out = invoke(
		t,
		legacyComposeConfig,
		"compose",
		"start",
		"--plan",
		"--env",
		"local",
		"--output",
		"json",
	)

	var plan struct {
		InheritedVariables []string `json:"inheritedVariables"`

		Steps []struct {
			Environment []string `json:"environment"`
		} `json:"steps"`
	}

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || len(plan.Steps) != 1 {
		t.Fatalf("json plan %q: %v", out.stdout, err)
	}

	if !slices.Contains(plan.InheritedVariables, "taito_default_password") ||
		!slices.Contains(plan.InheritedVariables, "db_database_name") ||
		!slices.Contains(plan.Steps[0].Environment, "taito_env=local") {
		t.Errorf("json plan %+v", plan)
	}

	if strings.Contains(out.stdout, "local-default-pw") ||
		strings.Contains(out.stdout, "demo_local") {
		t.Errorf("json plan prints values of taito.yaml:\n%s", out.stdout)
	}
}

func TestComposeWithoutLegacySectionGetsNoLegacyVariables(t *testing.T) {
	out := invoke(t, fixtureConfig, "compose", "start", "--detach")

	if out.err != nil || len(out.runner.Calls) != 2 {
		t.Fatalf("error %v, calls %s", out.err, out.runner.Text())
	}

	// Only the TAITO_* values, whose names the plan counts.
	want := []string{"TAITO_COMPOSE_PROJECT=demo", "TAITO_ENV=local", "TAITO_NAMESPACE=ns"}

	if call := out.runner.Calls[1]; call.Environment != nil ||
		!slices.Equal(call.Inherited, want) {
		t.Errorf("compose environment %q, inherited %q", call.Environment, call.Inherited)
	}

	out = invoke(t, fixtureConfig, "compose", "start", "--plan")

	if !strings.Contains(out.stdout, "# Variables      3 from taito.yaml") ||
		strings.Contains(out.stdout, "taito_env") {
		t.Errorf("plan:\n%s", out.stdout)
	}
}

func TestDoctorNamesMissingGcloudComponents(t *testing.T) {
	bin := t.TempDir()

	for _, name := range []string{"docker", "git", "gcloud", "kubectl"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("TAITO_GO_CONTAINER_RUNNER", filepath.Join(bin, "git"))

	config := fixtureConfig + "cloudRun:\n  project: p\n  region: r\n  targets: {web: web}\n"

	for installed, want := range map[string]string{
		"core\nbeta\n":                "gcloud components install log-streaming",
		"core\n":                      "gcloud components install beta log-streaming",
		"core\nbeta\nlog-streaming\n": "",
		"":                            "",
	} {
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "taito.yaml"), []byte(config), 0o600,
		); err != nil {
			t.Fatal(err)
		}

		var stdout bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("gcloud", "version").Returns("Google Cloud SDK 579.0.0\n")
		runner.On("kubectl", "version").Returns("Client Version: v1.31.0\n")
		runner.On("docker", "compose", "version").Returns("2.29.1\n")
		runner.On("gcloud", "components", "list").Returns(installed)
		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &bytes.Buffer{},
			Runner: runner,
			Dir:    directory,
		}

		// The note does not fail the check.
		if err := run(context.Background(), app, []string{"doctor", "--strict"}); err != nil {
			t.Errorf("components %q: %v\n%s", installed, err, stdout.String())
		}

		found := strings.Contains(stdout.String(), "gcloud components install")

		if found != (want != "") || !strings.Contains(stdout.String(), want) {
			t.Errorf("components %q: want %q in:\n%s", installed, want, stdout.String())
		}
	}
}
