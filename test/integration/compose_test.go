//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const composeFile = `services:
  app:
    build: .
    command: [sleep, infinity]
    environment:
      GREETING: hello
    network_mode: none
    stop_signal: SIGKILL
  worker:
    image: busybox:1.37
    command: [sh, -c, "echo worker started; sleep infinity"]
    network_mode: none
    stop_signal: SIGKILL
`

func TestComposeCommandsAndTasks(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("taito-integration-%d", os.Getpid())
	p := newProject(t, `version: 1
compose:
  projectName: `+name+`
  targets:
    web: app
    jobs: worker
tasks:
  greet:
    command: [sh, -c, 'echo "hello $1"', greet]
  boxed:
    image: busybox:1.37
    workingDirectory: data
    command: [sh, -c, 'echo "in $(pwd) as $(id -u)"; cat note.txt']
`)
	p.write("compose.yaml", composeFile)
	p.write("Dockerfile", "FROM busybox:1.37\nCOPY message.txt /message.txt\n")
	p.write("message.txt", "first build\n")
	p.write("data/note.txt", "a note\n")
	p.dockerClient()

	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "--project-name", name, "down", "--volumes", "--rmi", "local", "--timeout", "0").Run()
		// After "taito compose down" the project is gone, and with it the
		// link to the image that it built.
		_ = exec.Command("docker", "image", "rm", "--force", name+"-app").Run()
	})

	t.Run("start and status", func(t *testing.T) {
		p.ok("", "compose", "start", "--detach")

		if out := p.ok("", "compose", "status"); !strings.Contains(out, name+"-app-1") || !strings.Contains(out, name+"-worker-1") {
			t.Fatalf("status: %s", out)
		}
	})

	t.Run("exec", func(t *testing.T) {
		if got := p.ok("", "compose", "exec", "web", "printenv", "GREETING"); strings.TrimSpace(got) != "hello" {
			t.Fatalf("GREETING: %q", got)
		}

		if got := p.ok("piped in\n", "compose", "exec", "web", "cat"); got != "piped in\n" {
			t.Fatalf("stdin through exec: %q", got)
		}

		if out := p.taito("", "compose", "exec", "web", "sh", "-c", "exit 7"); out.code != 7 {
			t.Fatalf("exit status of exec: %d\n%s", out.code, out.stderr)
		}
	})

	t.Run("copy files", func(t *testing.T) {
		p.write("seed.txt", "copied by taito\n")
		p.ok("", "compose", "copy-to", "web", "seed.txt", "/tmp/seed.txt")

		if got := p.ok("", "compose", "exec", "web", "cat", "/tmp/seed.txt"); got != "copied by taito\n" {
			t.Fatalf("file in the container: %q", got)
		}

		p.ok("", "compose", "copy-from", "web", "/message.txt", "back.txt")

		if got := p.read("back.txt"); got != "first build\n" {
			t.Fatalf("file copied back: %q", got)
		}
	})

	t.Run("run", func(t *testing.T) {
		if got := p.ok("", "compose", "run", "jobs", "echo", "one-off"); strings.TrimSpace(got) != "one-off" {
			t.Fatalf("run: %q", got)
		}

		if out := p.taito("", "compose", "run", "jobs", "sh", "-c", "exit 3"); out.code != 3 {
			t.Fatalf("exit status of run: %d\n%s", out.code, out.stderr)
		}
	})

	t.Run("stop and restart", func(t *testing.T) {
		p.ok("", "compose", "stop", "jobs")

		if out := p.taito("", "compose", "exec", "jobs", "true"); out.code == 0 {
			t.Fatal("exec in a stopped service succeeded")
		}

		p.ok("", "compose", "restart", "--detach")
		p.ok("", "compose", "exec", "jobs", "true")
	})

	t.Run("recreate", func(t *testing.T) {
		p.write("message.txt", "second build\n")
		p.ok("", "compose", "recreate", "web")

		if got := p.ok("", "compose", "exec", "web", "cat", "/message.txt"); got != "second build\n" {
			t.Fatalf("file of the rebuilt image: %q", got)
		}
	})

	t.Run("down", func(t *testing.T) {
		p.ok("", "compose", "down")

		if out := p.ok("", "compose", "status"); strings.Contains(out, name+"-app-1") {
			t.Fatalf("status after down: %s", out)
		}
	})

	t.Run("tasks", func(t *testing.T) {
		if got := p.ok("", "task", "run", "greet", "World"); strings.TrimSpace(got) != "hello World" {
			t.Fatalf("task: %q", got)
		}

		// A task with an image runs in a container, in its working
		// directory under the mounted project, as the current user.
		want := fmt.Sprintf("in /project/data as %d\na note\n", os.Getuid())

		if got := p.ok("", "task", "run", "boxed"); got != want {
			t.Fatalf("container task: %q, want %q", got, want)
		}

		if out := p.taito("", "task", "run", "greet", "--", "x"); out.code != 0 {
			t.Fatalf("task with --: %s", out.stderr)
		}
	})
}
