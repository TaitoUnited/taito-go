package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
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
			"status",
			"--plan",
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

	var stacks []worktreeStack

	if err := json.Unmarshal([]byte(got.stdout), &stacks); err != nil || len(stacks) != 3 {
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
