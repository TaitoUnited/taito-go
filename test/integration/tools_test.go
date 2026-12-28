//go:build integration

// Package integration runs the taito binary against real tools and local
// backends in Docker: no mocks and no cloud. Run it with
// "make test-integration".
package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The images of the backends and of the client tools. Pinning them makes a
// tool upgrade show up as a change here.
const (
	postgresImage       = "postgres:17-alpine"
	postgresDebianImage = "postgres:17"
	mysqlImage          = "mysql:8.4"
	mariadbImage        = "mariadb:11.8"
	sqitchImage         = "sqitch/sqitch:v1.5.2"
	terraformImage      = "hashicorp/terraform:1.17.1"
	k3sImage            = "rancher/k3s:v1.37.3-k3s1"
	kubectlImage        = "registry.k8s.io/kubectl:v1.37.3"
	helmImage           = "alpine/helm:4.3.2"
	helm3Image          = "alpine/helm:3.22.2"
)

// ansi matches the escape sequences that colour terminal output.
var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// forwardVariable names the environment variable with the name for the
// container of a port-forward; see tool.
const forwardVariable = "TAITO_TEST_FORWARD"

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

	// The suite may run in the shell of an AI agent, and is not one.
	_ = os.Setenv("TAITO_AGENT", "0")

	taitoBinary = filepath.Join(directory, "taito-go")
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
func startBackend(
	t *testing.T,
	image string,
	options, command []string,
	ready ...string,
) (network, container string) {
	t.Helper()

	container = fmt.Sprintf("taito-integration-%d-%d", os.Getpid(), time.Now().UnixNano())
	network = container
	docker(t, "network", "create", "--label", "taito-integration=true", network)
	t.Cleanup(func() { _ = exec.Command("docker", "network", "rm", network).Run() })

	// Without --rm, so that the log of a backend that exits is there to
	// read; the cleanup removes the container.
	args := []string{
		"run", "--detach", "--name", container, "--label", "taito-integration=true",
		"--network", network, "--network-alias", backendHost,
	}
	start := func() { docker(t, slices.Concat(args, options, []string{image}, command)...) }
	remove := func() { _ = exec.Command("docker", "rm", "--force", "--volumes", container).Run() }

	start()
	t.Cleanup(remove)

	probe := func() bool {
		return exec.Command("docker", append([]string{"exec", container}, ready...)...).Run() == nil
	}
	running := func() bool {
		out, err := exec.Command(
			"docker", "inspect", "--format", "{{.State.Running}}", container,
		).Output()

		return err == nil && strings.TrimSpace(string(out)) == "true"
	}
	logs := func() string {
		out, _ := exec.Command("docker", "logs", "--tail", "30", container).CombinedOutput()

		return string(out)
	}
	deadline := time.Now().Add(3 * time.Minute)

	for restarts := 0; ; {
		if probe() {
			time.Sleep(time.Second)

			if probe() {
				return network, container
			}
		}

		// A backend such as k3s can exit while it starts on a busy
		// computer: start it once more before giving up.
		if !running() {
			if restarts++; restarts > 2 {
				t.Fatalf("container %s (%s) exited:\n%s", container, image, logs())
			}

			t.Logf("container %s (%s) exited; starting it again:\n%s", container, image, logs())
			remove()
			start()
		}

		if time.Now().After(deadline) {
			t.Fatalf("container %s (%s) is not ready:\n%s", container, image, logs())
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
//
// The tools run from the taito-tools image when this computer has it
// (make tools-image), or from the one that TAITO_TOOLS_IMAGE names, which
// checks the image that a release ships. Without it they run from their
// own pinned images. The Helm 3 cases keep their image: taito-tools has
// one Helm.
func (p *project) tool(name, image, network string, variables ...string) {
	p.t.Helper()

	if tools := presentToolsImage(); tools != "" && image != helm3Image {
		image = tools
	}

	docker, err := exec.LookPath("docker")

	if err != nil {
		p.t.Fatal(err)
	}

	if name == "terraform" {
		// The directory where taito tells Terraform to keep the selected
		// backend, which is one for each environment.
		variables = append(variables, "TF_DATA_DIR", "TF_CLI_ARGS_apply")
	}

	var pass strings.Builder

	for _, variable := range variables {
		pass.WriteString(" --env " + variable)
	}

	// A port-forward listens on the loopback address of its own container.
	// With forwardVariable set, that container gets a name, so that a
	// client can join its network.
	script := fmt.Sprintf(`#!/bin/sh
name=
case " $* " in *" port-forward "*) name=${%s:+--name $%s} ;; esac
exec %q run --rm --interactive $name --network %s --user "$(id -u):$(id -g)" \
  --env HOME=/tmp --volume %q:%q --workdir "$PWD"%s --entrypoint %s %s "$@"
`, forwardVariable, forwardVariable, docker, network, p.root, p.root, pass.String(), name, image)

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

	listed := docker(
		p.t,
		"info",
		"--format",
		`{{range .ClientInfo.Plugins}}{{.Name}}={{.Path}}{{"\n"}}{{end}}`,
	)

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
	p.setenv(
		"DOCKER_HOST",
		strings.TrimSpace(
			docker(p.t, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}"),
		),
	)
}

type result struct {
	stdout, stderr string
	code           int
}

// command returns taito with args, set up to run in the project.
func (p *project) command(args ...string) *exec.Cmd {
	cmd := exec.Command(taitoBinary, args...)
	cmd.Dir = p.root

	cmd.Env = append([]string{
		"PATH=" + p.tools + ":/usr/bin:/bin", "HOME=" + filepath.Dir(p.root), "TAITO_LEGACY_ROOT=",
	}, p.environment...)

	return cmd
}

// taito runs taito in the project with stdin.
func (p *project) taito(stdin string, args ...string) result {
	p.t.Helper()

	var stdout, stderr bytes.Buffer

	cmd := p.command(args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr

	out := result{}
	err := cmd.Run()

	var exit *exec.ExitError

	if errors.As(err, &exit) {
		out.code = exit.ExitCode()
	} else if err != nil {
		p.t.Fatalf("taito %s: %v", strings.Join(args, " "), err)
	}

	// Tools such as Terraform colour their output even without a terminal.
	out.stdout, out.stderr = ansi.ReplaceAllString(
		stdout.String(),
		"",
	), ansi.ReplaceAllString(
		stderr.String(),
		"",
	)

	return out
}

// ok runs taito and fails the test unless it succeeds. It returns stdout.
func (p *project) ok(stdin string, args ...string) string {
	p.t.Helper()

	out := p.taito(stdin, args...)

	if out.code != 0 {
		p.t.Fatalf(
			"taito %s: exit status %d\nstdout: %s\nstderr: %s",
			strings.Join(args, " "),
			out.code,
			out.stdout,
			out.stderr,
		)
	}

	return out.stdout
}

// output collects what a running command prints.
type output struct {
	mutex sync.Mutex
	data  bytes.Buffer
}

func (o *output) Write(data []byte) (int, error) {
	o.mutex.Lock()
	defer o.mutex.Unlock()

	return o.data.Write(data)
}

func (o *output) String() string {
	o.mutex.Lock()
	defer o.mutex.Unlock()

	return ansi.ReplaceAllString(o.data.String(), "")
}

// running is a taito command that runs until it is interrupted, such as
// one that follows logs or forwards a port.
type running struct {
	t              *testing.T
	name           string
	cmd            *exec.Cmd
	stdout, stderr output
	done           chan struct{}
}

// start starts taito in the project, in a process group of its own, as a
// shell starts a foreground command. The test stops it if it still runs.
func (p *project) start(args ...string) *running {
	p.t.Helper()

	r := &running{
		t:    p.t,
		name: "taito " + strings.Join(args, " "),
		cmd:  p.command(args...),
		done: make(chan struct{}),
	}
	r.cmd.Stdout, r.cmd.Stderr = &r.stdout, &r.stderr
	r.cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := r.cmd.Start(); err != nil {
		p.t.Fatalf("%s: %v", r.name, err)
	}

	go func() {
		_ = r.cmd.Wait()

		close(r.done)
	}()

	p.t.Cleanup(func() {
		_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)

		<-r.done
	})

	return r
}

func (r *running) report() string {
	return fmt.Sprintf("stdout: %s\nstderr: %s", r.stdout.String(), r.stderr.String())
}

// waitFor waits until the command has printed text to stdout or stderr.
func (r *running) waitFor(text string) {
	r.t.Helper()

	deadline := time.Now().Add(time.Minute)

	for !strings.Contains(r.stdout.String(), text) && !strings.Contains(r.stderr.String(), text) {
		select {
		case <-r.done:
			// It may have printed the text and exited since the check.
			if strings.Contains(r.stdout.String(), text) ||
				strings.Contains(r.stderr.String(), text) {
				return
			}

			r.t.Fatalf("%s exited before it printed %q\n%s", r.name, text, r.report())
		case <-time.After(100 * time.Millisecond):
		}

		if time.Now().After(deadline) {
			r.t.Fatalf("%s did not print %q\n%s", r.name, text, r.report())
		}
	}
}

// interrupt sends the command and its children an interrupt, as Ctrl-C
// does, and returns what it printed and its exit status.
func (r *running) interrupt() result {
	r.t.Helper()

	if err := syscall.Kill(-r.cmd.Process.Pid, syscall.SIGINT); err != nil {
		r.t.Fatalf("interrupt %s: %v", r.name, err)
	}

	select {
	case <-r.done:
	case <-time.After(30 * time.Second):
		r.t.Fatalf("%s did not stop after an interrupt\n%s", r.name, r.report())
	}

	return result{
		stdout: r.stdout.String(),
		stderr: r.stderr.String(),
		code:   r.cmd.ProcessState.ExitCode(),
	}
}

// stop returns what the command has printed, and interrupts it first when
// it is still running.
func (r *running) stop() string {
	r.t.Helper()

	select {
	case <-r.done:
		return r.stdout.String()
	default:
		return r.interrupt().stdout
	}
}

// ownedByUser reports whether a file belongs to the user of the test.
func ownedByUser(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)

	return ok && int(stat.Uid) == os.Getuid()
}

// publishedPort returns the port of the host that Docker publishes the
// port of a container at.
func publishedPort(t *testing.T, container, port string) string {
	t.Helper()

	_, published, found := strings.Cut(
		strings.TrimSpace(strings.Split(docker(t, "port", container, port), "\n")[0]),
		":",
	)

	if !found {
		t.Fatalf("container %s publishes no port %s", container, port)
	}

	return published
}

// freePort returns a port of the loopback address that nothing listens on.
func freePort(t *testing.T) string {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		t.Fatal(err)
	}

	defer listener.Close()

	_, port, _ := net.SplitHostPort(listener.Addr().String())

	return port
}

// containerMode sets the project up for container mode: docker is the only
// tool on its PATH. It returns false, with the reason, when the tools image
// is missing or its containers do not reach this computer through the host
// network, as with Docker Desktop without host networking.
func (p *project) containerMode(image string) (hostNetwork bool, reason string) {
	p.t.Helper()

	if !hasImage(image) {
		if os.Getenv(requireToolsImage) == "true" {
			p.t.Fatalf("no %s image, and %s is set", image, requireToolsImage)
		}

		return false, "no " + image + " image; build it with make tools-image"
	}

	p.dockerClient()
	p.setenv("TAITO_TOOLS", "container")
	p.setenv("TAITO_TOOLS_IMAGE", image)

	var report struct{ ToolsNetwork string }

	if err := json.Unmarshal([]byte(p.ok("", "doctor", "--output", "json")), &report); err != nil {
		p.t.Fatal(err)
	}

	if report.ToolsNetwork != "host" {
		if os.Getenv(requireHostNetwork) == "true" {
			p.t.Fatalf("the network of the tools is %q, and %s is set", report.ToolsNetwork,
				requireHostNetwork)
		}

		return false, "tool containers do not reach this computer through the host network"
	}

	return true, ""
}

// toolsImage is the taito-tools image of the container mode tests.
func toolsImage() string {
	if image := os.Getenv("TAITO_TOOLS_IMAGE"); image != "" {
		return image
	}

	return "taito-tools:base"
}

// requireToolsImage names the variable that makes a missing taito-tools
// image a failure instead of a skipped test, as in CI, which builds it.
const requireToolsImage = "TAITO_INTEGRATION_REQUIRE_TOOLS_IMAGE"

// requireHostNetwork names the variable that makes it a failure when the
// tool containers do not get the host network, as in CI on Linux, where
// they do: a regression of the detection would otherwise skip the tests of
// container mode.
const requireHostNetwork = "TAITO_INTEGRATION_REQUIRE_HOST_NETWORK"

func hasImage(image string) bool {
	return exec.Command("docker", "image", "inspect", image).Run() == nil
}

// presentToolsImage is the taito-tools image when this computer has it,
// and empty otherwise.
var presentToolsImage = sync.OnceValue(func() string {
	if image := toolsImage(); hasImage(image) {
		return image
	}

	return ""
})

// needToolsImage skips a test of container mode without the taito-tools
// image, or fails it when the image is required.
func needToolsImage(t *testing.T) string {
	t.Helper()

	image := toolsImage()

	if hasImage(image) {
		return image
	}

	if os.Getenv(requireToolsImage) == "true" {
		t.Fatalf("no %s image, and %s is set", image, requireToolsImage)
	}

	t.Skipf("no %s image; build it with make tools-image", image)

	return ""
}
