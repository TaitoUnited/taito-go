package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/worktree"
	"github.com/TaitoUnited/taito-go/internal/worktree/worktreetest"
)

const worktreeConfig = `version: 1
name: shop
compose:
  projectName: shop
databases:
  app:
    dialect: postgres
    name: shop
    host: 127.0.0.1
    port: 5433
    user: postgres
    passwordEnv: SHOP_PASSWORD
  reports:
    dialect: postgres
    name: reports
    host: reports
    port: 5432
    user: postgres
    passwordEnv: SHOP_PASSWORD
    proxy:
      local: { port: 6000 }
links:
  web: { url: "http://localhost:3000/admin" }
  api: { url: "http://127.0.0.1:9999" }
  docs: { url: "https://example.com:3000" }
environments:
  dev:
    compose:
      host: ssh://deploy@example.com
    databases:
      app: { host: db.example.com, port: 5432 }
`

const worktreeCompose = `services:
  web:
    image: web
    ports:
      - "${WEB_PORT:-3000}:3000"
  db:
    image: postgres
    ports:
      - "127.0.0.1:5433:5432"
`

// worktreeProject creates a repository whose main checkout and linked
// worktrees names each hold the project, and returns its directory.
func worktreeProject(t *testing.T, names ...string) string {
	t.Helper()

	// The tests run as in a terminal of a developer.
	previous, set := os.LookupEnv(instanceVariable)
	_ = os.Unsetenv(instanceVariable)

	t.Cleanup(func() {
		if set {
			_ = os.Setenv(instanceVariable, previous)
		}
	})

	parent := worktreetest.Repository(t, names...)

	for _, name := range append([]string{"main"}, names...) {
		for file, content := range map[string]string{
			"taito.yaml": worktreeConfig, "compose.yaml": worktreeCompose,
		} {
			if err := os.WriteFile(
				filepath.Join(parent, name, file),
				[]byte(content),
				0o644,
			); err != nil {
				t.Fatal(err)
			}
		}
	}

	return parent
}

// The main checkout runs as it always did.
func TestMainCheckoutIsNotChanged(t *testing.T) {
	parent := worktreeProject(t, "fix-login")
	got := runIn(t, filepath.Join(parent, "main"), "", nil, "compose", "start", "--plan")

	if got.err != nil || got.stderr != "" ||
		!strings.Contains(got.stdout, "docker compose --project-name shop up") ||
		strings.Contains(got.stdout, "Rendered") {
		t.Errorf("plan:\n%s\n%s\n%v", got.stdout, got.stderr, got.err)
	}

	if _, err := os.Stat(filepath.Join(parent, "main", ".git", "taito")); err == nil {
		t.Error("the main checkout wrote a registry")
	}
}

// A linked worktree gets a Compose project, ports, database ports and
// links of its own.
func TestWorktreeStack(t *testing.T) {
	parent := worktreeProject(t, "fix-login", "other")
	directory := filepath.Join(parent, "fix-login")

	got := runIn(t, directory, "", nil, "compose", "start", "--detach", "--plan")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	for _, want := range []string{
		"docker compose --project-name shop-fix-login -f " + directory + "/compose.yaml -f ",
		"compose-local.yaml ← the git worktree fix-login (instance 1)",
		"# Compose service  db: port 127.0.0.1:5533:5432",
		"# Compose service  web: port 3100:3000",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("no %q in plan:\n%s", want, got.stdout)
		}
	}

	if got.stderr != "Worktree fix-login (instance 1)\n" {
		t.Errorf("stderr %q", got.stderr)
	}

	// The second worktree is next, and the first keeps its number.
	other := runIn(t, filepath.Join(parent, "other"), "", nil, "links")

	if other.err != nil || other.stdout != "api\thttp://127.0.0.1:9999\n"+
		"docs\thttps://example.com:3000\nweb\thttp://localhost:3200/admin\n" {
		t.Errorf("links of the second worktree: %q, %v", other.stdout, other.err)
	}

	for database, want := range map[string]string{
		"app":     "psql -h 127.0.0.1 -p 5533 -d shop",
		"reports": "psql -h 127.0.0.1 -p 6100 -d reports",
	} {
		connect := runIn(t, directory, "", nil, "database", "connect", database, "--plan")

		if connect.err != nil || !strings.Contains(connect.stdout, want) {
			t.Errorf("%s: %s, %v", database, connect.stdout, connect.err)
		}
	}

	// The generated file replaces the ports of the Compose files.
	run := runIn(t, directory, "", nil, "compose", "start", "--detach")

	if run.err != nil {
		t.Fatal(run.err, run.stderr)
	}

	generated := ""

	for _, call := range run.runner.Calls {
		for _, file := range call.Files {
			generated = string(file.Data)
		}
	}

	for _, want := range []string{
		"ports: !override\n      - \"127.0.0.1:5533:5432\"\n",
		"ports: !override\n      - \"3100:3000\"\n",
	} {
		if !strings.Contains(generated, want) {
			t.Errorf("no %q in the generated file:\n%s", want, generated)
		}
	}

	explain := runIn(t, directory, "", nil, "config", "explain")

	for _, want := range []string{
		"TAITO_INSTANCE = 1", "TAITO_PORT_WEB = 3100", "TAITO_PORT_DB = 5533",
		"TAITO_COMPOSE_PROJECT = shop-fix-login", "TAITO_DATABASE_APP_PORT = 5533",
		"TAITO_LINK_WEB = http://localhost:3100/admin", "TAITO_LINK_DOCS = https://example.com:3000",
		"fix-login (instance 1): each port of the main checkout plus 100",
	} {
		if !strings.Contains(explain.stdout, want) {
			t.Errorf("no %q in config explain:\n%s", want, explain.stdout)
		}
	}
}

