//go:build integration

package integration

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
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
    volumes:
      - state:/state
  worker:
    image: busybox:1.37
    command: [sh, -c, "echo worker started; sleep infinity"]
    network_mode: none
    stop_signal: SIGKILL
    deploy:
      replicas: 2
volumes:
  state:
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
  boxed-words:
    image: busybox:1.37
    command: true && printf '<%s>'
  steps:
    commands: [echo one, 'printf "<%s>" "$@"', echo]
  show-key:
    command: [printenv, LOCAL_KEY]
    secretRefs: {LOCAL_KEY: local-key}
secrets:
  local-key:
    file: {path: secrets/local/shop-local-api-key.secret}
`)
	p.write("compose.yaml", composeFile)
	p.write("Dockerfile", "FROM busybox:1.37\nCOPY message.txt /message.txt\n")
	p.write("message.txt", "first build\n")
	p.write("data/note.txt", "a note\n")
	p.dockerClient()

	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "--project-name", name, "down", "--volumes", "--rmi", "local", "--timeout", "0").
			Run()
		// After "taito compose down" the project is gone, and with it the
		// link to the image that it built.
		_ = exec.Command("docker", "image", "rm", "--force", name+"-app").Run()
	})

	t.Run("start and status", func(t *testing.T) {
		p.ok("", "compose", "start", "--detach")

		out := p.ok("", "compose", "status")

		if !strings.Contains(out, name+"-app-1") || !strings.Contains(out, name+"-worker-1") {
			t.Fatalf("status: %s", out)
		}
	})

	// --index counts the replicas of a service from zero.
	t.Run("replicas", func(t *testing.T) {
		first := strings.TrimSpace(p.ok("", "compose", "exec", "--index", "0", "jobs", "hostname"))
		second := strings.TrimSpace(p.ok("", "compose", "exec", "--index", "1", "jobs", "hostname"))

		if first == "" || second == "" || first == second {
			t.Fatalf("hostnames of the replicas: %q and %q", first, second)
		}

		if out := p.taito("", "compose", "exec", "--index", "2", "jobs", "true"); out.code == 0 {
			t.Fatal("exec in a replica that does not exist succeeded")
		}
	})

	// logs prints what the service has written and follows it until an
	// interrupt.
	t.Run("logs", func(t *testing.T) {
		logs := p.start("compose", "logs", "--index", "1", "jobs")
		logs.waitFor("worker started")

		if out := logs.interrupt(); strings.Count(out.stdout, "worker started") != 1 {
			t.Fatalf("logs of one replica: %s\n%s", out.stdout, out.stderr)
		}
	})

	// The short forms run the same commands.
	t.Run("short forms", func(t *testing.T) {
		if got := p.ok("", "exec:web", "printenv", "GREETING"); strings.TrimSpace(got) != "hello" {
			t.Fatalf("exec:web: %q", got)
		}

		p.ok("", "stop:jobs")

		if out := p.taito("", "exec:jobs", "true"); out.code == 0 {
			t.Fatal("exec in a service that stop:jobs stopped succeeded")
		}

		p.ok("", "start", "--detach")
		p.ok("", "exec:jobs", "true")

		if out := p.ok("", "status"); !strings.Contains(out, name+"-worker-1") {
			t.Fatalf("status: %s", out)
		}

		// Two words, also joined with a hyphen, and arguments with colons.
		p.write("short.txt", "copied by a short form\n")
		p.ok("", "copy", "to:web", "short.txt", "/tmp/short.txt")
		p.ok("", "copy-from:web", "/tmp/short.txt", "short-back.txt")

		if got := p.read("short-back.txt"); got != "copied by a short form\n" {
			t.Fatalf("file copied back: %q", got)
		}

		if got := p.ok("", "exec:web", "echo", "a:b:c"); strings.TrimSpace(got) != "a:b:c" {
			t.Fatalf("an argument with colons: %q", got)
		}

		// A command of the long form takes the address too.
		if got := p.ok(
			"",
			"compose",
			"exec:web",
			"printenv",
			"GREETING",
		); strings.TrimSpace(
			got,
		) != "hello" {
			t.Fatalf("compose exec:web: %q", got)
		}

		// An unknown command fails at once, with the closest name.
		if out := p.taito("", "statsu"); out.code != 2 ||
			!strings.Contains(out.stderr, `unknown command "statsu"; did you mean "status"?`) {
			t.Fatalf("an unknown command: %d\n%s", out.code, out.stderr)
		}
	})

	t.Run("exec", func(t *testing.T) {
		got := p.ok("", "compose", "exec", "web", "printenv", "GREETING")

		if strings.TrimSpace(got) != "hello" {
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

		got := p.ok("", "compose", "exec", "web", "cat", "/tmp/seed.txt")

		if got != "copied by taito\n" {
			t.Fatalf("file in the container: %q", got)
		}

		p.ok("", "compose", "copy-from", "web", "/message.txt", "back.txt")

		if got := p.read("back.txt"); got != "first build\n" {
			t.Fatalf("file copied back: %q", got)
		}
	})

	t.Run("run", func(t *testing.T) {
		got := p.ok("", "compose", "run", "jobs", "echo", "one-off")

		if strings.TrimSpace(got) != "one-off" {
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

		got := p.ok("", "compose", "exec", "web", "cat", "/message.txt")

		if got != "second build\n" {
			t.Fatalf("file of the rebuilt image: %q", got)
		}
	})

	// --clean rebuilds the image and recreates the containers, so a file
	// written into a container is gone, and one in a named volume stays.
	t.Run("start --clean", func(t *testing.T) {
		p.write("message.txt", "third build\n")
		p.ok(
			"",
			"compose",
			"exec",
			"web",
			"sh",
			"-c",
			"echo kept > /state/kept.txt; echo lost > /tmp/lost.txt",
		)
		p.ok("", "compose", "start", "--detach", "--clean")

		got := p.ok("", "compose", "exec", "web", "cat", "/message.txt", "/state/kept.txt")

		if got != "third build\nkept\n" {
			t.Fatalf("after start --clean: %q", got)
		}

		if out := p.taito("", "compose", "exec", "web", "cat", "/tmp/lost.txt"); out.code == 0 {
			t.Fatal("a file of the old container survived start --clean")
		}
	})

	t.Run("down", func(t *testing.T) {
		p.ok("", "compose", "down")

		if out := p.ok("", "compose", "status"); strings.Contains(out, name+"-app-1") {
			t.Fatalf("status after down: %s", out)
		}

		// The volume outlives down, and not down --volumes.
		p.ok("", "compose", "start", "--detach")

		if got := p.ok("", "compose", "exec", "web", "cat", "/state/kept.txt"); got != "kept\n" {
			t.Fatalf("volume after down: %q", got)
		}

		p.ok("", "compose", "down", "--volumes")

		if exec.Command("docker", "volume", "inspect", name+"_state").Run() == nil {
			t.Fatal("the volume survived down --volumes")
		}
	})

	t.Run("tasks", func(t *testing.T) {
		got := p.ok("", "task", "run", "greet", "World")

		if strings.TrimSpace(got) != "hello World" {
			t.Fatalf("task: %q", got)
		}

		// A task with an image runs in a container, in its working
		// directory under the mounted project, as the current user.
		want := fmt.Sprintf("in /project/data as %d\na note\n", os.Getuid())

		if got := p.ok("", "task", "run", "boxed"); got != want {
			t.Fatalf("container task: %q, want %q", got, want)
		}

		if got := p.ok("", "task", "run", "boxed-words", "a;id", "$(id)"); got != "<a;id><$(id)>" {
			t.Fatalf("arguments of a container task: %q", got)
		}

		if got := p.ok("", "task", "run", "steps", "a b", "c"); got != "one\n<a b><c>\n" {
			t.Fatalf("arguments of steps: %q", got)
		}

		if got := p.ok(
			"",
			"boxed-words",
			"-h",
		); !strings.Contains(
			got,
			"Usage: taito-go boxed-words",
		) {
			t.Fatalf("help of a task: %q", got)
		}

		if out := p.taito("", "task", "run", "greet", "--", "x"); out.code != 0 {
			t.Fatalf("task with --: %s", out.stderr)
		}
	})

	// A secret in a file of the project works without --env: the commands
	// run in local, and the file is local.
	t.Run("local secret file", func(t *testing.T) {
		out := p.taito("", "secret", "read", "local-key")

		if out.code == 0 ||
			!strings.Contains(out.stderr, "taito-go secret write --create local-key") {
			t.Fatalf("missing file: %d\n%s", out.code, out.stderr)
		}

		p.ok("api value", "secret", "write", "--create", "local-key")

		if got := p.read("secrets/local/shop-local-api-key.secret"); got != "api value" {
			t.Fatalf("file: %q", got)
		}

		if got := p.ok("", "task", "run", "show-key"); got != "api value\n" {
			t.Fatalf("task with the secret: %q", got)
		}

		// Without a generate setting, the new value is typed: a run without
		// a terminal keeps the one that is there.
		if out := p.taito("", "secret", "update", "local-key"); out.code == 0 ||
			!strings.Contains(out.stderr, "has no generate setting") ||
			p.ok("", "secret", "read", "local-key") != "api value" {
			t.Fatalf("update without a terminal: %d\n%s", out.code, out.stderr)
		}

		p.ok("", "secret", "generate", "--replace", "--type", "string", "local-key")

		if got := p.ok("", "secret", "read", "local-key"); len(got) != 40 {
			t.Fatalf("generated: %q", got)
		}
	})
}

// The Compose file reads variables of taito.yaml and values of Taito, one
// of them in a name that Compose needs before it starts anything.
const variablesComposeFile = `services:
  app:
    image: busybox:1.37
    command: [sleep, infinity]
    container_name: ${TAITO_COMPOSE_PROJECT}-${TAITO_ENV}-app
    environment:
      GREETING: ${GREETING} from ${TAITO_PROJECT}
      PUBLIC_URL: ${PUBLIC_URL}
      REPLICAS: "${REPLICAS}"
    network_mode: none
    stop_signal: SIGKILL
