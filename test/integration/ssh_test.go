//go:build integration

package integration

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// sshServerImage is the public base of the SSH server of the tunnel tests,
// which installs OpenSSH when it starts.
const sshServerImage = "alpine:3.22"

// sshServerScript sets up an SSH server that lets the user taito in with
// the key in AUTHORIZED_KEY and allows TCP forwarding.
const sshServerScript = `set -e
apk add --no-cache openssh-server > /dev/null
ssh-keygen -A > /dev/null
adduser -D -s /bin/sh taito
sed -i 's/^taito:!/taito:*/' /etc/shadow
mkdir -p /home/taito/.ssh
printf '%s\n' "$AUTHORIZED_KEY" > /home/taito/.ssh/authorized_keys
chown -R taito:taito /home/taito/.ssh
chmod 700 /home/taito/.ssh
chmod 600 /home/taito/.ssh/authorized_keys
touch /ready
exec /usr/sbin/sshd -D -e -o AllowTcpForwarding=yes -o PasswordAuthentication=no
`

// sshServer is an SSH server in a container of a backend network,
// published at a port of the loopback address of this computer.
type sshServer struct {
	port, hostKey string
}

// startSSHServer starts an SSH server in network that accepts the public
// key publicKey. It is removed when the test ends.
func startSSHServer(t *testing.T, network, publicKey string) sshServer {
	t.Helper()

	container := fmt.Sprintf("taito-integration-sshd-%d-%d", os.Getpid(), time.Now().UnixNano())
	docker(t, "run", "--detach", "--rm", "--name", container, "--label", "taito-integration=true",
		"--network", network, "--publish", "127.0.0.1::22", "--env", "AUTHORIZED_KEY="+publicKey,
		sshServerImage, "sh", "-c", sshServerScript)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", container).Run() })

	server := sshServer{port: publishedPort(t, container, "22")}

	for deadline := time.Now().Add(3 * time.Minute); ; {
		if exec.Command("docker", "exec", container, "sh", "-c", "test -f /ready && pgrep sshd").
			Run() ==
			nil {
			connection, err := net.DialTimeout("tcp", "127.0.0.1:"+server.port, time.Second)

			if err == nil {
				_ = connection.Close()

				break
			}
		}

		if time.Now().After(deadline) {
			t.Fatalf(
				"SSH server %s is not ready:\n%s",
				container,
				docker(t, "logs", "--tail", "30", container),
			)
		}

		time.Sleep(500 * time.Millisecond)
	}

	server.hostKey = strings.TrimSpace(
		docker(t, "exec", container, "cat", "/etc/ssh/ssh_host_ed25519_key.pub"),
	)

	return server
}

