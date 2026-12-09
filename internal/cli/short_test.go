package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const shortConfig = `version: 1
tasks:
  test:
    command: [npm, test]
  test-server:
    command: [npm, run, test:server]
  seed:
    command: [./seed.sh]
compose:
  targets:
    server: api
databases:
  main:
    dialect: postgres
    host: 127.0.0.1
    name: demo
    user: demo
environments:
  dev:
    kubernetes:
      context: dev-ctx
      namespace: demo-dev
      targets:
        server:
          selector: app=server
  prod:
    cloudRun:
      project: demo-prod
      region: europe-north1
      targets:
        server: demo-server
`

// shortApp returns an app in a project with config and the other files.
func shortApp(t *testing.T, config string, files ...string) *App {
	t.Helper()

	directory := t.TempDir()

	for _, name := range append(files, "taito.yaml") {
		content := ""

		if name == "taito.yaml" {
			content = config
		}

		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return &App{Dir: directory}
}

func TestShortCommands(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"start", "compose start"},
		{"start --detach --clean", "compose start --detach --clean"},
		{"start:server", "compose start server"},
		{"stop", "compose stop"},
		{"down --volumes", "compose down --volumes"},
		{"restart:server", "compose restart server"},
		{"restart:server:local", "compose restart server"},
		{"logs:server", "compose logs server"},
		{"exec:server npm run lint -- --fix", "compose exec server npm run lint -- --fix"},
		{"status", "compose status"},
		// With an environment, the platform that has the target there.
		{"restart:server:dev", "kubernetes restart --env dev server"},
		{"restart:server:dev 1", "kubernetes restart --env dev server 1"},
		{"logs:server:dev", "kubernetes logs --env dev server"},
		{"exec:server:dev env", "kubernetes exec --env dev server env"},
		{"status:dev", "kubernetes status --env dev"},
		{"logs:server:prod", "cloud-run logs --env prod server"},
		{"restart:prod", "cloud-run restart --env prod"},
		{"shell:server:prod", "cloud-run shell --env prod server"},
		// The environment of --env chooses the platform too.
		{"--env dev logs:server", "--env dev kubernetes logs server"},
		{"-ne prod status", "-ne prod cloud-run status"},
		// Databases; the only one needs no name.
		{"db recreate", "database recreate main"},
		{"db connect:dev", "database connect --env dev main"},
		{"db dump:main:dev out.sql", "database dump --env dev main out.sql"},
		{"db deploy:dev", "database migrate deploy --env dev main"},
		{"db add users", "database migrate add main users"},
		{"-v --plan db proxy:dev 5433", "-v --plan database proxy --env dev main 5433"},
		// Tasks of the project; a target is part of the name or an argument.
		{"test", "task run test"},
		{"test --watch", "task run test --watch"},
		{"test:server", "task run test-server"},
		{"test:client", "task run test client"},
		{"test:server:dev suite", "task run --env dev test-server suite"},
		{"seed:dev", "task run --env dev seed"},
		{"--env dev seed", "--env dev task run seed"},
	} {
		app := shortApp(t, shortConfig)
		got, translated, err := app.shortCommand(newRoot(app), strings.Fields(test.args))

		if err != nil || !translated || strings.Join(got, " ") != test.want {
			t.Errorf("%q: %q, %v, %v; want %q", test.args, strings.Join(got, " "), translated, err, test.want)
		}
	}
}

func TestShortCommandErrors(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"start:dev", "takes no environment"},
		{"down:server", "takes no target"},
		{"restart:nope:dev", `"nope" is not a target of kubernetes or cloudRun`},
		{"logs:server:dev:prod", "names two environments"},
		{"logs:server:worker:dev", `"worker" is not an environment of the project (local, dev, prod)`},
		{"logs::dev", "empty part"},
		{"status:server:dev", "use taito status:dev"},
		{"exec:server:prod env", "no exec for Cloud Run"},
		{"--env dev logs:server:dev", "select the environment once"},
		{"init --clean", "has no task init"},
		{"unit:server", "has no task unit"},
		{"test:a:b", `"b" is not an environment`},
	} {
		app := shortApp(t, shortConfig)
		_, translated, err := app.shortCommand(newRoot(app), strings.Fields(test.args))

		if !translated || err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: %v, %v; want %q", test.args, translated, err, test.want)
		}
	}

	// Several databases need a name.
	several := strings.Replace(shortConfig, "environments:", "  reports:\n    dialect: mysql\n    host: 127.0.0.1\n    name: reports\n    user: reports\nenvironments:", 1)
	app := shortApp(t, several)

	if _, _, err := app.shortCommand(newRoot(app), []string{"db", "connect:dev"}); err == nil || !strings.Contains(err.Error(), "taito db connect:main:dev") {
		t.Errorf("db connect with two databases: %v", err)
	}
}

// Other commands, and the projects that the compatibility runtime runs
// with their plugins, are left alone.
func TestShortCommandsLeaveTheRest(t *testing.T) {
	for _, args := range []string{"deploy:server", "db details", "db", "db:dev", "auth:dev", "zone:a:b", "open client", "compose start", "--help", ""} {
		app := shortApp(t, shortConfig)

		if got, translated, err := app.shortCommand(newRoot(app), strings.Fields(args)); translated || err != nil {
			t.Errorf("%q: %q, %v", args, got, err)
		}
	}

	for name, app := range map[string]*App{
		"a legacy section":    shortApp(t, shortConfig+"legacy:\n  plugins: [docker-compose]\n"),
		"a taito-config.sh":   shortApp(t, shortConfig, "taito-config.sh"),
		"no taito.yaml":       {Dir: t.TempDir()},
		"a broken taito.yaml": shortApp(t, "version: 1\nnope: true\n"),
	} {
		if got, translated, err := app.shortCommand(newRoot(app), []string{"start"}); translated || err != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}
}

func TestShortCommandRuns(t *testing.T) {
	out := invoke(t, shortConfig, "--plan", "restart:server")

	if out.err != nil || !strings.Contains(out.stdout, "docker compose restart api") {
		t.Fatalf("restart:server: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, shortConfig, "--plan", "db", "connect:dev")

	if out.err != nil || !strings.Contains(out.stdout, "# Environment    dev") || !strings.Contains(out.stdout, "psql -h 127.0.0.1") {
		t.Fatalf("db connect:dev: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(t, shortConfig, "--plan", "test:server", "--", "--bail"); out.err != nil || !strings.Contains(out.stdout, "npm run test:server -- --bail") {
		t.Fatalf("test:server: %v\n%s", out.err, out.stdout)
	}

	// The help of a short command is that of its Go command.
	if out = invoke(t, shortConfig, "start", "--help"); out.err != nil || !strings.Contains(out.stdout, "Usage: taito compose start [SERVICE]") {
		t.Fatalf("start --help: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(t, "", "--help"); !strings.Contains(out.stdout, "Short commands") {
		t.Fatalf("root help: %s", out.stdout)
	}
}