// Another environment is that of the main checkout, also in a worktree.
func TestWorktreeLeavesRemoteEnvironmentsAlone(t *testing.T) {
	parent := worktreeProject(t, "fix-login")
	got := runIn(t, filepath.Join(parent, "fix-login"), "", nil,
		"database", "connect", "app", "--env", "dev", "--plan")

	if got.err != nil || got.stderr != "" ||
		!strings.Contains(got.stdout, "-h db.example.com -p 5432") {
		t.Errorf("plan: %s, %q, %v", got.stdout, got.stderr, got.err)
	}
}

func TestWorktreeSettings(t *testing.T) {
	parent := worktreeProject(t, "fix-login")
	directory := filepath.Join(parent, "fix-login")
	path := filepath.Join(directory, "taito.yaml")

	write := func(settings string) {
		t.Helper()

		config := strings.Replace(worktreeConfig, "  projectName: shop\n",
			"  projectName: shop\n"+settings, 1)

		if err := os.WriteFile(path, []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("  worktrees: { portStep: 10 }\n")

	if got := runIn(
		t,
		directory,
		"",
		nil,
		"links",
	); !strings.Contains(
		got.stdout,
		"localhost:3010",
	) {
		t.Errorf("portStep 10: %s, %v", got.stdout, got.err)
	}

	write("  worktrees: { enabled: false }\n")

	got := runIn(t, directory, "", nil, "compose", "start", "--plan")

	if got.err != nil || got.stderr != "" ||
		!strings.Contains(got.stdout, "docker compose --project-name shop up") {
		t.Errorf("worktrees off: %s, %q, %v", got.stdout, got.stderr, got.err)
	}

	write("  worktrees: { portStep: 0 }\n")

	if got := runIn(t, directory, "", nil, "config", "validate"); got.err != nil {
		t.Errorf("portStep 0 is the default: %v", got.err)
	}

	// A Compose file that two stacks cannot share says how to go on.
	write("")

	fixed := strings.Replace(worktreeCompose, "image: web", "container_name: web", 1)

	if err := os.WriteFile(
		filepath.Join(directory, "compose.yaml"),
		[]byte(fixed),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	got = runIn(t, directory, "", nil, "compose", "start", "--plan")

	if got.err == nil || !strings.Contains(got.err.Error(), "sets container_name") ||
		!strings.Contains(got.err.Error(), "compose.worktrees.enabled to false") {
		t.Errorf("container_name: %v", got.err)
	}

	// Its stack can still be listed and removed, which runs nothing of it.
	if got := runIn(t, directory, "", nil, "compose", "list"); got.err != nil ||
		!strings.Contains(got.stdout, "fix-login (here)") {
		t.Errorf("list with container_name: %s, %v", got.stdout, got.err)
	}

	pruned := runIn(
		t, filepath.Join(parent, "main"), "", nil, "-w", "fix-login", "compose", "prune", "--yes",
	)

	if pruned.err != nil || !strings.Contains(pruned.stdout, "Removed the stack of fix-login") ||
		!strings.Contains(pruned.runner.Text(), "--project-name shop-fix-login down") {
		t.Errorf("prune with container_name: %s, %v", pruned.stdout, pruned.err)
	}

	// TAITO_INSTANCE numbers a checkout by hand, and 0 is the main checkout.
	t.Setenv(instanceVariable, "0")

	if got := runIn(t, directory, "", nil, "compose", "start", "--plan"); got.err != nil ||
		!strings.Contains(got.stdout, "--project-name shop up") {
		t.Errorf("TAITO_INSTANCE=0: %s, %v", got.stdout, got.err)
	}

	t.Setenv(instanceVariable, "7")

	clone := filepath.Join(parent, "main")

	if got := runIn(t, clone, "", nil, "links"); !strings.Contains(got.stdout, "localhost:3700") ||
		got.stderr != "Worktree main (instance 7)\n" {
		t.Errorf("TAITO_INSTANCE=7 in a clone: %s, %q, %v", got.stdout, got.stderr, got.err)
	}
}

// --worktree and TAITO_WORKTREE run a command in another checkout, with
// the taito.yaml of that checkout.
func TestWorktreeOption(t *testing.T) {
	parent := worktreeProject(t, "fix-login")
	main, linked := filepath.Join(parent, "main"), filepath.Join(parent, "fix-login")

	branch := strings.Replace(
		worktreeConfig,
		"http://localhost:3000/admin",
		"http://localhost:3000/new",
		1,
	)

	if err := os.WriteFile(filepath.Join(linked, "taito.yaml"), []byte(branch), 0o644); err != nil {
		t.Fatal(err)
	}

	got := runIn(t, main, "", nil, "--worktree", "fix-login", "links")

	if got.err != nil || !strings.Contains(got.stdout, "http://localhost:3100/new") {
		t.Errorf("--worktree fix-login: %s, %v", got.stdout, got.err)
	}

	got = runIn(t, linked, "", nil, "-w", "main", "links")

	if got.err != nil || !strings.Contains(got.stdout, "http://localhost:3000/admin") ||
		got.stderr != "" {
		t.Errorf("-w main: %s, %q, %v", got.stdout, got.stderr, got.err)
	}

	got = runIn(t, main, "", nil, "-w", "nope", "links")

	if got.err == nil || !strings.Contains(got.err.Error(),
		`no git worktree named "nope": its worktrees are fix-login, main`) {
		t.Errorf("an unknown worktree: %v", got.err)
	}

	t.Setenv(worktreeVariable, "fix-login")

	if got := runIn(t, main, "", nil, "links"); !strings.Contains(got.stdout, "localhost:3100") {
		t.Errorf("TAITO_WORKTREE: %s, %v", got.stdout, got.err)
	}

	t.Setenv(worktreeVariable, "")

	if got := runIn(t, t.TempDir(), "", nil, "-w", "main", "version"); got.err != nil {
		t.Errorf("a command without a project: %v", got.err)
	}
}

func TestComposeListAndPrune(t *testing.T) {
	parent := worktreeProject(t, "fix-login", "kept")
	main := filepath.Join(parent, "main")
	common := filepath.Join(main, ".git")

	for _, name := range []string{"fix-login", "kept"} {
		if got := runIn(
			t,
			filepath.Join(parent, name),
			"",
			nil,
			"compose",
			"start",
			"--detach",
		); got.err != nil {
			t.Fatal(got.err)
		}
	}

	if err := os.RemoveAll(filepath.Join(parent, "fix-login")); err != nil {
		t.Fatal(err)
	}

	listing := func(runner *processtest.Runner) {
		runner.On("docker", "compose", "ls").Stdout = `[{"Name":"shop-fix-login","Status":"running(2)"}]`
	}

	got := runIn(t, main, "", listing, "compose", "list", "--output", "json")

	var list worktreeList

	err := json.Unmarshal([]byte(got.stdout), &list)
	stacks := list.Worktrees

	if err != nil || list.SchemaVersion != 1 || len(stacks) != 3 {
		t.Fatalf("list: %s, %v, %v", got.stdout, got.err, err)
	}

	if stacks[0].Name != "main" || !stacks[0].Current || stacks[0].Projects[0] != "shop" ||
		stacks[1].Name != "fix-login" || stacks[1].Exists || stacks[1].Status != "running(2)" ||
		stacks[1].PortOffset != 100 || stacks[2].Name != "kept" || !stacks[2].Exists {
		t.Errorf("stacks %+v", stacks)
	}

	// From a worktree the main checkout keeps its own project name.
	fromWorktree := runIn(
		t,
		filepath.Join(parent, "kept"),
		"",
		nil,
		"compose",
		"list",
		"--output",
		"json",
	)

	if !strings.Contains(fromWorktree.stdout, `"name":"main","instance":0`) ||
		!strings.Contains(fromWorktree.stdout, `"composeProjects":["shop"],"portOffset":0`) ||
		!strings.Contains(
			fromWorktree.stdout,
			`"composeProjects":["shop-kept"],"portOffset":200,"exists":true,"current":true`,
		) {
		t.Errorf("list from a worktree: %s", fromWorktree.stdout)
	}

	text := runIn(t, main, "", listing, "compose", "list")

	if !strings.Contains(text.stdout, "gone running(2)") ||
		!strings.Contains(text.stdout, "1 of the worktrees is gone") {
		t.Errorf("list:\n%s", text.stdout)
	}

	// A command in a worktree reminds of the one that is gone.
	if got := runIn(t, filepath.Join(parent, "kept"), "", nil, "links"); !strings.Contains(
		got.stderr, "1 removed worktree may have left containers and volumes") {
		t.Errorf("reminder: %q", got.stderr)
	}

	// Prune removes the stack of the worktree that is gone, and no other.
	plan := runIn(t, main, "", nil, "compose", "prune", "--plan")
	down := "docker compose --project-name shop-fix-login down --volumes --remove-orphans --rmi local"

	if plan.err != nil || !strings.Contains(plan.stdout, down) ||
		strings.Contains(
			plan.stdout,
			"shop-kept",
		) || strings.Count(plan.stdout, "docker compose") != 1 {
		t.Errorf("prune --plan:\n%s\n%v", plan.stdout, plan.err)
	}

	if entries, _ := worktree.Entries(common); len(entries) != 2 {
		t.Errorf("a plan changed the registry: %+v", entries)
	}

	if got := runIn(t, main, "", nil, "compose", "prune"); got.err == nil ||
		!strings.Contains(got.err.Error(), "pass --yes") || len(got.runner.Calls) > 1 {
		t.Errorf("prune without --yes and without a terminal: %v, %s", got.err, got.runner.Text())
	}

	pruned := runIn(t, main, "", nil, "compose", "prune", "--yes")

	if pruned.err != nil || !strings.Contains(pruned.runner.Text(), down) ||
		strings.Contains(pruned.runner.Text(), "shop-kept") ||
		!strings.Contains(pruned.stdout, "Removed the stack of fix-login.") {
		t.Errorf("prune: %s\n%s\n%v", pruned.stdout, pruned.runner.Text(), pruned.err)
	}

	entries, _ := worktree.Entries(common)

	if len(entries) != 1 || entries[0].Name != "kept" {
		t.Errorf("registry after prune: %+v", entries)
	}

	again := runIn(t, main, "", nil, "compose", "prune", "--yes")

	if again.err != nil || !strings.Contains(again.stdout, "Nothing to remove") ||
		strings.Contains(again.runner.Text(), "down") {
		t.Errorf("a second prune: %s, %s, %v", again.stdout, again.runner.Text(), again.err)
	}

	// The main checkout is never pruned, and a worktree that exists only
	// when it is named.
	if got := runIn(
		t,
		filepath.Join(parent, "kept"),
		"",
		nil,
		"-w",
		"main",
		"compose",
		"prune",
		"--yes",
	); got.err == nil ||
		!strings.Contains(got.err.Error(), "never removes the stack of the main checkout") {
		t.Errorf("prune of main: %v", got.err)
	}

	named := runIn(t, main, "", nil, "--worktree", "kept", "compose", "prune", "--yes")

	if named.err != nil ||
		!strings.Contains(named.runner.Text(), "--project-name shop-kept down --volumes") {
		t.Errorf("prune of a named worktree: %s, %v", named.runner.Text(), named.err)
	}

	if entries, _ := worktree.Entries(common); len(entries) != 0 {
		t.Errorf("registry after the named prune: %+v", entries)
	}
}

// sharedProject is worktreeProject with the database server shared by the
// worktrees.
func sharedProject(t *testing.T, names ...string) string {
	t.Helper()

	parent := worktreeProject(t, names...)

	for _, name := range append([]string{"main"}, names...) {
		config := strings.Replace(worktreeConfig, "  projectName: shop\n",
			"  projectName: shop\n  worktrees: { shared: [db] }\n", 1)

		if err := os.WriteFile(
			filepath.Join(parent, name, "taito.yaml"),
			[]byte(config),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	return parent
}

// With compose.worktrees.shared the worktrees run one database server,
// each with a database of its own on it.
func TestWorktreeSharedServer(t *testing.T) {
	parent := sharedProject(t, "fix-login", "other")
	directory := filepath.Join(parent, "fix-login")

	got := runIn(t, directory, "", nil, "compose", "start", "--detach")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	calls := got.runner.Text()
	shared := "docker compose --project-name shop-shared -f " + directory + "/compose.yaml -f " +
		directory + "/.taito/tmp/rendered/compose-local-shared.yaml "

	for _, want := range []string{
		shared + "up --detach --wait -- db",
		shared + "exec --index 1 -T -- db sh -c",
		"select 1 from pg_database where datname = ", "shop__fix_login",
		"createdb -h 127.0.0.1 -U \"${POSTGRES_USER:-postgres}\" -O ",
		"docker compose --project-name shop-fix-login -f " + directory + "/compose.yaml -f " +
			directory + "/.taito/tmp/rendered/compose-local.yaml up --detach",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("no %q in the calls:\n%s", want, calls)
		}
	}

	if strings.Index(calls, "up --detach --wait") > strings.Index(calls, "exec --index") ||
		strings.Index(
			calls,
			"exec --index",
		) > strings.Index(
			calls,
			"compose-local.yaml up --detach",
		) {
		t.Errorf("the shared stack does not start first:\n%s", calls)
	}

	// The shared stack is instance 2: the worktree took 1.
	var own, stack string

	for _, call := range got.runner.Calls {
		for _, file := range call.Files {
			if strings.HasSuffix(file.Path, "-shared.yaml") {
				stack = string(file.Data)
			} else {
				own = string(file.Data)
			}
		}
	}

	if !strings.Contains(stack, "ports: !override\n      - \"127.0.0.1:5633:5432\"\n") ||
		strings.Contains(stack, "scale") || strings.Contains(stack, "networks") {
		t.Errorf("the file of the shared stack:\n%s", stack)
	}

	for _, want := range []string{
		"  db:\n    scale: 0\n",
		"  web:\n    ports: !override\n      - \"3100:3000\"\n    networks:\n      default: {}\n" +
			"      taito-shared: {}\n",
		"networks:\n  taito-shared:\n    external: true\n    name: shop-shared_default\n",
	} {
		if !strings.Contains(own, want) {
			t.Errorf("no %q in the file of the worktree:\n%s", want, own)
		}
	}

	// The database commands reach the database of the worktree on the
	// shared server, and a database that is not on it keeps its own port.
	for database, want := range map[string]string{
		"app":     "psql -h 127.0.0.1 -p 5633 -d shop__fix_login",
		"reports": "psql -h 127.0.0.1 -p 6100 -d reports",
	} {
		connect := runIn(t, directory, "", nil, "database", "connect", database, "--plan")

		if connect.err != nil || !strings.Contains(connect.stdout, want) {
			t.Errorf("%s: %s, %v", database, connect.stdout, connect.err)
		}
	}

	explain := runIn(t, directory, "", nil, "config", "explain")

	for _, want := range []string{
		"TAITO_DATABASE_APP_NAME = shop__fix_login", "TAITO_PORT_DB = 5633", "TAITO_PORT_WEB = 3100",
		"shop-shared (instance 2) runs db for every worktree",
		"app → shop__fix_login on db",
		"db: runs in the stack that the git worktrees share",
	} {
		if !strings.Contains(explain.stdout, want) {
			t.Errorf("no %q in config explain:\n%s", want, explain.stdout)
		}
	}

	// A command for the shared service goes to the shared stack.
	logs := runIn(t, directory, "", nil, "compose", "logs", "db", "--plan")

	if logs.err != nil || !strings.Contains(logs.stdout, "--project-name shop-shared ") {
		t.Errorf("logs of the shared service: %s, %v", logs.stdout, logs.err)
	}

	web := runIn(t, directory, "", nil, "compose", "logs", "web", "--plan")

	if web.err != nil || !strings.Contains(web.stdout, "--project-name shop-fix-login ") {
		t.Errorf("logs of a service of the worktree: %s, %v", web.stdout, web.err)
	}

	// The second worktree uses the same server, with its own database.
	other := runIn(
		t,
		filepath.Join(parent, "other"),
		"",
		nil,
		"database",
		"connect",
		"app",
		"--plan",
	)

	if other.err != nil ||
		!strings.Contains(other.stdout, "psql -h 127.0.0.1 -p 5633 -d shop__other") {
		t.Errorf("the second worktree: %s, %v", other.stdout, other.err)
	}

	// The main checkout keeps its own server and database.
	main := runIn(t, filepath.Join(parent, "main"), "", nil, "compose", "start", "--plan")

	if main.err != nil || strings.Contains(main.stdout, "shared") ||
		!strings.Contains(main.stdout, "docker compose --project-name shop up") {
		t.Errorf("the main checkout: %s, %v", main.stdout, main.err)
	}
}

func TestWorktreeSharedServerErrors(t *testing.T) {
	parent := sharedProject(t, "fix-login")
	directory := filepath.Join(parent, "fix-login")
	path := filepath.Join(directory, "taito.yaml")
	config, _ := os.ReadFile(path)

	write := func(old, replacement string) {
		t.Helper()

		if !strings.Contains(string(config), old) {
			t.Fatalf("no %q in the configuration", old)
		}

		changed := strings.Replace(string(config), old, replacement, 1)

		if err := os.WriteFile(path, []byte(changed), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("shared: [db]", "shared: [cache]")

	got := runIn(t, directory, "", nil, "compose", "start", "--plan")

	if got.err == nil || !strings.Contains(got.err.Error(),
		`compose.worktrees.shared names "cache", which is not a service of the Compose files: `+
			"their services are db, web") {
		t.Errorf("an unknown service: %v", got.err)
	}

	write("    dialect: postgres\n    name: shop\n", "    dialect: mysql\n    name: shop\n")

	got = runIn(t, directory, "", nil, "compose", "start", "--plan")

	if got.err == nil ||
		!strings.Contains(got.err.Error(), "needs PostgreSQL; remove db from shared") {
		t.Errorf("a MySQL server: %v", got.err)
	}
}

func TestComposeListAndPruneShared(t *testing.T) {
	parent := sharedProject(t, "fix-login", "kept")
	main := filepath.Join(parent, "main")
	common := filepath.Join(main, ".git")

	for _, name := range []string{"fix-login", "kept"} {
		if got := runIn(
			t,
			filepath.Join(parent, name),
			"",
			nil,
			"compose",
			"start",
			"--detach",
		); got.err != nil {
			t.Fatal(got.err)
		}
	}

	list := runIn(t, main, "", nil, "compose", "list")

	for _, want := range []string{"shared (by every worktree)", "shop-shared", "shop__fix_login", "shop__kept"} {
		if !strings.Contains(list.stdout, want) {
			t.Errorf("no %q in the list:\n%s", want, list.stdout)
		}
	}

	if names := runIn(t, main, "", nil, "-w", "shared", "links"); names.err == nil ||
		!strings.Contains(names.err.Error(), "its worktrees are fix-login, kept, main") {
		t.Errorf("--worktree shared: %v", names.err)
	}

	if err := os.RemoveAll(filepath.Join(parent, "fix-login")); err != nil {
		t.Fatal(err)
	}

	// With another worktree left, prune drops the database and keeps the
	// server.
	pruned := runIn(t, main, "", nil, "compose", "prune", "--yes")
	calls := pruned.runner.Text()

	for _, want := range []string{
		"--project-name shop-fix-login down --volumes",
		"docker compose --project-name shop-shared start",
		"--project-name shop-shared exec -T db sh -c",
		"dropdb --if-exists --force -h 127.0.0.1 -U \"${POSTGRES_USER:-postgres}\" ", "shop__fix_login",
	} {
		if !strings.Contains(calls, want) {
			t.Errorf("no %q in the calls of prune:\n%s", want, calls)
		}
	}

	if pruned.err != nil || strings.Contains(calls, "shop-shared down") ||
		strings.Contains(calls, "shop__kept") {
		t.Errorf("prune: %v\n%s", pruned.err, calls)
	}

	// The shared stack goes with the last worktree, and its number is free.
	last := runIn(t, main, "", nil, "-w", "kept", "compose", "prune", "--yes")
	calls = last.runner.Text()

	if last.err != nil || !strings.Contains(calls, "--project-name shop-kept down --volumes") ||
		!strings.Contains(calls, "--project-name shop-shared down --volumes") ||
		strings.Contains(calls, "dropdb") {
		t.Errorf("prune of the last worktree: %v\n%s", last.err, calls)
	}

	if entries, _ := worktree.Entries(common); len(entries) != 0 {
		t.Errorf("registry after the last prune: %+v", entries)
	}
}

// The short form of a command runs in the worktree that --worktree names,
// as its long form does: never against the database of the main checkout.
func TestWorktreeOptionWithShortForms(t *testing.T) {
	parent := worktreeProject(t, "fix")
	main := filepath.Join(parent, "main")

	long := runIn(t, main, "", nil, "-w", "fix", "--plan", "database", "drop", "app")

	if long.err != nil || !strings.Contains(long.stdout, "5533") {
		t.Fatalf("the long form: %s, %v", long.stdout, long.err)
	}

	for _, args := range [][]string{
		{"-w", "fix", "--plan", "db", "drop:app"},
		{"--worktree=fix", "--plan", "db", "drop:app"},
		{"-w", "fix", "--plan", "database", "drop:app"},
	} {
		if got := runIn(t, main, "", nil, args...); got.err != nil || got.stdout != long.stdout {
			t.Errorf("%v: %s, %v\nwant %s", args, got.stdout, got.err, long.stdout)
		}
	}

	// An option that routing did not see must not run another checkout.
	got := runIn(t, main, "", nil, "--plan", "db", "drop:app", "-w", "fix")

	if got.err == nil || strings.Contains(got.stdout, "dropdb") {
		t.Errorf("--worktree after a short form: %s, %v", got.stdout, got.err)
	}
}

// Two worktrees never get the same Compose project, nor that of the
// shared stack, whatever their directories are called.
func TestWorktreeProjectNamesAreUnique(t *testing.T) {
	parent := sharedProject(t, "fix", "shop-fix", "shop-shared", "shared")
	projects := map[string]string{}

	for _, name := range []string{"fix", "shop-fix", "shop-shared", "shared"} {
		got := runIn(t, filepath.Join(parent, name), "", nil, "compose", "start", "--plan")
		match := regexp.MustCompile(`--project-name (\S+) `).FindAllStringSubmatch(got.stdout, -1)

		if got.err != nil || len(match) == 0 {
			t.Fatalf("%s: %s, %v", name, got.stdout, got.err)
		}

		project := match[len(match)-1][1]

		if other, taken := projects[project]; taken || project == "shop-shared" ||
			project == "shop" {
			t.Errorf("%s runs as %s, as does %q", name, project, other)
		}

		projects[project] = name
	}
}

// The cleanup leaves a Compose project that a stack which stays has
// recorded too, and treats TAITO_WORKTREE as --worktree.
func TestComposePruneLeavesWhatOthersUse(t *testing.T) {
	parent := worktreeProject(t, "gone", "kept")
	main := filepath.Join(parent, "main")
	common := filepath.Join(main, ".git")

	for _, name := range []string{"gone", "kept"} {
		if got := runIn(
			t, filepath.Join(parent, name), "", nil, "compose", "start", "--detach",
		); got.err != nil {
			t.Fatal(got.err)
		}
	}

	gone, _ := filepath.EvalSymlinks(filepath.Join(parent, "gone"))

	// A branch that named its project after another stack.
	for _, name := range []string{"shop-kept", "shop"} {
		if err := worktree.AddProject(common, gone, name); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}

	pruned := runIn(t, main, "", nil, "compose", "prune", "--yes")
	calls := pruned.runner.Text()

	if pruned.err != nil || !strings.Contains(calls, "--project-name shop-gone down") ||
		strings.Contains(calls, "--project-name shop-kept down") ||
		strings.Contains(calls, "--project-name shop down") ||
		!strings.Contains(pruned.stderr, "Left the Compose project") {
		t.Errorf("prune: %s\n%s\n%v", pruned.stderr, calls, pruned.err)
	}

	// The worktree that the variable names is the one that is removed.
	t.Setenv(worktreeVariable, "kept")

	named := runIn(t, main, "", nil, "compose", "prune", "--plan")

	if named.err != nil || !strings.Contains(named.stdout, "--project-name shop-kept down") {
		t.Errorf("TAITO_WORKTREE=kept: %s, %v", named.stdout, named.err)
	}
}

// Two ports that are as far apart as two worktrees are would meet.
func TestWorktreePortsMustNotOverlap(t *testing.T) {
	parent := worktreeProject(t, "fix")
	linked := filepath.Join(parent, "fix")
	compose := worktreeCompose + "  api:\n    image: api\n    ports: [\"3100:3100\"]\n"

	if err := os.WriteFile(
		filepath.Join(linked, "compose.yaml"),
		[]byte(compose),
		0o644,
	); err != nil {
		t.Fatal(err)
	}

	got := runIn(t, linked, "", nil, "compose", "start", "--plan")

	if got.err == nil ||
		!strings.Contains(got.err.Error(), "the ports 3000 and 3100 of the stack are 100 apart") ||
		!strings.Contains(got.err.Error(), "such as 200") {
		t.Errorf("err = %v", got.err)
	}

	config := strings.Replace(
		worktreeConfig, "projectName: shop", "projectName: shop\n  worktrees: {portStep: 200}", 1,
	)

	if err := os.WriteFile(filepath.Join(linked, "taito.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}

	if got := runIn(t, linked, "", nil, "compose", "start", "--plan"); got.err != nil {
		t.Errorf("with a step of 200: %v", got.err)
	}
}

// The database port that compose.services publishes, and every port of a
// range, move with the worktree.
func TestWorktreePortsOfGeneratedDatabasesAndRanges(t *testing.T) {
	parent := worktreeProject(t, "fix")
	linked := filepath.Join(parent, "fix")
	config := strings.Replace(
		worktreeConfig,
		"projectName: shop",
		"projectName: shop\n  services:\n    db: {database: app}",
		1,
	)
	config = strings.Replace(config, "http://127.0.0.1:9999", "http://127.0.0.1:7001", 1)
	compose := `services:
  web:
    image: web
    ports:
      - "7000-7002:7000-7002"
  db:
    image: postgres
`

	for file, content := range map[string]string{"taito.yaml": config, "compose.yaml": compose} {
		if err := os.WriteFile(filepath.Join(linked, file), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	got := runIn(t, linked, "", nil, "config", "explain")

	for _, want := range []string{"TAITO_PORT_DB = 5533", "TAITO_PORT_WEB = 7100"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("no %q in config explain: %v\n%s", want, got.err, got.stdout)
		}
	}

	if got := runIn(t, linked, "", nil, "links"); !strings.Contains(got.stdout, "127.0.0.1:7101") {
		t.Errorf("the link into the range: %s, %v", got.stdout, got.err)
	}
}

// A command that only reads or plans records nothing for the cleanup to
// remove.
func TestInspectingAWorktreeRecordsNothing(t *testing.T) {
	parent := sharedProject(t, "fix")
	linked := filepath.Join(parent, "fix")
	common := filepath.Join(parent, "main", ".git")

	for _, args := range [][]string{
		{"config", "explain"}, {"compose", "start", "--plan"}, {"compose", "status"}, {"links"},
	} {
		if got := runIn(t, linked, "", nil, args...); got.err != nil {
			t.Fatalf("%v: %v", args, got.err)
		}
	}

	entries, _ := worktree.Entries(common)

	for _, entry := range entries {
		if len(entry.Projects) > 0 || len(entry.Databases) > 0 {
			t.Errorf("recorded %+v", entry)
		}
	}

	if got := runIn(t, linked, "", nil, "compose", "start", "--detach"); got.err != nil {
		t.Fatal(got.err)
	}

	entries, _ = worktree.Entries(common)
	recorded := 0

	for _, entry := range entries {
		recorded += len(entry.Projects) + len(entry.Databases)
	}

	if recorded < 3 {
		t.Errorf("a start recorded %+v", entries)
	}
}

// Stopping or recreating a service that the worktrees share asks first.
func TestSharedServiceChangeAsks(t *testing.T) {
	parent := sharedProject(t, "fix")
	linked := filepath.Join(parent, "fix")

	for _, args := range [][]string{{"compose", "stop", "db"}, {"compose", "recreate", "db"}} {
		got := runIn(t, linked, "", nil, args...)

		if got.err == nil || strings.Contains(got.runner.Text(), "shop-shared") {
			t.Errorf("%v ran without a yes: %v\n%s", args, got.err, got.runner.Text())
		}

		yes := runIn(t, linked, "", nil, append(args, "--yes")...)

		if yes.err != nil || !strings.Contains(yes.runner.Text(), "--project-name shop-shared") {
			t.Errorf("%v --yes: %v\n%s", args, yes.err, yes.runner.Text())
		}
	}

	// A service of the worktree itself needs no question.
	if got := runIn(t, linked, "", nil, "compose", "stop", "web"); got.err != nil {
		t.Errorf("compose stop web: %v", got.err)
	}
}
