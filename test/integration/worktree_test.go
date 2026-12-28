//go:build integration

package integration

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Two checkouts of a project, the main one and a linked git worktree, run
// their stacks at the same time: each has its own containers, ports and
// database, and a change of the database of one does not reach the other.
// When the worktree is removed, compose prune removes its stack and leaves
// the main checkout alone.
func TestWorktreeStacks(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	low, high := freePortPair(t)

	name := fmt.Sprintf("taito-worktree-%d", os.Getpid())
	p := newProject(t, fmt.Sprintf(`version: 1
compose:
  projectName: %s
  worktrees:
    portStep: %d
databases:
  app:
    dialect: postgres
    name: shop
    host: 127.0.0.1
    port: %d
    user: postgres
    passwordEnv: SHOP_PASSWORD
links:
  database: { url: "http://localhost:%d" }
`, name, high-low, low, low))
	p.write("compose.yaml", fmt.Sprintf(`services:
  db:
    image: %s
    environment:
      POSTGRES_PASSWORD: %s
      POSTGRES_DB: shop
    stop_signal: SIGKILL
    ports:
      - "127.0.0.1:%d:5432"
    volumes:
      - data:/var/lib/postgresql/data
volumes:
  data:
`, postgresImage, databasePassword, low))
	p.write(".gitignore", ".taito/tmp/\n")
	p.dockerClient()

	git := func(directory string, args ...string) {
		t.Helper()

		cmd := exec.Command("git", append([]string{
			"-c",
			"user.name=test",
			"-c",
			"user.email=test@example.com",
			"-c",
			"init.defaultBranch=main",
		}, args...)...)
		cmd.Dir = directory

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}

	git(p.root, "init", "--quiet")
	git(p.root, "add", "--all")
	git(p.root, "commit", "--quiet", "--message", "init")

	linked := *p
	linked.root = filepath.Join(filepath.Dir(p.root), "fix-login")
	git(p.root, "worktree", "add", "--quiet", linked.root, "-b", "fix-login")

	stack := name + "-fix-login"

	t.Cleanup(func() {
		for _, project := range []string{name, stack} {
			_ = exec.Command("docker", "compose", "--project-name", project,
				"down", "--volumes", "--timeout", "0").Run()
		}
	})

	listening := func(port int) bool {
		for range 60 {
			connection, err := net.DialTimeout(
				"tcp",
				net.JoinHostPort("127.0.0.1", strconv.Itoa(port)),
				time.Second,
			)

			if err == nil {
				_ = connection.Close()

				return true
			}

			time.Sleep(500 * time.Millisecond)
		}

		return false
	}

	query := func(checkout *project, sql string) result {
		t.Helper()

		var out result

		// The server takes a moment to accept connections after its start.
		for range 60 {
			out = checkout.taito(
				"",
				"compose",
				"exec",
				"db",
				"psql",
				"--username",
				"postgres",
				"--dbname",
				"shop",
				"--tuples-only",
				"--command",
				sql,
			)

			if out.code == 0 {
				break
			}

			time.Sleep(500 * time.Millisecond)
		}

		return out
	}

	p.ok("", "compose", "start", "--detach")

	started := linked.taito("", "compose", "start", "--detach")

	if started.code != 0 || !strings.Contains(started.stderr, "Worktree fix-login (instance 1)") {
		t.Fatalf("start in the worktree: %s", started.stderr)
	}

	if !listening(low) || !listening(high) {
		t.Fatalf("the databases do not listen on %d and %d", low, high)
	}

	if out := linked.ok("", "database", "connect", "app", "--plan"); !strings.Contains(
		out, fmt.Sprintf("-p %d ", high)) {
		t.Fatalf("the database commands of the worktree: %s", out)
	}

	if out := linked.ok("", "links"); !strings.Contains(out, fmt.Sprintf("localhost:%d", high)) {
		t.Fatalf("the links of the worktree: %s", out)
	}

	// A migration of the worktree stays in the database of the worktree.
	if out := query(&linked, "create table only_in_worktree (id int)"); out.code != 0 {
		t.Fatalf("create a table in the worktree: %s", out.stderr)
	}

	count := "select count(*) from pg_tables where tablename = 'only_in_worktree'"

	if out := query(&linked, count); strings.TrimSpace(out.stdout) != "1" {
		t.Fatalf("the table in the worktree: %q %s", out.stdout, out.stderr)
	}

	if out := query(p, count); strings.TrimSpace(out.stdout) != "0" {
		t.Fatalf("the table of the worktree is in the main checkout: %q %s", out.stdout, out.stderr)
	}

	list := p.ok("", "compose", "list")

	if !strings.Contains(list, stack) || !strings.Contains(list, "main (here)") ||
		strings.Count(list, "running(1)") != 2 {
		t.Fatalf("compose list:\n%s", list)
	}

	// Nothing is removed while the worktree exists.
	if out := p.ok("", "compose", "prune", "--yes"); !strings.Contains(out, "Nothing to remove") {
		t.Fatalf("prune with every worktree present: %s", out)
	}

	git(p.root, "worktree", "remove", "--force", linked.root)

	if out := p.ok("", "compose", "list"); !strings.Contains(out, "1 of the worktrees is gone") {
		t.Fatalf("compose list after the removal:\n%s", out)
	}

	if out := p.ok(
		"",
		"compose",
		"prune",
		"--yes",
	); !strings.Contains(
		out,
		"Removed the stack of fix-login",
	) {
		t.Fatalf("prune: %s", out)
	}

	containers := docker(t, "ps", "--all", "--format", "{{.Names}}")
	volumes := docker(t, "volume", "ls", "--format", "{{.Name}}")

	if strings.Contains(containers, stack) || strings.Contains(volumes, stack+"_data") {
		t.Fatalf("the stack of the worktree is left:\n%s\n%s", containers, volumes)
	}

	if !strings.Contains(containers, name+"-db-1") || !strings.Contains(volumes, name+"_data") {
		t.Fatalf("the stack of the main checkout is gone:\n%s\n%s", containers, volumes)
	}

	if out := query(p, "select 1"); strings.TrimSpace(out.stdout) != "1" {
		t.Fatalf("the database of the main checkout: %s", out.stderr)
	}

	p.ok("", "compose", "down", "--volumes")
}

