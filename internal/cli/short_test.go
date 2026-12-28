package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/shortform"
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
deployments:
  workflows:
    app:
      - task: seed
environments:
  dev:
    kubernetes:
      context: dev-ctx
      namespace: demo-dev
      targets:
        server:
          selector: app=server
  "pr-*":
    extends: dev
  prod:
    cloudRun:
      project: demo-prod
      region: europe-north1
      targets:
        server: demo-server
`

// shortApp returns an app in a project with config.
func shortApp(t *testing.T, config string) *App {
	t.Helper()

	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	return &App{Dir: directory}
}

// pendingCommand reports whether a command that a pending row of the
// table names is still missing. The tests of what such a form does until
// then are skipped once the command exists.
func pendingCommand(command string) bool {
	return findCommand(newRoot(&App{}), strings.Fields(command)) == nil
}

func TestShortCommands(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"start", "compose start"},
		{"start --detach --clean", "compose start --detach --clean"},
		{"start:server", "compose start server"},
		{"stop", "compose stop"},
		// In a remote environment stop takes the deployment down, like down.
		{"stop:dev", "environment down --env dev"},
		{"stop:prod --yes", "environment down --env prod --yes"},
		{"down:dev", "environment down --env dev"},
		{"--env pr-3 stop", "--env pr-3 environment down"},
		{"clean:server", "compose recreate server"},
		{"clean:server --build", "compose recreate --build server"},
		{"down --volumes", "compose down --volumes"},
		{"restart:server", "compose restart server"},
		{"restart:server:local", "compose restart --env local server"},
		{"--env local restart:server", "--env local compose restart server"},
		{"logs:server", "compose logs server"},
		{"exec:server npm run lint -- --fix", "compose exec server npm run lint -- --fix"},
		{"status", "compose status"},
		{"copy to:server ./a /tmp/a", "compose copy-to server ./a /tmp/a"},
		{"copy-from:server /tmp/a ./a", "compose copy-from server /tmp/a ./a"},
		// With an environment, the platform that has the target there.
		{"restart:server:dev", "kubernetes restart --env dev server"},
		{"restart:server:dev 1", "kubernetes restart --env dev server 1"},
		{"logs:server:dev", "kubernetes logs --env dev server"},
		{"exec:server:dev env", "kubernetes exec --env dev server env"},
		{"status:dev", "kubernetes status --env dev"},
		{"logs:server:prod", "cloud-run logs --env prod server"},
		{"restart:prod", "cloud-run restart --env prod"},
		{"shell:server:prod", "cloud-run shell --env prod server"},
		{"kill:server:dev", "kubernetes restart --env dev server"},
		{"copy to:server:dev 1 ./a /tmp/a", "kubernetes copy-to --env dev server 1 ./a /tmp/a"},
		{"copy from:server:dev /tmp/a ./a", "kubernetes copy-from --env dev server /tmp/a ./a"},
		{"forward:server:dev 9000:8080", "kubernetes forward --env dev server 9000:8080"},
		{"show:server:dev", "kubernetes show --env dev server"},
		{"edit:server:dev", "kubernetes edit --env dev server"},
		{"scale:server:dev 3", "kubernetes scale --env dev server 3"},
		// A name that a pattern matches is an environment.
		{"logs:server:pr-12", "kubernetes logs --env pr-12 server"},
		{"status:pr-7", "kubernetes status --env pr-7"},
		// The environment and the target in the other order.
		{"logs:dev:server", "kubernetes logs --env dev server"},
		// The environment of --env chooses the platform too.
		{"--env dev logs:server", "--env dev kubernetes logs server"},
		{"-ne prod status", "-ne prod cloud-run status"},
		// Databases; the only one needs no name.
		{"db recreate", "database recreate main"},
		{"db connect:dev", "database connect --env dev main"},
		{"db dump:main:dev out.sql", "database dump --env dev main out.sql"},
		{"db deploy:dev", "database migrate deploy --env dev main"},
		{"db add users", "database migrate add main users"},
		{"db users:dev", "database users --env dev main"},
		{"-v --plan db proxy:dev 5433", "-v --plan database proxy --env dev main 5433"},
		// The words of a form joined with a hyphen, as scripts write them.
		{"db-deploy:dev", "database migrate deploy --env dev main"},
		{"db-recreate", "database recreate main"},
		{"db-connect:main:dev", "database connect --env dev main"},
		{"deployment-deploy:dev 1.2.3", "deploy --env dev --image-tag 1.2.3 app"},
		{"env-apply:dev", "environment apply --env dev"},
		// Environments and deployment.
		{"env apply:dev", "environment apply --env dev"},
		{"env apply:dev --dry-run", "environment apply --env dev --dry-run"},
		{"--env dev env info", "--env dev environment info"},
		{"deploy:dev", "deploy --env dev app"},
		{"deploy:dev 1.2.3", "deploy --env dev --image-tag 1.2.3 app"},
		{"deploy:dev --dry-run 1.2.3", "deploy --env dev --dry-run --image-tag 1.2.3 app"},
		{"deploy:dev --image-tag 1.2.3", "deploy --env dev app --image-tag 1.2.3"},
		// The value of an option is not the tag.
		{"deploy:dev --values a.yaml 1.2.3", "deploy --env dev --image-tag 1.2.3 app --values a.yaml"},
		{"deploy:dev 1.2.3 --values a.yaml", "deploy --env dev --image-tag 1.2.3 app --values a.yaml"},
		{"deploy:dev --values=a.yaml 1.2.3", "deploy --env dev --image-tag 1.2.3 app --values=a.yaml"},
		{"deploy:app:dev", "deploy --env dev app"},
		{"deployment deploy:dev", "deploy --env dev app"},
		{"deployment deploy:pr-3 sha-1", "deploy --env pr-3 --image-tag sha-1 app"},
		// Secrets, links and the configuration.
		{"secret show:dev api-key", "secret read --env dev api-key"},
		{"secret update:dev api-key", "secret generate --replace --env dev api-key"},
		{"secret-update api-key", "secret generate --replace api-key"},
		// Without an environment too, though secret is a group of commands.
		{"secret show api-key", "secret read api-key"},
		{"secret update api-key", "secret generate --replace api-key"},
		{"--env dev secret rotate session", "--env dev secret generate --replace session"},
		{"secret rotate:dev session", "secret generate --replace --env dev session"},
		{"open:app:dev", "open --env dev app"},
		{"config:dev", "config explain --env dev"},
		{"config:dev --output json", "config explain --env dev --output json"},
		// A command of the long form takes the address too.
		{"database connect:main:dev", "database connect --env dev main"},
		{"database migrate deploy:main:dev", "database migrate deploy --env dev main"},
		{"kubernetes logs:server:dev 1", "kubernetes logs --env dev server 1"},
		{"compose logs:server", "compose logs server"},
		{"environment apply:dev --dry-run", "environment apply --env dev --dry-run"},
		{"config explain:dev", "config explain --env dev"},
		{"links:dev", "links --env dev"},
		{"secret read:api-key:dev", "secret read --env dev api-key"},
		// Tasks of the project; a target is part of the name or an argument.
		{"test", "task run test"},
		{"test --watch", "task run test --watch"},
		{"test:server", "task run test-server"},
		{"test:client", "task run test client"},
		{"test:server:dev suite", "task run --env dev test-server suite"},
		{"seed:dev", "task run --env dev seed"},
		{"--env dev seed", "--env dev task run seed"},
		// Only the command words are read: arguments keep their colons.
		{"exec:server:dev echo a:b:dev", "kubernetes exec --env dev server echo a:b:dev"},
		{"exec:server -- curl http://localhost:8080", "compose exec server -- curl http://localhost:8080"},
		{"test:server -- --grep a:b", "task run test-server -- --grep a:b"},
		{"seed C:\\data\\seed.sql", "task run seed C:\\data\\seed.sql"},
		{"seed:dev https://example.com/a?b=c:d", "task run --env dev seed https://example.com/a?b=c:d"},
		{"db import:dev C:\\dump.sql", "database import --env dev main C:\\dump.sql"},
		{"exec:server:dev grep -e dev file", "kubernetes exec --env dev server grep -e dev file"},
		// The switches of taito that directly follow the words go before the
		// target, where a command that passes its arguments on reads them.
		{"db deploy:dev --plan", "database migrate deploy --env dev --plan main"},
		{"test:server:dev --plan suite", "task run --env dev --plan test-server suite"},
		{"test:server suite --plan", "task run test-server suite --plan"},
		{"test:server -- --plan", "task run test-server -- --plan"},
		{"exec:server --unknown", "compose exec server --unknown"},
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

// A bare clean is no alias: clean:TARGET is. Without a target it runs a
// task named clean, and is unknown without one.
func TestBareCleanIsNoAlias(t *testing.T) {
	app := shortApp(t, shortConfig)

	if got, translated, err := app.shortCommand(
		newRoot(app),
		[]string{"clean"},
	); translated || err != nil {
		t.Errorf("clean: %q, %v, %v", got, translated, err)
	}

	config := strings.Replace(
		shortConfig,
		"tasks:\n",
		"tasks:\n  clean:\n    command: [rm, -rf, dist]\n",
		1,
	)
	app = shortApp(t, config)
	got, translated, err := app.shortCommand(newRoot(app), []string{"clean"})

	if !translated || err != nil || strings.Join(got, " ") != "task run clean" {
		t.Errorf("clean with a task: %q, %v, %v", got, translated, err)
	}

	got, translated, err = app.shortCommand(newRoot(app), []string{"clean:server"})

	if !translated || err != nil || strings.Join(got, " ") != "compose recreate server" {
		t.Errorf("clean:server with a task: %q, %v, %v", got, translated, err)
	}

	file, err := app.load()

	if err != nil {
		t.Fatal(err)
	}

	if warnings := shortFormWarnings(newRoot(app), file); len(warnings) != 0 {
		t.Errorf("warnings: %v", warnings)
	}
}

func TestShortCommandErrors(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"start:dev", "takes no other environment"},
		{"stop:server:dev", "environment down takes no target; use taito-go stop:dev"},
		{"clean:dev", "clean needs a target; use clean:TARGET[:ENV]"},
		{"clean:server:dev", "takes no other environment"},
		{"down:server", "down takes no target"},
		{"restart:nope:dev", `"nope" is not a target of kubernetes or cloudRun`},
		{"logs:server:dev:prod", "more than a target and an environment"},
		{"logs:dev:prod", "names two environments"},
		{"logs:server:worker", `"worker" is not an environment of the project (local, dev, prod, pr-*)`},
		{"logs::dev", "empty part"},
		{"logs:server/x:dev", "is not a name of a target or an environment"},
		{"status:server:dev", "kubernetes status takes no target; use taito-go status:dev"},
		{"exec:server:prod env", "there is no exec for Cloud Run"},
		{"forward:server 9000:8080", "forward runs on Kubernetes and needs an environment"},
		{"kill:server:prod", "there is no kill for Cloud Run"},
		// The environment is selected once.
		{"--env dev logs:server:dev", "logs:server:dev and --env both select an environment"},
		{"-e prod logs:server:dev", "both select an environment"},
		{"logs:server:dev --env prod", "both select an environment"},
		{"logs:server:dev -e prod", "both select an environment"},
		{"db connect:dev -ne prod", "both select an environment"},
		{"database connect:main:dev --env=prod", "both select an environment"},
		{"--env dev test:server:dev", "both select an environment"},
		{"env apply:server:dev", "env apply takes no target; use env apply:ENV"},
		{"config explain:server:dev", "config explain takes no target"},
		{"secret show:dev", "name the secret, as in taito-go secret show:dev api-key; the secrets are api-key, session"},
		{"init --clean", "has no task init"},
		{"unit:server", "has no task unit"},
		{"test:a:b", `"b" is not an environment`},
		{"env merge:dev", "promote the branch of one environment to the next with taito-go promote"},
		{"env-merge:dev", "there is no env merge in Taito Go"},
		{"secret copy:dev", "taito-go secret read --env SOURCE NAME | taito-go secret write --env TARGET NAME"},
		{"trouble", "run taito-go doctor"},
		// A lone name that is neither an environment nor a target of the
		// form names both lists.
		{"deploy:canary v1", `"canary" is neither an environment nor a workflow of the project ` +
			"(environments: local, dev, prod, pr-*; workflows: app); use deploy[:WORKFLOW]:ENV [TAG]"},
		{"deployment deploy:canary", `"canary" is neither an environment nor a workflow`},
		{"--env dev deploy:canary", `"canary" is neither an environment nor a workflow`},
		{"db connect:canary", `"canary" is neither an environment nor a database of the project ` +
			"(environments: local, dev, prod, pr-*; databases: main)"},
		{"env apply:canary", `"canary" is not an environment of the project ` +
			"(local, dev, prod, pr-*), and env apply takes no target; use env apply:ENV"},
		{"promote:canary", `"canary" is not an environment of the project`},
		{"secret show:canary api-key", `"canary" is not an environment of the project`},
	} {
		app := shortApp(t, shortConfig)
		_, translated, err := app.shortCommand(newRoot(app), strings.Fields(test.args))

		var usage UsageError

		if !translated || !errors.As(err, &usage) || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: %v, %v; want %q", test.args, translated, err, test.want)
		}
	}

	// The forms whose commands are not built yet.
	for form, test := range map[string]struct{ command, want string }{
		"down:dev":          {"environment down", "takes no other environment"},
		"secret export:dev": {"secret export", "taito-go secret read --env ENV NAME > FILE"},
	} {
		if !pendingCommand(test.command) {
			continue
		}

		app := shortApp(t, shortConfig)

		if _, translated, err := app.shortCommand(
			newRoot(app),
			strings.Fields(form),
		); !translated || err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: %v, %v; want %q", form, translated, err, test.want)
		}
	}

	// Several databases need a name.
	several := strings.Replace(
		shortConfig,
		"deployments:",
		"  reports:\n    dialect: mysql\n    host: 127.0.0.1\n    name: reports\n    user: reports\ndeployments:",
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

	// Several workflows need a name too, and none is an error.
	app = shortApp(
		t,
		strings.Replace(shortConfig, "    app:\n", "    app:\n      - task: seed\n    jobs:\n", 1),
	)

	if _, _, err := app.shortCommand(
		newRoot(app),
		[]string{"deploy:dev"},
	); err == nil ||
		!strings.Contains(
			err.Error(),
			"the project has the workflows app, jobs; name one, as in taito-go deploy:app:dev",
		) {
		t.Errorf("deploy with two workflows: %v", err)
	}
}

// ambiguousConfig names targets like its environments: a database and a
// Compose target dev, a link and a workflow prod, and a task test-dev.
const ambiguousConfig = `version: 1
links:
  prod:
    url: http://localhost:8080
