package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const shortConfig = `version: 1
links:
  app:
    url: http://localhost:8080
secrets:
  api-key: {google: {project: demo, name: api-key}}
  session: {google: {project: demo, name: session}}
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
		{"--env local restart:server", "--env local compose restart server"},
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
		// Environments and secrets.
		{"env apply:dev", "environment apply --env dev"},
		{"env apply:dev --dry-run", "environment apply --env dev --dry-run"},
		{"--env dev env info", "--env dev environment info"},
		{"secret show:dev api-key", "secret read --env dev api-key"},
		{"secret update:dev api-key --file key.txt", "secret write --env dev api-key --file key.txt"},
		{"secret rotate:dev session", "secret generate --replace --env dev session"},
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
			t.Errorf(
				"%q: %q, %v, %v; want %q",
				test.args,
				strings.Join(got, " "),
				translated,
				err,
				test.want,
			)
		}
	}
}

func TestShortCommandErrors(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"start:dev", "takes no other environment"},
		{"down:server", "takes no target"},
		{"restart:nope:dev", `"nope" is not a target of kubernetes or cloudRun`},
		{"logs:server:dev:prod", "names two environments"},
		{"logs:server:worker:dev", `"worker" is not an environment of the project (local, dev, prod)`},
		{"logs::dev", "empty part"},
		{"status:server:dev", "use taito-go status:dev"},
		{"exec:server:prod env", "no exec for Cloud Run"},
		{"--env dev logs:server:dev", "select the environment once"},
		{"env apply:server:dev", "env apply takes an environment and no target"},
		{"secret show:dev", "name the secret, as in taito-go secret show:dev api-key; the secrets are api-key, session"},
		{"auth:dev", "sign in with the tool of the provider"},
		{"init --clean", "has no task init"},
		{"unit:server", "has no task unit"},
		{"test:a:b", `"b" is not an environment`},
		{"env merge:dev", "merge the branch of one environment into the next with git"},
		{"secret export:dev", "taito-go secret read --env ENV NAME > FILE"},
		{"secret copy:dev", "taito-go secret read --env SOURCE NAME | taito-go secret write --env TARGET NAME"},
		{"trouble", "run taito-go doctor"},
	} {
		app := shortApp(t, shortConfig)
		_, translated, err := app.shortCommand(newRoot(app), strings.Fields(test.args))

		if !translated || err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: %v, %v; want %q", test.args, translated, err, test.want)
		}
	}

	// Several databases need a name.
	several := strings.Replace(
		shortConfig,
		"environments:",
		"  reports:\n    dialect: mysql\n    host: 127.0.0.1\n    name: reports\n    user: reports\nenvironments:",
		1,
	)
	app := shortApp(t, several)

	if _, _, err := app.shortCommand(
		newRoot(app),
		[]string{"db", "connect:dev"},
	); err == nil ||
		!strings.Contains(err.Error(), "taito-go db connect:main:dev") {
		t.Errorf("db connect with two databases: %v", err)
	}
}

// Other commands, and the projects that the compatibility runtime runs
// with their plugins, are left alone.
func TestShortCommandsLeaveTheRest(t *testing.T) {
	for _, args := range []string{"deploy:server", "db details", "db", "db:dev", "env", "zone:a:b", "open client", "compose start", "--help", ""} {
		app := shortApp(t, shortConfig)

		if got, translated, err := app.shortCommand(
			newRoot(app),
			strings.Fields(args),
		); translated ||
			err != nil {
			t.Errorf("%q: %q, %v", args, got, err)
		}
	}

	for name, app := range map[string]*App{
		"a legacy section":    shortApp(t, shortConfig+"legacy:\n  plugins: [docker-compose]\n"),
		"a taito-config.sh":   shortApp(t, shortConfig, "taito-config.sh"),
		"no taito.yaml":       {Dir: t.TempDir()},
		"a broken taito.yaml": shortApp(t, "version: 1\nnope: true\n"),
	} {
		if got, translated, err := app.shortCommand(
			newRoot(app),
			[]string{"start"},
		); translated ||
			err != nil {
			t.Errorf("%s: %q, %v", name, got, err)
		}
	}

	// A taito-config.sh in a directory below taito.yaml is nearer.
	app := shortApp(t, shortConfig)
	nested := filepath.Join(app.Dir, "nested")

	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(nested, "taito-config.sh"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	app.Dir = nested

	if got, translated, err := app.shortCommand(
		newRoot(app),
		[]string{"start"},
	); translated ||
		err != nil {
		t.Errorf("a nearer taito-config.sh: %q, %v", got, err)
	}
}

// A project task of a retired 1.x name runs as the task.
func TestShortRetiredNameRunsATask(t *testing.T) {
	app := shortApp(
		t,
		strings.Replace(
			shortConfig,
			"  seed:",
			"  trouble:\n    command: [./trouble.sh]\n  seed:",
			1,
		),
	)
	got, translated, err := app.shortCommand(newRoot(app), []string{"trouble"})

	if !translated || err != nil || strings.Join(got, " ") != "task run trouble" {
		t.Fatalf("trouble: %q, %v, %v", got, translated, err)
	}
}

func TestShortCommandRuns(t *testing.T) {
	out := invoke(t, shortConfig, "--plan", "restart:server")

	if out.err != nil || !strings.Contains(out.stdout, "docker compose restart api") {
		t.Fatalf("restart:server: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, shortConfig, "--plan", "db", "connect:dev")

	if out.err != nil || !strings.Contains(out.stdout, "# Environment    dev") ||
		!strings.Contains(out.stdout, "psql -h 127.0.0.1") {
		t.Fatalf("db connect:dev: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(
		t, shortConfig, "--plan", "test:server", "--", "--bail",
	); out.err != nil || !strings.Contains(out.stdout, "npm run test:server -- --bail") {
		t.Fatalf("test:server: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(
		t, shortConfig, "--plan", "open", "app:dev",
	); out.err != nil || !strings.Contains(out.stdout, "http://localhost:8080") {
		t.Fatalf("open app:dev: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(
		t, shortConfig, "--plan", "secret", "show:dev", "api-key",
	); out.err != nil ||
		!strings.Contains(out.stdout, "secrets versions access latest --secret=api-key") {
		t.Fatalf("secret show:dev: %v\n%s", out.err, out.stdout)
	}

	// The help of a short command is that of its Go command.
	if out = invoke(
		t, shortConfig, "start", "--help",
	); out.err != nil || !strings.Contains(out.stdout, "Usage: taito-go compose start [SERVICE]") {
		t.Fatalf("start --help: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(t, "", "--help"); !strings.Contains(out.stdout, "Short commands") {
		t.Fatalf("root help: %s", out.stdout)
	}
}

func TestShortOpen(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"open app:dev", "open --env dev app"},
		{"open app:local", "open app"},
		{"-n open app:prod", "-n open --env prod app"},
		// Left for the open command to report.
		{"open app", "open app"},
		{"open app:nope", "open app:nope"},
		{"--env dev open app:prod", "--env dev open app:prod"},
		{"links", "links"},
	} {
		app := shortApp(t, shortConfig)

		got := strings.Join(app.shortOpen(newRoot(app), strings.Fields(test.args)), " ")

		if got != test.want {
			t.Errorf("%q: %q; want %q", test.args, got, test.want)
		}
	}

	// The compatibility runtime opens the links of a project that it runs.
	app := shortApp(t, shortConfig+"legacy:\n  plugins: [links-global]\n")

	got := strings.Join(app.shortOpen(newRoot(app), []string{"open", "app:dev"}), " ")

	if got != "open app:dev" {
		t.Errorf("a legacy section: %q", got)
	}
}

func TestShortCompletion(t *testing.T) {
	for prefix, want := range map[string][]string{
		"": {
			"start", "start:server", "down", "restart:server", "restart:server:dev", "restart:server:prod",
			"status:dev", "status:prod", "restart:prod", "logs:server:dev", "exec:server:dev", "seed", "seed:dev", "test-server",
		},
		"db":         {"db connect", "db connect:dev", "db add", "db recreate:prod"},
		"env":        {"env apply:dev", "env info:prod"},
		"secret":     {"secret show:dev", "secret show:dev api-key", "secret rotate:prod session"},
		"secret sho": {"secret show:dev session"},
		"open":       {"open app:dev", "open app:prod", "open app"},
	} {
		out := invoke(t, shortConfig, "-q", "autocomplete", prefix)
		lines := strings.Split(strings.TrimSpace(out.stdout), "\n")

		for _, line := range want {
			if out.err != nil || !slices.Contains(lines, line) {
				t.Errorf("autocomplete %q lacks %q: %v\n%s", prefix, line, out.err, out.stdout)
			}
		}

		for _, line := range []string{"start:server:dev", "down:server", "exec:server:prod", "status:server:dev", "logs:prod", "env apply", "secret show"} {
			if slices.Contains(lines, line) {
				t.Errorf("autocomplete %q suggests %q", prefix, line)
			}
		}
	}

	out := invoke(t, shortConfig, "-q", "descriptions", "restart")

	if !strings.Contains(out.stdout, "restart:server:dev") ||
		!strings.Contains(out.stdout, "# Short for taito-go kubernetes restart") {
		t.Errorf("descriptions: %s", out.stdout)
	}

	// A project that the compatibility runtime runs gets its own.
	if out = invoke(
		t, shortConfig+"legacy:\n  plugins: [docker-compose]\n", "-q", "autocomplete", "restart",
	); strings.Contains(out.stdout, "restart:server") {
		t.Errorf("a legacy section: %s", out.stdout)
	}
}

// An environment with compose.host offers every short command of Compose,
// with its Compose targets; one without it offers none of the local ones.
func TestShortCompletionOfAComposeServer(t *testing.T) {
	out := invoke(t, remoteComposeConfig, "-q", "autocomplete", "")
	lines := strings.Split(strings.TrimSpace(out.stdout), "\n")

	for _, want := range []string{
		"start:prod", "stop:prod", "down:prod", "restart:prod", "status:prod", "logs:web:prod", "exec:web:prod",
		"shell:web:prod", "start:web:prod", "stop:web:prod",
	} {
		if out.err != nil || !slices.Contains(lines, want) {
			t.Errorf("lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	for _, unwanted := range []string{"start:dev", "down:dev", "logs:web:dev", "down:web:prod", "status:dev"} {
		if slices.Contains(lines, unwanted) {
			t.Errorf("suggests %q", unwanted)
		}
	}

	out = invoke(t, remoteComposeConfig, "-q", "descriptions", "down")

	if !strings.Contains(out.stdout, "down:prod") ||
		!strings.Contains(out.stdout, "# Short for taito-go compose down") {
		t.Errorf("descriptions: %s", out.stdout)
	}
}

// The directory of the binary comes first on PATH when it has a taito
// launcher, so that the commands that taito starts call this version.
func TestPreferOwnLauncher(t *testing.T) {
	root := t.TempDir()
	directory := filepath.Join(root, "bin")
	binary := filepath.Join(directory, rootName)
	runtime := filepath.Join(root, "legacy", "src", "taito")
	path := "/usr/bin" + string(os.PathListSeparator) + "/bin"

	run := func(binary, initial string) string {
		preferOwnLauncher(
			func() (string, error) { return binary, nil },
			func(string) string { return initial },
			func(_, value string) error { initial = value; return nil },
		)

		return initial
	}

	for _, file := range []string{binary, filepath.Join(directory, "other"), runtime} {
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		//nolint:gosec // an executable of the fixture
		if err := os.WriteFile(file, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	resolved, err := filepath.EvalSymlinks(directory)

	if err != nil {
		t.Fatal(err)
	}

	want := resolved + string(os.PathListSeparator) + path

	if got := run(binary, path); got != want {
		t.Errorf("in a bundle: %s", got)
	}

	if got := run(binary, want); got != want {
		t.Errorf("already first: %s", got)
	}

	// A link to the binary, as activate-preview makes, counts as the binary.
	link := filepath.Join(t.TempDir(), rootName)

	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}

	if got := run(link, path); got != want {
		t.Errorf("through a link: %s", got)
	}

	// A binary of another name, such as one that go run builds, or one
	// without the compatibility runtime beside it, leaves PATH alone.
	if got := run(filepath.Join(directory, "other"), path); got != path {
		t.Errorf("another name: %s", got)
	}

	if err := os.Remove(runtime); err != nil {
		t.Fatal(err)
	}

	if got := run(binary, path); got != path {
		t.Errorf("without the runtime: %s", got)
	}
}