`

func TestComposeInterpolatesVariables(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("taito-integration-variables-%d", os.Getpid())
	p := newProject(t, `version: 1
name: shop
variables:
  DOMAIN: example.com
  GREETING: hello
  PUBLIC_URL: https://${var.DOMAIN}
  REPLICAS: 2
compose:
  projectName: `+name+`
tasks:
  show:
    command: [sh, -c, 'echo "$GREETING $PUBLIC_URL $TAITO_ENV $TAITO_PROJECT"']
  boxed:
    image: busybox:1.37
    command: [sh, -c, 'echo "$GREETING $PUBLIC_URL $TAITO_ENV $TAITO_PROJECT"']
environments:
  local:
    variables:
      DOMAIN: localhost
`)
	p.write("compose.yaml", variablesComposeFile)
	p.dockerClient()

	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "--project-name", name, "down", "--volumes", "--timeout", "0").
			Run()
	})

	// A variable that taito.yaml sets is not unset for Compose: no warning
	// before the command.
	out := p.taito("", "compose", "start", "--detach")

	if out.code != 0 || strings.Contains(out.stderr, "not set") {
		t.Fatalf("start: exit status %d\n%s", out.code, out.stderr)
	}

	if status := p.ok("", "compose", "status"); !strings.Contains(status, name+"-local-app") {
		t.Fatalf("status: %s", status)
	}

	got := p.ok("", "compose", "exec", "app", "sh", "-c", `echo "$GREETING|$PUBLIC_URL|$REPLICAS"`)

	if strings.TrimSpace(got) != "hello from shop|https://localhost|2" {
		t.Fatalf("environment of the container: %q", got)
	}

	// Tasks get the same values, on the host and in a container.
	for _, task := range []string{"show", "boxed"} {
		if got := strings.TrimSpace(
			p.ok("", "task", "run", task),
		); got != "hello https://localhost local shop" {
			t.Fatalf("task %s: %q", task, got)
		}
	}

	// A variable that nothing sets is still reported.
	p.write("compose.yaml", strings.Replace(variablesComposeFile, "${GREETING}", "${NOT_SET}", 1))

	if out := p.taito(
		"",
		"compose",
		"start",
		"--detach",
	); !strings.Contains(
		out.stderr,
		"NOT_SET",
	) {
		t.Fatalf("start with an unset variable: %s", out.stderr)
	}

	if out := p.taito(
		"",
		"config",
		"validate",
	); !strings.Contains(
		out.stderr,
		"compose.yaml reads NOT_SET",
	) {
		t.Fatalf("validate: %s", out.stderr)
	}

	p.ok("", "compose", "down")
}

const servicesComposeFile = `services:
  server:
    image: busybox:1.37
    command: [sleep, infinity]
    stop_signal: SIGKILL
  database:
    image: busybox:1.37
    command: [sleep, infinity]
    stop_signal: SIGKILL