tasks:
  test:
    command: [npm, test]
  test-dev:
    command: [npm, run, test:dev]
compose:
  targets:
    dev: api
databases:
  dev:
    dialect: postgres
    host: 127.0.0.1
    name: demo
    user: demo
deployments:
  workflows:
    prod:
      - task: test
environments:
  dev:
    kubernetes:
      context: dev-ctx
      namespace: demo-dev
      targets:
        dev:
          selector: app=server
  prod: {}
`

// An address part that names both an environment and a target is refused
// with the long form of both readings, and never guessed.
func TestShortCommandAmbiguity(t *testing.T) {
	for _, test := range []struct {
		args string
		want []string
	}{
		{"restart:dev", []string{
			`"dev" in restart:dev is both an environment and a target of the project`,
			"  taito-go compose restart dev",
		}},
		{"db connect:dev", []string{
			`"dev" in db connect:dev is both an environment and a database of the project`,
			"  taito-go database connect --env dev dev",
			"  taito-go database connect dev",
		}},
		{"db-connect:dev", []string{"is both an environment and a database"}},
		{"database connect:dev", []string{
			"is both an environment and a target of the project",
			"  taito-go database connect --env dev",
			"  taito-go database connect dev",
		}},
		{"open:prod", []string{
			"is both an environment and a link",
			"  taito-go open --env prod",
			"  taito-go open prod",
		}},
		{"deploy:prod", []string{
			"is both an environment and a workflow",
			"  taito-go deploy --env prod prod",
			"  taito-go deploy prod",
		}},
		{"test:dev", []string{
			"is both an environment and a target of the task",
			"  taito-go task run --env dev test",
			"  taito-go task run test-dev",
		}},
	} {
		app := shortApp(t, ambiguousConfig)
		_, translated, err := app.shortCommand(newRoot(app), strings.Fields(test.args))

		var usage UsageError

		if !translated || !errors.As(err, &usage) {
			t.Errorf("%q: %v, %v", test.args, translated, err)

			continue
		}

		for _, want := range test.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: %v; want %q", test.args, err, want)
			}
		}
	}

	// Two parts are read by their position when both are environments.
	for _, test := range []struct{ args, want string }{
		{"db connect:dev:dev", "database connect --env dev dev"},
		{"db connect:dev:prod", "database connect --env prod dev"},
		{"logs:dev:dev", "kubernetes logs --env dev dev"},
		{"test:dev:prod", "task run --env prod test-dev"},
		// An environment that is no target of the command is the environment.
		{"status:prod", "status --env prod"},
		{"env info:dev", "environment info --env dev"},
	} {
		app := shortApp(t, ambiguousConfig)
		got, translated, err := app.shortCommand(newRoot(app), strings.Fields(test.args))

		if err != nil && test.args != "status:prod" || !translated ||
			err == nil && strings.Join(got, " ") != test.want {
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

// config validate refuses the targets that are named like an environment,
// and warns about the tasks that a short form hides.
func TestConfigValidateRefusesAmbiguousTargets(t *testing.T) {
	out := invoke(t, ambiguousConfig, "config", "validate")

	if out.err == nil {
		t.Fatalf("valid: %s%s", out.stdout, out.stderr)
	}

	for _, want := range []string{
		`compose.targets.dev: the target is named like the environment dev`,
		`databases.dev: the database is named like the environment dev`,
		`environments.dev.kubernetes.targets.dev: the target is named like the environment dev`,
		`restart:dev`,
	} {
		if !strings.Contains(out.err.Error(), want) {
			t.Errorf("lacks %q:\n%v", want, out.err)
		}
	}

	pattern := strings.Replace(
		shortConfig,
		"    server: api\n",
		"    server: api\n    pr-proxy: proxy\n",
		1,
	)

	if out = invoke(t, pattern, "config", "validate"); out.err == nil ||
		!strings.Contains(
			out.err.Error(),
			"compose.targets.pr-proxy: the target matches the environment pattern pr-*",
		) {
		t.Errorf("a target that a pattern matches: %v", out.err)
	}

	tasks := strings.Replace(
		shortConfig,
		"  seed:",
		"  test-dev:\n    command: [./t.sh]\n  logs:\n    command: [./logs.sh]\n  seed:",
		1,
	)

	if out = invoke(t, tasks, "config", "validate"); out.err != nil ||
		!strings.Contains(
			out.stderr,
			"task logs has the name of the alias logs, which wins",
		) ||
		!strings.Contains(
			out.stderr,
			"tasks test and test-dev: taito-go test:dev has two readings",
		) {
		t.Errorf("warnings: %v\n%s", out.err, out.stderr)
	}

	if out = invoke(t, shortConfig, "config", "validate"); out.err != nil || out.stderr != "" {
		t.Errorf("the fixture: %v\n%s", out.err, out.stderr)
	}
}

// Every command of the table exists, takes the options that the expansion
// passes and a target where the form has one. It fails when a row points
// to a command or an option that is not there.
func TestShortFormsMapToCommands(t *testing.T) {
	root := newRoot(&App{})
	keys := map[string]bool{}

	for _, form := range shortform.Forms {
		if keys[form.Key()] {
			t.Errorf("%s: the form is in the table twice", form.Name)
		}

		keys[form.Key()] = true

		if !slices.Contains(shortform.Groups, form.Group) {
			t.Errorf("%s: group %q is not among the groups", form.Name, form.Group)
		}

		if len(form.Words()) > shortform.MaxWords {
			t.Errorf("%s: more than %d words", form.Name, shortform.MaxWords)
		}

		// The first word of a form is no command of the long form with
		// actions of the same name, which would never reach the form.
		if cmd := findCommand(root, form.Words()); cmd != nil && form.Runs[0].Command != form.Name {
			t.Errorf("%s: the form is hidden by the command of the same name", form.Name)
		}

		available := 0

		for _, run := range form.Runs {
			cmd := findCommand(root, run.Words())

			if cmd == nil {
				if !run.Pending {
					t.Errorf("%s: there is no command %q", form.Name, run.Command)
				}

				continue
			}

			available++

			if run.Pending {
				t.Logf("%s: %q exists now; remove Pending from its row", form.Name, run.Command)
			}

			options := slices.Concat(run.Options, []string{"--env", "dev"})

			for _, option := range run.ArgumentOptions {
				options = append(options, option, "value")
			}

			if err := cmd.ParseFlags(options); err != nil {
				t.Errorf("%s: %s does not take %v: %v", form.Name, run.Command, options, err)
			}

			if form.DefaultTarget && targetUse(cmd) != targetRequired {
				t.Errorf("%s: %s takes no required target to default", form.Name, run.Command)
			}

			if form.NeedsEnvironment && run.On == shortform.Compose {
				t.Errorf("%s: needs an environment, but %s runs in local", form.Name, run.Command)
			}
		}

		if available == 0 &&
			!slices.ContainsFunc(shortform.RetiredCommands, func(retired shortform.Retired) bool {
				return retired.Name == form.Name
			}) {
			t.Errorf("%s: none of its commands exists, and it is not among the retired", form.Name)
		}
	}

	// A form with a target has a command that takes one.
	for _, form := range shortform.Forms {
		takes := slices.ContainsFunc(form.Runs, func(run shortform.Run) bool {
			cmd := findCommand(root, run.Words())

			return cmd != nil && targetUse(cmd) != targetNone
		})

		if form.Target != "" && !takes {
			t.Errorf("%s: no command of the form takes a target", form.Name)
		}
	}
}

// The help of a command names its short forms, and the root help lists
// every form of the table.
func TestShortFormsInHelp(t *testing.T) {
	out := invoke(t, "", "--help")

	for _, form := range shortform.Forms {
		if !slices.ContainsFunc(
			form.Runs,
			func(run shortform.Run) bool { return !pendingCommand(run.Command) },
		) {
			continue
		}

		if !strings.Contains(out.stdout, "  "+form.Synopsis()+"\n") {
			t.Errorf("root help lacks %q", form.Synopsis())
		}
	}

	for _, want := range []string{
		"Command aliases, with the target and the environment in the command",
		"db connect[:DATABASE][:ENV] [-- CLIENT OPTION ...]\n      database connect",
		"restart[:TARGET][:ENV] [INDEX]\n      compose restart, kubernetes restart, cloud-run restart",
		"secret rotate[:ENV] SECRET\n      secret generate --replace",
		"TASK[:TARGET][:ENV] [ARG ...]",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("root help lacks %q", want)
		}
	}

	// A pending row is left out until its command exists.
	for _, unwanted := range []string{"secret export", "environment down"} {
		if pendingCommand(unwanted) && strings.Contains(out.stdout, unwanted) {
			t.Errorf("root help has %q", unwanted)
		}
	}

	if strings.Contains(out.stdout, "legacy section") {
		t.Errorf("root help names the legacy section: %s", out.stdout)
	}

	out = invoke(t, "", "database", "migrate", "deploy", "--help")

	if !strings.Contains(
		out.stdout,
		"Alias\n  taito-go db deploy[:DATABASE][:ENV] [SQITCH OPTION ...]\n",
	) {
		t.Errorf("database migrate deploy --help: %s", out.stdout)
	}

	out = invoke(t, "", "kubernetes", "restart", "--help")

	if !strings.Contains(
		out.stdout,
		"Alias\n  taito-go restart[:TARGET][:ENV] [INDEX]\n  taito-go kill[:TARGET][:ENV] [INDEX]\n",
	) {
		t.Errorf("kubernetes restart --help: %s", out.stdout)
	}

	if out = invoke(t, "", "doctor", "--help"); strings.Contains(out.stdout, "Alias\n") {
		t.Errorf("doctor --help: %s", out.stdout)
	}
}

// What is no short form is left alone, for the caller to report.
func TestShortCommandsLeaveTheRest(t *testing.T) {
	for _, args := range []string{
		"db details", "db", "db:dev", "env", "zone:a:b", "nope:server:dev", "http://example.com", "C:\\x",
		"--help", "-- start", "--detach start", "",
	} {
		app := shortApp(t, shortConfig)

		if got, translated, err := app.shortCommand(
			newRoot(app),
			strings.Fields(args),
		); translated ||
			err != nil {
			t.Errorf("%q: %q, %v", args, got, err)
		}
	}

	// Without a configuration that loads, nothing tells a target from an
	// environment.
	for name, app := range map[string]*App{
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
}

// In a project without a legacy section, a command that nobody knows fails
// with a usage error that names the closest command, and never reaches
// the compatibility runtime. The runtime would run through the runner of
// the test, which stays unused.
func TestUnknownCommandsNameTheNearestCommand(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"statr", `unknown command "statr"; did you mean "start"?`},
		{"databse connect", `unknown command "databse connect"; did you mean "database connect"?`},
		{"db conect:dev", `unknown command "db conect:dev"; did you mean "db connect"?`},
		{"secret shwo:dev api-key", `unknown command "secret shwo:dev"; did you mean "secret show"?`},
		{"restrat:server:dev", `unknown command "restrat:server:dev"; did you mean "restart"?`},
		{"sed", `unknown command "sed"; did you mean "seed"?`},
		{"zone:a:b", `unknown command "zone:a:b"`},
		{"xyzzy --flag", `unknown command "xyzzy"` + "\nA command is a command of taito-go --help, one of its aliases, or a task"},
		{"db details", `unknown command "db details"`},
		{"secret list", `unknown secret action "list"`},
		{"config show", `unknown config action "show"`},
		{"database conect main", `unknown database action "conect"; did you mean "connect"?`},
		{"--detach start", "--detach start is not an option of taito-go"},
		{"http://example.com", `unknown command "http://example.com"`},
		// A short form that does not expand fails as itself.
		{"restart:nope:dev", `"nope" is not a target of kubernetes or cloudRun`},
		{"trouble", "run taito-go doctor"},
		{"init", "has no task init"},
	} {
		out := invoke(t, shortConfig, strings.Fields(test.args)...)

		var usage UsageError

		if !errors.As(out.err, &usage) || usage.ExitCode() != 2 ||
			!strings.Contains(out.err.Error(), test.want) || len(out.runner.Calls) != 0 {
			t.Errorf(
				"%q: %v (%d calls); want %q",
				test.args,
				out.err,
				len(out.runner.Calls),
				test.want,
			)
		}
	}

	// Outside a project a mistyped word is unknown too, not a missing
	// taito.yaml.
	if out := runIn(t, t.TempDir(), "", nil, "docter"); out.err == nil ||
		!strings.Contains(out.err.Error(), `unknown command "docter"; did you mean "doctor"?`) {
		t.Errorf("outside a project: %v", out.err)
	}

	// The bare name of a group shows its actions.
	for _, group := range []string{"config", "secret", "database"} {
		if out := invoke(t, shortConfig, group); out.err != nil ||
			!strings.Contains(out.stdout, "Usage: taito-go "+group+" ACTION") {
			t.Errorf("%s: %v\n%s", group, out.err, out.stdout)
		}
	}

	// A configuration that does not load is the error.
	if out := invoke(t, "version: 1\nnope: true\n", "statr"); out.err == nil ||
		!strings.Contains(out.err.Error(), "nope") {
		t.Errorf("a broken taito.yaml: %v", out.err)
	}
}

// A project task of a retired name runs as the task.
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

	// A plan names the long form that the short form stands for.
	if !strings.Contains(
		out.stderr,
		"restart:server is short for taito-go compose restart server",
	) {
		t.Errorf("restart:server: %s", out.stderr)
	}

	out = invoke(t, shortConfig, "--plan", "db", "connect:dev")

	if out.err != nil || !strings.Contains(out.stdout, "# Environment    dev") ||
		!strings.Contains(out.stdout, "psql -h 127.0.0.1") ||
		!strings.Contains(
			out.stderr,
			"db connect:dev is short for taito-go database connect --env dev main",
		) {
		t.Fatalf("db connect:dev: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	if out = invoke(
		t, shortConfig, "--plan", "db-connect:dev",
	); out.err != nil || !strings.Contains(out.stdout, "psql -h 127.0.0.1") {
		t.Fatalf("db-connect:dev: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(
		t, shortConfig, "--plan", "test:server", "--", "--bail",
	); out.err != nil || !strings.Contains(out.stdout, "npm run test:server -- --bail") {
		t.Fatalf("test:server: %v\n%s", out.err, out.stdout)
	}

	if out = invoke(
		t, shortConfig, "--plan", "open", "app:dev",
	); out.err != nil || !strings.Contains(out.stdout, "http://localhost:8080") ||
		!strings.Contains(out.stderr, "open app:dev is short for taito-go open --env dev app") {
		t.Fatalf("open app:dev: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	// Options may follow the address of open, as they follow other commands.
	if out = invoke(
		t, shortConfig, "open", "app:dev", "--plan",
	); out.err != nil || !strings.Contains(out.stdout, "http://localhost:8080") {
		t.Fatalf("open app:dev --plan: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	if out = invoke(t, shortConfig, "open", "app:dev", "extra"); out.err == nil {
		t.Fatalf("open with two links: %s", out.stdout)
	}

	if out = invoke(
		t, shortConfig, "--plan", "secret", "show:dev", "api-key",
	); out.err != nil ||
		!strings.Contains(out.stdout, "secrets versions access latest --secret=api-key") {
		t.Fatalf("secret show:dev: %v\n%s", out.err, out.stdout)
	}

	// A command of the long form with an address, whose group would
	// otherwise refuse it as an unknown action.
	if out = invoke(
		t, shortConfig, "--plan", "database", "connect:main:dev",
	); out.err != nil || !strings.Contains(out.stdout, "# Environment    dev") ||
		!strings.Contains(
			out.stderr,
			"database connect:main:dev is short for taito-go database connect --env dev main",
		) {
		t.Fatalf("database connect:main:dev: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	if out = invoke(
		t, shortConfig, "--plan", "kubernetes", "forward", "--env", "dev", "server", "9000:8080",
	); out.err != nil || out.stderr != "" || !strings.Contains(out.stdout, "9000:8080") {
		t.Fatalf("kubernetes forward: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	if out = invoke(
		t, shortConfig, "database", "connect:main:dev", "--env", "prod",
	); out.err == nil || !strings.Contains(out.err.Error(), "both select an environment") {
		t.Fatalf("database connect:main:dev --env prod: %v", out.err)
	}

	// The output without --plan or --verbose has no note.
	if out = invoke(t, shortConfig, "config:dev", "--output", "json"); out.err != nil ||
		out.stderr != "" || !strings.Contains(out.stdout, `"environment":"dev"`) {
		t.Fatalf("config:dev: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	// An error of the command names the long form.
	out = invoke(t, shortConfig, "env", "apply")

	var usage UsageError

	if !errors.As(out.err, &usage) || usage.Command != "taito-go environment apply" {
		t.Fatalf("env apply: %v", out.err)
	}

	// The help of a short form is that of its command.
	if out = invoke(
		t, shortConfig, "start", "--help",
	); out.err != nil || !strings.Contains(out.stdout, "Usage: taito-go compose start [SERVICE]") {
		t.Fatalf("start --help: %v\n%s", out.err, out.stdout)
	}
}

func TestShortOpen(t *testing.T) {
	for _, test := range []struct{ args, want string }{
		{"open app:dev", "open --env dev app"},
		{"open app:local", "open app"},
		{"-n open app:prod", "-n open --env prod app"},
		{"open app:pr-4", "open --env pr-4 app"},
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
			"kill:server:dev", "forward:server:dev", "scale:server:dev", "copy to:server", "copy from:server:dev",
			"deploy:dev", "deployment deploy:prod", "config:dev", "open app:dev", "stop:dev", "stop:prod",
			"clean:server",
			// A pattern offers its prefix, for the user to finish.
			"status:pr-", "logs:server:pr-", "deploy:pr-", "seed:pr-", "config:pr-", "db connect:pr-",
		},
		"db":         {"db connect", "db connect:dev", "db add", "db recreate:prod", "db users:dev"},
		"env":        {"env apply:dev", "env info:prod", "env apply:pr-"},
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

		for _, line := range []string{
			"start:server:dev", "down:server", "exec:server:prod", "status:server:dev", "logs:prod", "env apply",
			"secret show", "down:dev", "restart:dev", "kill:server", "secret export:dev", "config", "deploy",
			"status:pr-1", "clean", "clean:dev", "clean:server:dev", "stop:server:dev",
		} {
			if line == "down:dev" && !pendingCommand("environment down") ||
				line == "secret export:dev" && !pendingCommand("secret export") {
				continue
			}

			if slices.Contains(lines, line) {
				t.Errorf("autocomplete %q suggests %q", prefix, line)
			}
		}

		if len(out.runner.Calls) != 0 {
			t.Errorf("autocomplete %q ran %v", prefix, out.runner.Calls)
		}
	}

	out := invoke(t, shortConfig, "-q", "descriptions", "restart")

	if !strings.Contains(out.stdout, "restart:server:dev") ||
		!strings.Contains(out.stdout, "# Short for taito-go kubernetes restart") {
		t.Errorf("descriptions: %s", out.stdout)
	}

	// A directory without a project, and one whose taito.yaml does not
	// load, complete the commands and nothing else, without an error.
	for name, config := range map[string]string{"no project": "", "a broken taito.yaml": "version: 1\nnope: true\n"} {
		out = invoke(t, config, "-q", "autocomplete", "")

		if strings.Contains(out.stdout, "restart:") ||
			!strings.Contains(out.stdout, "compose start") ||
			name != "no project" && out.err != nil {
			t.Errorf("%s: %v\n%s", name, out.err, out.stdout)
		}
	}
}

// An environment with compose.host offers every short form of Compose,
// with its Compose targets; one without it offers none of the local ones.
func TestShortCompletionOfAComposeServer(t *testing.T) {
	out := invoke(t, remoteComposeConfig, "-q", "autocomplete", "")
	lines := strings.Split(strings.TrimSpace(out.stdout), "\n")

	for _, want := range []string{
		"start:prod", "stop:prod", "down:prod", "restart:prod", "status:prod", "logs:web:prod", "exec:web:prod",
		"shell:web:prod", "start:web:prod", "stop:web:prod", "copy to:web:prod",
	} {
		if out.err != nil || !slices.Contains(lines, want) {
			t.Errorf("lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	for _, unwanted := range []string{"start:dev", "down:dev", "logs:web:dev", "down:web:prod", "status:dev"} {
		if unwanted == "down:dev" && !pendingCommand("environment down") {
			continue
		}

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
	licence := filepath.Join(root, "LICENSE")
	path := "/usr/bin" + string(os.PathListSeparator) + "/bin"

	run := func(binary, initial string) string {
		preferOwnLauncher(
			func() (string, error) { return binary, nil },
			func(string) string { return initial },
			func(_, value string) error { initial = value; return nil },
		)

		return initial
	}

	for _, file := range []string{binary, filepath.Join(directory, "other"), licence} {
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

	// A link to the binary, as activate makes, counts as the binary.
	link := filepath.Join(t.TempDir(), rootName)

	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}

	if got := run(link, path); got != want {
		t.Errorf("through a link: %s", got)
	}

	// A binary of another name, such as one that go run builds, or one
	// that is not in the bin directory of a release, leaves PATH alone.
	if got := run(filepath.Join(directory, "other"), path); got != path {
		t.Errorf("another name: %s", got)
	}

	if err := os.Remove(licence); err != nil {
		t.Fatal(err)
	}

	if got := run(binary, path); got != path {
		t.Errorf("outside a release: %s", got)
	}
}

func TestShortDeployPrefersTheDeployWorkflow(t *testing.T) {
	// Two workflows are left once those of the lifecycle are set aside:
	// deploy:dev runs the one named deploy.
	app := shortApp(t, `version: 1