// sshClient gives the project an SSH config, a key pair and the host key
// of server, all in a directory of the test, and an ssh on the PATH of
// taito that reads that config. ssh reads ~/.ssh of the user from the user
// database, not from HOME, so a HOME of the test would not keep the
// developer's own SSH config out. The config has two hosts: taito-test,
// whose host key is known, and taito-test-unknown, whose is not.
func (p *project) sshClient(server func(publicKey string) sshServer) {
	p.t.Helper()

	directory := filepath.Join(filepath.Dir(p.root), "ssh")

	if err := os.MkdirAll(directory, 0o700); err != nil {
		p.t.Fatal(err)
	}

	key := filepath.Join(directory, "id_ed25519")

	keygen := exec.Command(
		"/usr/bin/ssh-keygen",
		"-q",
		"-t",
		"ed25519",
		"-N",
		"",
		"-C",
		"taito-integration",
		"-f",
		key,
	)

	if output, err := keygen.CombinedOutput(); err != nil {
		p.t.Fatalf("ssh-keygen: %v\n%s", err, output)
	}

	publicKey, err := os.ReadFile(key + ".pub")

	if err != nil {
		p.t.Fatal(err)
	}

	started := server(strings.TrimSpace(string(publicKey)))
	knownHosts, unknownHosts := filepath.Join(
		directory,
		"known_hosts",
	), filepath.Join(
		directory,
		"unknown_hosts",
	)
	config := filepath.Join(directory, "config")
	host := func(alias, knownHosts string) string {
		return fmt.Sprintf(`Host %s
  HostName 127.0.0.1
  Port %s
  User taito
  IdentityFile %s
  IdentitiesOnly yes
  IdentityAgent none
  UserKnownHostsFile %s
  GlobalKnownHostsFile /dev/null
  StrictHostKeyChecking yes
`, alias, started.port, key, knownHosts)
	}

	for path, content := range map[string]string{
		knownHosts:   fmt.Sprintf("[127.0.0.1]:%s %s\n", started.port, started.hostKey),
		unknownHosts: "",
		config:       host("taito-test", knownHosts) + host("taito-test-unknown", unknownHosts),
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			p.t.Fatal(err)
		}
	}

	ssh, err := exec.LookPath("ssh")

	if err != nil {
		p.t.Skip("no ssh on this computer")
	}

	script := fmt.Sprintf("#!/bin/sh\nexec %q -F %q \"$@\"\n", ssh, config)

	if err := os.WriteFile(filepath.Join(p.tools, "ssh"), []byte(script), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

// hostNetworkReachesHost reports whether a container on the host network
// reaches a port on the loopback address of this computer, where the
// tunnel listens. Docker Desktop without host networking does not.
func hostNetworkReachesHost(t *testing.T) bool {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	defer listener.Close()

	go func() {
		for {
			connection, err := listener.Accept()

			if err != nil {
				return
			}

			_ = connection.Close()
		}
	}()

	_, port, _ := net.SplitHostPort(listener.Addr().String())

	return exec.Command("docker", "run", "--rm", "--network", "host", postgresImage, "nc", "-z", "-w", "5", "127.0.0.1", port).
		Run() ==
		nil
}

// closed reports whether nothing listens on port of the loopback address.
func closed(port string) bool {
	connection, err := net.DialTimeout("tcp", "127.0.0.1:"+port, time.Second)

	if err != nil {
		return true
	}

	_ = connection.Close()

	return false
}

// sshTunnelProject is a project whose database is reachable only through
// an SSH server: PostgreSQL is not published, and the SSH server shares
// its network.
func sshTunnelProject(t *testing.T, config func(port string) string) (p *project, port string) {
	t.Helper()

	network, _ := startBackend(
		t,
		postgresImage,
		[]string{"--env", "POSTGRES_PASSWORD=" + databasePassword},
		nil,
		"pg_isready",
		"--host",
		"127.0.0.1",
		"--username",
		"postgres",
	)
	port = freePort(t)
	p = newProject(t, config(port))
	p.sshClient(func(publicKey string) sshServer { return startSSHServer(t, network, publicKey) })
	p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)

	return p, port
}

const sshTunnelConfig = `version: 1
databases:
  app:
    dialect: postgres
    host: backend
    port: 5432
    name: postgres
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
    proxy: {ssh: {server: taito-test, port: %s}}
  unknown:
    dialect: postgres
    host: backend
    name: postgres
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
    proxy: {ssh: {server: taito-test-unknown, port: %s}}
environments:
  prod: {}
`

