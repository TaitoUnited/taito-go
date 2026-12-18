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

	first, second := freePort(t), freePort(t)
	low, _ := strconv.Atoi(first)
	high, _ := strconv.Atoi(second)

	if low > high {
		low, high = high, low
	}

	if low == high {
		t.Skip("found only one free port")
	}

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
