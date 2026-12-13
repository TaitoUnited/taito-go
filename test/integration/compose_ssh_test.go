//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// dindImage is the base of the server of the Compose over SSH test: a
// Docker engine, to which the test adds an SSH server.
const dindImage = "docker:29-dind"

// serverDockerfile builds a server with Docker and an SSH user, deploy,
// who may use Docker. The start script installs the public key of the
// test and runs sshd next to the Docker engine.
const serverDockerfile = `FROM ` + dindImage + `
RUN apk add --no-cache openssh-server \
 && (addgroup -S docker 2>/dev/null || true) \
 && adduser -D -s /bin/sh -G docker deploy \
 && echo 'deploy:*' | chpasswd -e \
 && ln -sf /usr/local/bin/docker /usr/bin/docker \
 && ssh-keygen -A
COPY start.sh /start.sh
ENV DOCKER_TLS_CERTDIR=
ENTRYPOINT ["/bin/sh", "/start.sh"]
`

const serverStart = `set -e
mkdir -p /home/deploy/.ssh
printf '%s\n' "$AUTHORIZED_KEY" > /home/deploy/.ssh/authorized_keys
chown -R deploy:docker /home/deploy/.ssh
chmod 700 /home/deploy/.ssh
chmod 600 /home/deploy/.ssh/authorized_keys
/usr/sbin/sshd -e -o AllowTcpForwarding=yes
exec dockerd-entrypoint.sh dockerd --host unix:///var/run/docker.sock --group docker
`

// sshServerAlias is the name of the server in the SSH configuration of
// the test.
const sshServerAlias = "taito-test-server"