`

// compose.services gives the services of the Compose file their secrets,
// and a database its published port and the variables of its image,
// through a Compose file that Taito writes for the time of each command.
func TestComposeServices(t *testing.T) {
	t.Parallel()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	name := fmt.Sprintf("taito-integration-services-%d", os.Getpid())
	p := newProject(t, fmt.Sprintf(`version: 1
name: shop
databases:
  app:
    dialect: postgres
    host: database
    name: shop
    user: shop_app
    passwordSecret: db-password
    proxy:
      local:
        port: %d
secrets:
  db-password:
    file: {path: secrets/local/db-password}
  api-key:
    file: {path: secrets/local/api-key}
compose:
  projectName: %s
  services:
    database:
      database: app
    server:
      secretFiles:
        DATABASE_PASSWORD: db-password
      secretRefs:
        API_KEY: api-key
tasks:
  show:
    compose: {service: server}
    command: [sh, -c, 'cat /run/secrets/DATABASE_PASSWORD; echo " $API_KEY"']
`, port, name))
	p.write("compose.yaml", servicesComposeFile)
	p.write("secrets/local/db-password", "local-password")
	p.write("secrets/local/api-key", "local-key")
	p.dockerClient()

	t.Cleanup(func() {
		_ = exec.Command("docker", "compose", "--project-name", name, "down", "--volumes", "--timeout", "0").
			Run()
	})

	p.ok("", "config", "validate")
	p.ok("", "compose", "start", "--detach")

	// The secrets reach the service as a file and as a variable.
	if got := p.ok(
		"",
		"compose",
		"exec",
		"server",
		"sh",
		"-c",
		`cat /run/secrets/DATABASE_PASSWORD; echo " $API_KEY"`,
	); strings.TrimSpace(got) != "local-password local-key" {
		t.Fatalf("secrets of server: %q", got)
	}

	// The database gets the variables of its image, the file of its
	// password, and its port on the loopback address.
	if got := p.ok(
		"",
		"compose",
		"exec",
		"database",
		"sh",
		"-c",
		`echo "$POSTGRES_DB $POSTGRES_USER $(cat "$POSTGRES_PASSWORD_FILE")"`,
	); strings.TrimSpace(got) != "shop shop_app local-password" {
		t.Fatalf("variables of database: %q", got)
	}

	if status := p.ok("", "compose", "status"); !strings.Contains(
		status, fmt.Sprintf("127.0.0.1:%d->5432/tcp", port),
	) {
		t.Fatalf("status: %s", status)
	}

	// A second start finds the same configuration and recreates nothing.
	if out := p.taito("", "compose", "start", "--detach"); out.code != 0 ||
		strings.Contains(out.stderr, "Recreate") {
		t.Fatalf("second start: exit status %d\n%s", out.code, out.stderr)
	}

	// A task that runs in a new container of the service gets them too.
	if got := p.ok(
		"",
		"task",
		"run",
		"show",
	); strings.TrimSpace(
		got,
	) != "local-password local-key" {
		t.Fatalf("task show: %q", got)
	}

	// config prints the merged configuration, without the value of the
	// secret of a variable.
	config := p.ok("", "compose", "config")

	if !strings.Contains(config, "POSTGRES_DB: shop") || strings.Contains(config, "local-key") {
		t.Fatalf("config: %s", config)
	}

	// The generated file is gone after each command.
	if _, err := os.Stat(
		filepath.Join(p.root, ".taito/tmp/rendered/compose-local.yaml"),
	); !os.IsNotExist(
		err,
	) {
		t.Fatalf("the generated Compose file is left: %v", err)
	}

	// What the Compose file sets too is an error, not a silent override.
	p.write("compose.yaml", strings.Replace(
		servicesComposeFile,
		"  database:\n",
		"  database:\n    ports: ['"+fmt.Sprint(port)+":5432']\n",
		1,
	))

	if out := p.taito("", "compose", "status"); out.code == 0 ||
		!strings.Contains(
			out.stderr,
			"publishes the port 5432, which compose.services.database publishes too",
		) {
		t.Fatalf("overlap: exit status %d\n%s", out.code, out.stderr)
	}

	p.write("compose.yaml", servicesComposeFile)
	p.ok("", "compose", "down", "--volumes")
}
