//go:build integration

// Package integration runs the taito binary against real tools and local
// backends in Docker: no mocks and no cloud. Run it with
// "make test-integration".
package integration

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The images of the backends and of the client tools. Pinning them makes a
// tool upgrade show up as a change here.
const (
	postgresImage  = "postgres:17-alpine"
	mysqlImage     = "mysql:8.4"
	sqitchImage    = "sqitch/sqitch:v1.5.2"
	terraformImage = "hashicorp/terraform:1.17.1"
	k3sImage       = "rancher/k3s:v1.37.3-k3s1"
	kubectlImage   = "registry.k8s.io/kubectl:v1.37.3"
	helmImage      = "alpine/helm:4.3.2"
)

// ansi matches the escape sequences that colour terminal output.
var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// taitoBinary is the taito binary that TestMain builds.
var taitoBinary string

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	if _, err := exec.LookPath("docker"); err != nil {
		fmt.Fprintln(os.Stderr, "integration tests need docker on PATH")
		return 1
	}

	directory, err := os.MkdirTemp("", "taito-integration-")

	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	defer os.RemoveAll(directory)

	taitoBinary = filepath.Join(directory, "taito")
	build := exec.Command("go", "build", "-o", taitoBinary, "../../cmd/taito")
	build.Stderr = os.Stderr

	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build taito:", err)
		return 1
	}

	return m.Run()
}

// docker runs docker and returns its output.
func docker(t *testing.T, args ...string) string {
	t.Helper()

	var stdout, stderr bytes.Buffer

	cmd := exec.Command("docker", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, stderr.String())
	}

	return stdout.String()
}

// backendHost is the host name of a backend container in its network.
const backendHost = "backend"

// startBackend starts a backend container in a network of its own, where
// it is reachable as backendHost, and waits until ready succeeds in it
// twice in a row: the database images restart the server once while they
// initialize. It returns the network and the container, which are removed
// when the test ends.
//
// Tools reach the backend over the network rather than through 127.0.0.1,
// which the PostgreSQL image trusts without a password.
func startBackend(t *testing.T, image string, options, command []string, ready ...string) (network, container string) {
	t.Helper()

	container = fmt.Sprintf("taito-integration-%d-%d", os.Getpid(), time.Now().UnixNano())
	network = container
	docker(t, "network", "create", "--label", "taito-integration=true", network)
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", network).Run() })

	args := []string{
		"run", "--detach", "--rm", "--name", container, "--label", "taito-integration=true",
		"--network", network, "--network-alias", backendHost,
	}
	docker(t, slices.Concat(args, options, []string{image}, command)...)
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "--force", "--volumes", container).Run() })

	probe := func() bool {
		return exec.Command("docker", append([]string{"exec", container}, ready...)...).Run() == nil
	}
	deadline := time.Now().Add(3 * time.Minute)

	for {
		if probe() {
			time.Sleep(time.Second)

			if probe() {
				return network, container
			}
		}

		if time.Now().After(deadline) {
			t.Fatalf("container %s (%s) is not ready:\n%s", container, image, docker(t, "logs", "--tail", "30", container))
		}

		time.Sleep(500 * time.Millisecond)
	}
}

// project is a temporary Taito project and the tools that taito finds on
// its PATH.
type project struct {
	t *testing.T
	// root is the project directory. The tool containers mount it at the
	// same path, so that file arguments mean the same in them.
	root string
	// tools is the only directory on the PATH of taito, besides the system
	// directories.
	tools       string
	environment []string
}

func newProject(t *testing.T, config string) *project {
	t.Helper()

	// macOS temporary directories are symlinks; Docker mounts real paths.
	base, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	p := &project{t: t, root: filepath.Join(base, "project"), tools: filepath.Join(base, "tools")}

	for _, directory := range []string{p.root, p.tools} {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	p.write("taito.yaml", config)

	return p
}

// write writes a file of the project.
func (p *project) write(name, content string) {
	p.t.Helper()

	path := filepath.Join(p.root, name)

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		p.t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		p.t.Fatal(err)
	}
}