// startComposeServer builds the server image, starts a container of it with
// a key pair of its own, and puts an ssh on the PATH of taito that reads
// an SSH configuration of the test: the server as sshServerAlias, with
// its key and host key. Taito needs none of this: it runs ssh, which
// reads ~/.ssh/config. It returns the container.
func startComposeServer(t *testing.T, p *project) string {
	t.Helper()

	realSSH, err := exec.LookPath("ssh")

	if err != nil {
		t.Skip("the Compose over SSH test needs ssh and ssh-keygen on PATH")
	}

	base := filepath.Dir(p.root)
	build, keys := filepath.Join(base, "server"), filepath.Join(base, "keys")

	for _, directory := range []string{build, keys} {
		if err := os.MkdirAll(directory, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	for name, content := range map[string]string{"Dockerfile": serverDockerfile, "start.sh": serverStart} {
		if err := os.WriteFile(filepath.Join(build, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	key := filepath.Join(keys, "id_ed25519")

	if output, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "taito-integration", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, output)
	}

	public, err := os.ReadFile(key + ".pub")

	if err != nil {
		t.Fatal(err)
	}

	name := fmt.Sprintf("taito-integration-sshd-%d-%d", os.Getpid(), time.Now().UnixNano())
	image := name + ":test"
	docker(t, "build", "--quiet", "--label", "taito-integration=true", "--tag", image, build)
	t.Cleanup(func() { _ = exec.Command("docker", "image", "rm", "--force", image).Run() })

	// The Docker engine of the server needs a privileged container.
	docker(t, "run", "--detach", "--rm", "--privileged", "--name", name, "--label", "taito-integration=true",
		"--publish", "127.0.0.1::22", "--env", "AUTHORIZED_KEY="+strings.TrimSpace(string(public)), image)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", "--volumes", name).Run() })

	deadline := time.Now().Add(2 * time.Minute)

	for exec.Command("docker", "exec", name, "docker", "info").Run() != nil {
		if time.Now().After(deadline) {
			t.Fatalf("the Docker engine of %s did not start:\n%s", name, docker(t, "logs", "--tail", "30", name))
		}

		time.Sleep(500 * time.Millisecond)
	}

	// The host key comes from the container, so that ssh checks it as it
	// would with a known server.
	hostKey := strings.Fields(docker(t, "exec", name, "cat", "/etc/ssh/ssh_host_ed25519_key.pub"))
	knownHosts := filepath.Join(keys, "known_hosts")

	if err := os.WriteFile(knownHosts, []byte(sshServerAlias+" "+hostKey[0]+" "+hostKey[1]+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	config := filepath.Join(keys, "config")

	if err := os.WriteFile(config, []byte(fmt.Sprintf(`Host %s
  HostName 127.0.0.1
  Port %s
  HostKeyAlias %s
  IdentityFile %s
  IdentitiesOnly yes
  UserKnownHostsFile %s
  StrictHostKeyChecking yes
  BatchMode yes
`, sshServerAlias, publishedPort(t, name, "22/tcp"), sshServerAlias, key, knownHosts)), 0o600); err != nil {
		t.Fatal(err)
	}

	// Docker and Taito both run ssh from PATH.
	script := fmt.Sprintf("#!/bin/sh\nexec %q -F %q \"$@\"\n", realSSH, config)

	if err := os.WriteFile(filepath.Join(p.tools, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	return name
}

func TestComposeOnAServerOverSSH(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("taito-integration-ssh-%d", os.Getpid())
	// The local end of the SSH tunnel to the database on the server.
	port := freePort(t)
	p := newProject(t, `version: 1
compose:
  projectName: `+name+`
  files: [compose.yaml]
  targets:
    web: app
secrets:
  api-key:
    file: {path: secrets/prod/api-key.secret}
  old-key:
    file: {path: secrets/prod/old-key.secret}
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5432
    name: postgres
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
deployments:
  workflows:
    app:
      - compose: up
    remove:
      - compose: down
  lifecycle:
    destroy: remove
environments:
  dev: {}
  prod:
    compose:
      host: ssh://deploy@`+sshServerAlias+`
      files: [compose.yaml, compose.prod.yaml]
      imageTagVariable: IMAGE_TAG
      secrets:
        directory: /home/deploy/app/secrets
    databases:
      app:
        proxy: {ssh: {server: deploy@`+sshServerAlias+`, port: `+port+`}}
`)
	p.write("compose.yaml", `services:
  app:
    image: busybox:${IMAGE_TAG:-latest}
    command: [sh, -c, "echo app started; sleep infinity"]
    stop_signal: SIGKILL
  # Published on the loopback address of the server only, where the SSH
  # tunnel of the database reaches it.
  database:
    image: `+postgresImage+`
    environment: {POSTGRES_PASSWORD: `+databasePassword+`}
    ports: ["127.0.0.1:5432:5432"]
`)
	// The secrets directory of the server, mounted read-only: the
	// containers see a new value as soon as Taito copies it.
	p.write("compose.prod.yaml", `services:
  app:
    volumes:
      - /home/deploy/app/secrets:/run/secrets:ro
`)
	p.write("secrets/prod/api-key.secret", "first value")
	p.write("secrets/prod/old-key.secret", "old value")
	// The Docker client of the host, whose DOCKER_HOST selects the local
	// engine: compose.host must win over it.
	p.dockerClient()

	server := startComposeServer(t, p)
	// psql runs in a container on the host network, and connects to the
	// local end of the tunnel.
	reachesHost := hostNetworkReachesHost(t)

	p.tool("psql", postgresImage, "host", "PGPASSWORD")
	p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)

	onServer := func(script string) string { return docker(t, "exec", server, "sh", "-c", script) }

	t.Run("refused without compose.host", func(t *testing.T) {
		if out := p.taito("", "compose", "status", "--env", "dev"); out.code != 2 ||
			!strings.Contains(out.stderr, "set environments.dev.compose.host") {
			t.Fatalf("dev: %d\n%s", out.code, out.stderr)
		}
	})

	t.Run("deploy", func(t *testing.T) {
		plan := p.ok("", "deploy", "--env", "prod", "--plan", "app")

		if !strings.Contains(plan, "api-key → /home/deploy/app/secrets/api-key") || strings.Contains(plan, "first value") {
			t.Fatalf("plan:\n%s", plan)
		}

		out := p.taito("", "deploy", "--env", "prod", "--image-tag", "1.37", "app")

		if out.code != 0 || strings.Contains(out.stdout+out.stderr, "first value") {
			t.Fatalf("deploy: %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		// The containers run on the server, not on this computer.
		if exec.Command("docker", "inspect", name+"-app-1").Run() == nil {
			t.Fatal("the container runs on the local engine")
		}

		if got := onServer("docker inspect --format '{{.Config.Image}}' " + name + "-app-1"); strings.TrimSpace(got) != "busybox:1.37" {
			t.Fatalf("image on the server: %q", got)
		}
	})

	t.Run("secrets", func(t *testing.T) {
		got := onServer("cd /home/deploy/app/secrets && stat -c '%a %U %n' . api-key old-key")

		if got != "700 deploy .\n600 deploy api-key\n600 deploy old-key\n" {
			t.Fatalf("modes on the server:\n%s", got)
		}

		if got := p.ok("", "compose", "exec", "--env", "prod", "web", "cat", "/run/secrets/api-key"); got != "first value" {
			t.Fatalf("secret in the container: %q", got)
		}

		// A secret that is no longer configured goes; a file that Taito
		// did not write stays. A new value reaches the running container.
		onServer("echo mine > /home/deploy/app/secrets/mine")
		p.write("taito.yaml", strings.Replace(p.read("taito.yaml"), "        directory: /home/deploy/app/secrets\n",
			"        directory: /home/deploy/app/secrets\n        names: [api-key]\n", 1))
		p.write("secrets/prod/api-key.secret", "second value")
		p.ok("", "compose", "copy-secrets", "--env", "prod")

		if got := onServer("ls -A /home/deploy/app/secrets"); got != ".taito-secrets\napi-key\nmine\n" {
			t.Fatalf("files after the copy:\n%s", got)
		}

		if got := p.ok("", "compose", "exec", "--env", "prod", "web", "cat", "/run/secrets/api-key"); got != "second value" {
			t.Fatalf("new value in the container: %q", got)
		}
	})

	t.Run("status, logs and exec", func(t *testing.T) {
		if out := p.ok("", "compose", "status", "--env", "prod"); !strings.Contains(out, name+"-app-1") {
			t.Fatalf("status: %s", out)
		}

		logs := p.start("compose", "logs", "--env", "prod", "web")
		logs.waitFor("app started")
		logs.interrupt()

		if out := p.taito("", "compose", "exec", "--env", "prod", "web", "sh", "-c", "exit 7"); out.code != 7 {
			t.Fatalf("exit status of exec: %d\n%s", out.code, out.stderr)
		}

		// TLS settings of the shell, meant for another engine, would make
		// docker fail before it connects: the calls to the server get none.
		saved := p.environment
		p.setenv("DOCKER_TLS_VERIFY", "1")
		p.setenv("DOCKER_CERT_PATH", filepath.Join(p.root, "missing-certificates"))
		out := p.taito("", "compose", "status", "--env", "prod")
		p.environment = saved

		if out.code != 0 || !strings.Contains(out.stdout, name+"-app-1") {
			t.Fatalf("status with DOCKER_TLS_VERIFY: %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}
	})

	t.Run("database through an SSH tunnel to the server", func(t *testing.T) {
		if !reachesHost {
			t.Skip("containers on the host network do not reach this computer, where the tunnel listens; psql runs in one")
		}

		// PostgreSQL takes a moment to accept connections after its
		// container starts.
		var out result

		for deadline := time.Now().Add(time.Minute); ; time.Sleep(time.Second) {
			if out = p.taito("", "database", "status", "--env", "prod", "app"); out.code == 0 || time.Now().After(deadline) {
				break
			}
		}

		if out.code != 0 || !strings.Contains(out.stdout, "usename") {
			t.Fatalf("status: exit status %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		if want := `Opening an SSH tunnel to database "app" through deploy@` + sshServerAlias + ` on 127.0.0.1:` + port; !strings.Contains(out.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, out.stderr)
		}

		if !closed(port) {
			t.Error("the tunnel is still open")
		}
	})

	t.Run("stop and start", func(t *testing.T) {
		// stop asks on a server; without a terminal it needs --yes.
		if out := p.taito("", "compose", "stop", "--env", "prod"); out.code != 2 || !strings.Contains(out.stderr, "pass --yes") {
			t.Fatalf("stop without --yes: %d\n%s", out.code, out.stderr)
		}

		p.ok("", "compose", "exec", "--env", "prod", "web", "true")
		p.ok("", "compose", "stop", "--env", "prod", "--yes")

		if out := p.taito("", "compose", "exec", "--env", "prod", "web", "true"); out.code == 0 {
			t.Fatal("exec in a stopped service succeeded")
		}

		// start returns: on a server the containers run in the background.
		p.ok("", "compose", "start", "--env", "prod")
		p.ok("", "compose", "exec", "--env", "prod", "web", "true")
	})

	t.Run("down needs confirmation", func(t *testing.T) {
		if out := p.taito("", "compose", "down", "--env", "prod"); out.code != 2 || !strings.Contains(out.stderr, "pass --yes") {
			t.Fatalf("down without --yes: %d\n%s", out.code, out.stderr)
		}

		if out := p.taito("", "environment", "destroy", "--env", "prod"); out.code != 2 || !strings.Contains(out.stderr, "pass --yes") {
			t.Fatalf("destroy without --yes: %d\n%s", out.code, out.stderr)
		}

		if got := onServer("docker ps --quiet --filter name=" + name); strings.TrimSpace(got) == "" {
			t.Fatal("the container is gone without confirmation")
		}

		p.ok("", "compose", "down", "--env", "prod", "--yes")

		if got := onServer("docker ps --all --quiet --filter name=" + name); strings.TrimSpace(got) != "" {
			t.Fatalf("containers after down: %q", got)
		}

		// The secrets stay on the server.
		onServer("test -f /home/deploy/app/secrets/api-key")
	})
}