// TestDatabaseThroughSSHTunnel reaches a database that only an SSH server
// reaches: taito runs ssh on this computer, and psql connects to the local
// end of the tunnel.
func TestDatabaseThroughSSHTunnel(t *testing.T) {
	t.Parallel()

	if !hostNetworkReachesHost(t) {
		t.Skip(
			"containers on the host network do not reach this computer, where the tunnel listens; psql runs in one",
		)
	}

	p, port := sshTunnelProject(
		t,
		func(port string) string { return fmt.Sprintf(sshTunnelConfig, port, port) },
	)
	p.tool("psql", postgresImage, "host", "PGPASSWORD")

	t.Run("a command opens and closes the tunnel", func(t *testing.T) {
		out := p.taito("", "database", "status", "--env", "prod", "app")

		if out.code != 0 || !strings.Contains(out.stdout, "usename") ||
			!strings.Contains(out.stdout, "postgres") {
			t.Fatalf("status: exit status %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		if !strings.Contains(
			out.stderr,
			`Opening an SSH tunnel to database "app" through taito-test on 127.0.0.1:`+port,
		) {
			t.Errorf("stderr: %s", out.stderr)
		}

		if !closed(port) {
			t.Error("the tunnel is still open")
		}
	})

	t.Run("a command reuses the tunnel of database proxy", func(t *testing.T) {
		proxy := p.start("database", "proxy", "--env", "prod", "app")
		proxy.waitFor("The SSH tunnel is open")

		out := p.taito("SELECT 'through=' || 6 * 7;", "database", "connect", "--env", "prod", "app")

		if out.code != 0 || !strings.Contains(out.stdout, "through=42") ||
			strings.Contains(out.stderr, "Opening an SSH tunnel") {
			t.Fatalf("connect: exit status %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		if !strings.Contains(proxy.stdout.String(), port) {
			t.Errorf("details: %s", proxy.report())
		}

		if result := proxy.interrupt(); result.code != 130 {
			t.Errorf("proxy after Ctrl-C: exit status %d\n%s", result.code, proxy.report())
		}

		if !closed(port) {
			t.Error("the tunnel is still open after Ctrl-C")
		}
	})

	t.Run("an unknown host key fails", func(t *testing.T) {
		out := p.taito("", "database", "status", "--env", "prod", "unknown")

		if out.code == 0 || !strings.Contains(out.stderr, "Host key verification failed") ||
			strings.Contains(out.stdout, "usename") {
			t.Fatalf("status: exit status %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}
	})
}

// TestDatabaseThroughSSHTunnelInContainerMode runs psql in the tools image
// and ssh on this computer: the tool container reaches the local end of
// the tunnel through the host network, or as host.docker.internal.
func TestDatabaseThroughSSHTunnelInContainerMode(t *testing.T) {
	t.Parallel()

	image := toolsImage()

	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skipf("no %s image; build it with make tools-image", image)
	}

	p, port := sshTunnelProject(t, func(port string) string {
		return strings.Replace(
			fmt.Sprintf(sshTunnelConfig, port, port),
			"version: 1\n",
			"version: 1\ntools:\n  image: "+image+"\n",
			1,
		)
	})
	hostNetwork, reason := p.containerMode(image)

	// status checks the query and the docker command of psql, which
	// connects to host, the local end of the tunnel as the container sees
	// it.
	status := func(t *testing.T, host string) {
		t.Helper()

		out := p.taito("", "--verbose", "database", "status", "--env", "prod", "app")

		if out.code != 0 || !strings.Contains(out.stdout, "usename") {
			t.Fatalf("status: exit status %d\n%s\n%s", out.code, out.stdout, out.stderr)
		}

		if !strings.Contains(out.stderr, " -h "+host+" -p "+port+" ") {
			t.Errorf("psql did not connect to %s:%s:\n%s", host, port, out.stderr)
		}

		if !closed(port) {
			t.Error("the tunnel is still open")
		}
	}

	t.Run("host network", func(t *testing.T) {
		if !hostNetwork {
			t.Skip(reason)
		}

		p.setenv("TAITO_TOOLS_NETWORK", "auto")
		status(t, "127.0.0.1")
	})

	t.Run("bridge network", func(t *testing.T) {
		// On Linux the name of the host is the gateway of the Docker
		// network, where a port at 127.0.0.1 does not listen.
		if runtime.GOOS == "linux" {
			t.Skip("a bridge network on Linux does not reach ports at 127.0.0.1")
		}

		p.setenv("TAITO_TOOLS_NETWORK", "bridge")
		status(t, "host.docker.internal")
	})
}