// read returns the contents of a file of the project.
func (p *project) read(name string) string {
	p.t.Helper()

	data, err := os.ReadFile(filepath.Join(p.root, name))

	if err != nil {
		p.t.Fatal(err)
	}

	return string(data)
}

// setenv sets an environment variable of taito.
func (p *project) setenv(name, value string) {
	p.environment = append(p.environment, name+"="+value)
}

// tool puts a program on the PATH of taito that runs the real program in a
// container of image: in network, with the project mounted at its own
// path, in the working directory of the caller and with the named
// environment variables passed on. The program gets the arguments of taito
// unchanged.
func (p *project) tool(name, image, network string, variables ...string) {
	p.t.Helper()

	docker, err := exec.LookPath("docker")

	if err != nil {
		p.t.Fatal(err)
	}

	var pass strings.Builder

	for _, variable := range variables {
		pass.WriteString(" --env " + variable)
	}

	script := fmt.Sprintf(`#!/bin/sh
exec %q run --rm --interactive --network %s --user "$(id -u):$(id -g)" \
  --env HOME=/tmp --volume %q:%q --workdir "$PWD"%s --entrypoint %s %s "$@"
`, docker, network, p.root, p.root, pass.String(), name, image)

	if err := os.WriteFile(filepath.Join(p.tools, name), []byte(script), 0o755); err != nil {
		p.t.Fatal(err)
	}
}

// dockerClient puts the real docker on the PATH of taito, with the Compose
// and Buildx plugins of the host and its Docker endpoint, but with a
// configuration directory of its own: taito gets no registry credentials.
func (p *project) dockerClient() {
	p.t.Helper()

	binary, err := exec.LookPath("docker")

	if err != nil {
		p.t.Fatal(err)
	}

	if err := os.Symlink(binary, filepath.Join(p.tools, "docker")); err != nil {
		p.t.Fatal(err)
	}

	config := filepath.Join(filepath.Dir(p.root), "docker")
	plugins := filepath.Join(config, "cli-plugins")

	if err := os.MkdirAll(plugins, 0o755); err != nil {
		p.t.Fatal(err)
	}

	listed := docker(p.t, "info", "--format", `{{range .ClientInfo.Plugins}}{{.Name}}={{.Path}}{{"\n"}}{{end}}`)

	for _, line := range strings.Fields(listed) {
		name, path, _ := strings.Cut(line, "=")

		if name != "compose" && name != "buildx" {
			continue
		}

		if err := os.Symlink(path, filepath.Join(plugins, filepath.Base(path))); err != nil {
			p.t.Fatal(err)
		}
	}

	p.setenv("DOCKER_CONFIG", config)
	p.setenv("DOCKER_HOST", strings.TrimSpace(docker(p.t, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")))
}

type result struct {
	stdout, stderr string
	code           int
}

// taito runs taito in the project with stdin.
func (p *project) taito(stdin string, args ...string) result {
	p.t.Helper()

	var stdout, stderr bytes.Buffer

	cmd := exec.Command(taitoBinary, args...)
	cmd.Dir = p.root
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	cmd.Env = append([]string{
		"PATH=" + p.tools + ":/usr/bin:/bin", "HOME=" + filepath.Dir(p.root), "TAITO_LEGACY_ROOT=",
	}, p.environment...)

	out := result{}
	err := cmd.Run()

	var exit *exec.ExitError

	if errors.As(err, &exit) {
		out.code = exit.ExitCode()
	} else if err != nil {
		p.t.Fatalf("taito %s: %v", strings.Join(args, " "), err)
	}

	// Tools such as Terraform colour their output even without a terminal.
	out.stdout, out.stderr = ansi.ReplaceAllString(stdout.String(), ""), ansi.ReplaceAllString(stderr.String(), "")

	return out
}

// ok runs taito and fails the test unless it succeeds. It returns stdout.
func (p *project) ok(stdin string, args ...string) string {
	p.t.Helper()

	out := p.taito(stdin, args...)

	if out.code != 0 {
		p.t.Fatalf("taito %s: exit status %d\nstdout: %s\nstderr: %s", strings.Join(args, " "), out.code, out.stdout, out.stderr)
	}

	return out.stdout
}