// With compose.worktrees.shared two worktrees use one PostgreSQL server,
// each with a database of its own on it: a table of one is not in the
// other. compose prune drops the database of a removed worktree, also when
// the server is stopped, and removes the server with the last worktree.
func TestWorktreeSharedServer(t *testing.T) {
	t.Parallel()

	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	// The shared stack is instance 2, after the first worktree: its port
	// is that of the main checkout plus two steps.
	published, _ := strconv.Atoi(freePort(t))
	step := 10
	low := published - 2*step

	name := fmt.Sprintf("taito-shared-%d", os.Getpid())
	p := newProject(t, fmt.Sprintf(`version: 1
compose:
  projectName: %s
  worktrees:
    portStep: %d
    shared: [db]
databases:
  app:
    dialect: postgres
    name: shop
    host: 127.0.0.1
    port: %d
    user: postgres
    passwordEnv: SHOP_PASSWORD
`, name, step, low))
	p.write("compose.yaml", fmt.Sprintf(`services:
  web:
    image: %[1]s
    command: [sleep, infinity]
    stop_signal: SIGKILL
    environment:
      PGHOST: db
      PGUSER: postgres
      PGPASSWORD: %[2]s
      PGDATABASE: ${TAITO_DATABASE_APP_NAME:-shop}
    depends_on:
      db:
        condition: service_healthy
  db:
    image: %[1]s
    environment:
      POSTGRES_PASSWORD: %[2]s
      POSTGRES_DB: shop
    stop_signal: SIGKILL
    ports:
      - "127.0.0.1:%[3]d:5432"
    healthcheck:
      test: [CMD, pg_isready, -h, 127.0.0.1, -U, postgres]
      interval: 1s
      retries: 60
    volumes:
      - data:/var/lib/postgresql/data
volumes:
  data:
`, postgresImage, databasePassword, low))
	p.write(".gitignore", ".taito/tmp/\n")
	p.dockerClient()

	git := func(args ...string) {
		t.Helper()

		cmd := exec.Command("git", append([]string{
			"-c", "user.name=test", "-c", "user.email=test@example.com",
			"-c", "init.defaultBranch=main",
		}, args...)...)
		cmd.Dir = p.root

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}

	git("init", "--quiet")
	git("add", "--all")
	git("commit", "--quiet", "--message", "init")

	first, second := *p, *p
	first.root = filepath.Join(filepath.Dir(p.root), "first")
	second.root = filepath.Join(filepath.Dir(p.root), "second")
	git("worktree", "add", "--quiet", first.root, "-b", "first")
	git("worktree", "add", "--quiet", second.root, "-b", "second")

	shared := name + "-shared"

	t.Cleanup(func() {
		for _, project := range []string{name + "-first", name + "-second", shared} {
			_ = exec.Command("docker", "compose", "--project-name", project,
				"down", "--volumes", "--timeout", "0").Run()
		}
	})

	query := func(checkout *project, sql string) string {
		t.Helper()

		return strings.TrimSpace(checkout.ok("", "compose", "exec", "web",
			"psql", "--tuples-only", "--no-align", "--command", sql))
	}

	first.ok("", "compose", "start", "--detach")
	second.ok("", "compose", "start", "--detach")
	// A second start finds the database, and creates nothing.
	second.ok("", "compose", "start", "--detach")

	if got := query(&first, "select current_database()"); got != "shop__first" {
		t.Fatalf("the database of the first worktree: %q", got)
	}

	query(&first, "create table only_in_first (id int)")

	count := "select count(*) from pg_tables where tablename = 'only_in_first'"

	if got := query(&second, "select current_database()"); got != "shop__second" {
		t.Fatalf("the database of the second worktree: %q", got)
	}

	if got := query(&second, count); got != "0" {
		t.Fatalf("the table of the first worktree is in the second: %q", got)
	}

	// One server runs for both, on the port of the shared stack.
	containers := docker(t, "ps", "--format", "{{.Names}} {{.Ports}}")

	if !strings.Contains(
		containers,
		fmt.Sprintf("%s-db-1 127.0.0.1:%d->5432", shared, published),
	) ||
		strings.Contains(containers, name+"-first-db") ||
		strings.Contains(containers, name+"-second-db") {
		t.Fatalf("the containers:\n%s", containers)
	}

	if out := first.ok("", "database", "connect", "app", "--plan"); !strings.Contains(
		out, fmt.Sprintf("-p %d -d shop__first", published)) {
		t.Fatalf("the database commands of the first worktree: %s", out)
	}

	// A command for the shared service reaches the shared server.
	if out := first.ok(
		"",
		"compose",
		"exec",
		"db",
		"psql",
		"--username",
		"postgres",
		"--tuples-only",
		"--no-align",
		"--command",
		"select string_agg(datname, ',' order by datname) from pg_database where datname like 'shop%'",
	); strings.TrimSpace(out) != "shop,shop__first,shop__second" {
		t.Fatalf("the databases of the shared server: %q", out)
	}

	// Prune drops the database of the removed worktree, with the server
	// stopped, and keeps the server and the other database.
	git("worktree", "remove", "--force", second.root)
	docker(t, "compose", "--project-name", shared, "stop", "--timeout", "0")

	if out := p.ok(
		"",
		"compose",
		"prune",
		"--yes",
	); !strings.Contains(
		out,
		"Removed the stack of second",
	) {
		t.Fatalf("prune: %s", out)
	}

	if out := first.ok(
		"",
		"compose",
		"exec",
		"db",
		"psql",
		"--username",
		"postgres",
		"--tuples-only",
		"--no-align",
		"--command",
		"select string_agg(datname, ',' order by datname) from pg_database where datname like 'shop%'",
	); strings.TrimSpace(out) != "shop,shop__first" {
		t.Fatalf("the databases after prune: %q", out)
	}

	if got := query(&first, count); got != "1" {
		t.Fatalf("the table of the first worktree after prune: %q", got)
	}

	// The shared stack goes with the last worktree.
	if out := p.ok("", "--worktree", "first", "compose", "prune", "--yes"); !strings.Contains(
		out, "Removed the stack of first") {
		t.Fatalf("prune of the last worktree: %s", out)
	}

	left := docker(t, "ps", "--all", "--format", "{{.Names}}") +
		docker(t, "volume", "ls", "--format", "{{.Name}}")

	if strings.Contains(left, name) {
		t.Fatalf("containers or volumes are left:\n%s", left)
	}
}

// freePortPair returns two free ports that are at most the largest
// portStep apart, lower first. The system hands out ports from a range
// that is wider than that, so it asks until two are near enough.
func freePortPair(t *testing.T) (low, high int) {
	t.Helper()

	const maxStep = 10000

	low, _ = strconv.Atoi(freePort(t))

	for range 100 {
		high, _ = strconv.Atoi(freePort(t))

		if low > high {
			low, high = high, low
		}

		if high != low && high-low <= maxStep {
			return low, high
		}
	}

	t.Skip("found no two free ports within the largest portStep")

	return 0, 0
}