deployments:
  terraform:
    app: {directory: infra/app}
    shared: {directory: infra/shared}
  workflows:
    apply: [{terraform: app}]
    deploy: [{terraform: app}]
    shared: [{terraform: shared}]
  lifecycle: {apply: apply}
environments:
  dev: {}
`)

	got, translated, err := app.shortCommand(newRoot(app), []string{"deploy:dev", "1.2.3"})

	if want := "deploy --env dev --image-tag 1.2.3 deploy"; err != nil || !translated ||
		strings.Join(got, " ") != want {
		t.Fatalf("%q, %v, %v; want %q", strings.Join(got, " "), translated, err, want)
	}
}

// TestShortDeployRefusesLabels checks that deploy:ENV TAG LABEL of the Bash
// version, whose labels added values files, names the --render option.
func TestShortDeployRefusesLabels(t *testing.T) {
	app := shortApp(t, `version: 1
deployments:
  terraform:
    app: {directory: infra/app}
  workflows:
    deploy: [{terraform: app}]
environments:
  dev: {}
`)

	_, _, err := app.shortCommand(newRoot(app), []string{"deploy:dev", "1.2.3", "debug"})

	if err == nil || !strings.Contains(
		err.Error(),
		"skipped a label without that file; scripts/helm-debug.yaml does not exist, so leave its "+
			"label out",
	) {
		t.Fatalf("deploy:dev 1.2.3 debug: %v", err)
	}

	// The label is normalised as the Bash version did, and the file of a
	// label that exists is named with --render, quoted.
	scripts := filepath.Join(app.Dir, "scripts")

	if err := os.MkdirAll(scripts, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(scripts, "helm-big-feature.yaml"),
		nil,
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(scripts, "helm-it's.yaml"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	_, _, err = app.shortCommand(newRoot(app), []string{
		"deploy:dev", "1.2.3", "Big  Feature", "--values", "a.yaml", "It's", "Debug",
	})

	for _, want := range []string{
		`deploy takes one TAG, and "Big  Feature", "It's", "Debug" follow it.`,
		`; use --render scripts/helm-big-feature.yaml --render 'scripts/helm-it'\''s.yaml'`,
		"; scripts/helm-debug.yaml does not exist, so leave its label out",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("labels: %v; want %q", err, want)
		}
	}

	got, _, err := app.shortCommand(newRoot(app), []string{
		"deploy:dev", "1.2.3", "--render", "scripts/helm-debug.yaml",
	})

	if want := "deploy --env dev --image-tag 1.2.3 deploy --render scripts/helm-debug.yaml"; err != nil ||
		strings.Join(got, " ") != want {
		t.Fatalf("%q, %v; want %q", strings.Join(got, " "), err, want)
	}
}
