package process

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// recorder records the commands and whether each got input.
type recorder struct {
	commands []Command
	input    []bool
}

func (r *recorder) Run(_ context.Context, command Command, streams IO) error {
	r.commands = append(r.commands, command)
	r.input = append(r.input, streams.Stdin != nil)

	return nil
}

func (r *recorder) Output(_ context.Context, command Command, _ io.Writer) ([]byte, error) {
	r.commands = append(r.commands, command)

	return nil, nil
}

func testContainer(t *testing.T, runner Runner) (Container, string, string) {
	t.Helper()

	home, project := t.TempDir(), t.TempDir()

	for _, directory := range []string{".kube", ".config/gcloud"} {
		if err := os.MkdirAll(filepath.Join(home, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	return Container{
		Runner:     runner,
		Image:      func() (string, error) { return "tools:1", nil },
		Project:    func() string { return project },
		Network:    func() string { return HostNetwork },
		RunOptions: []string{"--pull", "never"},
		Home:       home,
		Environ:    []string{"KUBECONFIG=/k", "PGPASSWORD=p", "PATH=/bin", "EDITOR=vi", "TF_VAR_a=1"},
		UID:        501, GID: 20,
	}, home, project
}

func TestContainerWrapsToolsOfTheImage(t *testing.T) {
	container, home, project := testContainer(t, nil)

	command := New(filepath.Join(project, "infra"), "terraform", "plan", "-input=false")
	command.Environment = []string{"TF_DATA_DIR=.tf"}
	command.Secrets = []string{"TOKEN=secret"}

	wrapped, err := container.Wrap(command, true, true)

	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"docker", "run", "--rm", "--init", "--interactive", "--tty", "--user", "501:20",
		"--env", "HOME=" + home, "--tmpfs", home + ":exec,mode=1777",
		"--volume", filepath.Join(home, ".config/gcloud") + ":" + filepath.Join(home, ".config/gcloud"),
		"--volume", filepath.Join(home, ".kube") + ":" + filepath.Join(home, ".kube"),
		"--volume", project + ":" + project,
		"--env", "KUBECONFIG", "--env", "PGPASSWORD", "--env", "TF_DATA_DIR", "--env", "TF_VAR_a", "--env", "TOKEN",
		"--network", "host", "--pull", "never",
		"--workdir", filepath.Join(project, "infra"), "--entrypoint", "terraform", "tools:1", "plan", "-input=false",
	}

	if !slices.Equal(wrapped.Arguments, want) {
		t.Errorf("arguments:\n got %q\nwant %q", wrapped.Arguments, want)
	}

	// The values stay in the environment of the docker client, and the
	// summary still names the tool.
	if !slices.Equal(wrapped.Secrets, command.Secrets) || !slices.Equal(wrapped.Environment, command.Environment) ||
		wrapped.Directory != command.Directory || Summary(wrapped) != "terraform plan" || strings.Contains(wrapped.String(), "secret") {
		t.Errorf("wrapped command: %+v", wrapped)
	}

	// Without input or a terminal the container gets neither, and a
	// directory outside the project is mounted too.
	elsewhere := t.TempDir()
	wrapped, err = container.Wrap(New(elsewhere, "psql", "-c", "select 1"), false, false)

	if err != nil || slices.Contains(wrapped.Arguments, "--interactive") || slices.Contains(wrapped.Arguments, "--tty") ||
		!slices.Contains(wrapped.Arguments, elsewhere+":"+elsewhere) || !slices.Contains(wrapped.Arguments, project+":"+project) {
		t.Errorf("psql outside the project: %v, %q", err, wrapped.Arguments)
	}
}

func TestContainerLeavesOtherCommandsOnTheHost(t *testing.T) {
	container, _, _ := testContainer(t, nil)
	container.Image = func() (string, error) {
		t.Error("the image is not needed for a host command")

		return "", nil
	}

	for _, argv := range [][]string{{"docker", "compose", "up"}, {"git", "status"}, {"/usr/local/bin/terraform", "version"}, {"npm", "test"}, {}} {
		wrapped, err := container.Wrap(New("", argv...), true, false)

		if err != nil || !slices.Equal(wrapped.Arguments, argv) {
			t.Errorf("%q: %v, %q", argv, err, wrapped.Arguments)
		}
	}
}

func TestContainerSequenceGivesInputToTheLastCommand(t *testing.T) {
	record := &recorder{}
	container, _, _ := testContainer(t, record)
	commands := []Command{New("", "terraform", "init"), New("", "terraform", "apply")}

	if err := RunAll(t.Context(), container, commands, IO{Stdin: strings.NewReader("yes\n"), Stdout: io.Discard}); err != nil {
		t.Fatal(err)
	}

	if len(record.commands) != 2 || slices.Contains(record.commands[0].Arguments, "--interactive") ||
		!slices.Contains(record.commands[1].Arguments, "--interactive") || !slices.Equal(record.input, []bool{false, true}) {
		t.Errorf("commands: %q, input %v", record.commands, record.input)
	}

	// On the host every command inherits the input, as before.
	record = &recorder{}

	if err := RunAll(t.Context(), record, commands, IO{Stdin: strings.NewReader("yes\n")}); err != nil || !slices.Equal(record.input, []bool{true, true}) {
		t.Errorf("host sequence: %v, input %v", err, record.input)
	}
}

func volumes(command Command) []string {
	var mounts []string

	for index, argument := range command.Arguments {
		if argument == "--volume" {
			mounts = append(mounts, command.Arguments[index+1])
		}
	}

	return mounts
}

// Files that a command names outside the project are mounted too.
func TestContainerMountsTheFilesOfACommand(t *testing.T) {
	container, home, project := testContainer(t, nil)
	outside := t.TempDir()
	dump, kubeconfig := filepath.Join(outside, "dumps", "old.sql"), filepath.Join(outside, "kubeconfig")

	for _, path := range []string{dump, kubeconfig, filepath.Join(project, "in.sql"), filepath.Join(home, ".kube", "config")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	container.Environ = []string{"KUBECONFIG=" + kubeconfig + string(os.PathListSeparator) + filepath.Join(home, ".kube", "config"), "PGSSLROOTCERT=/missing/ca.pem"}
	container.Passwd = filepath.Join(outside, "passwd")
	target := filepath.Join(outside, "new", "out.sql")

	wrapped, err := container.Wrap(New(project, "psql", "--file", dump, "--output="+filepath.Join(outside, "dumps", "new.sql"), "-f", "in.sql",
		"--log-file", target, "/bin/sh", "/", "https://example.com/a"), false, false)

	if err != nil {
		t.Fatal(err)
	}

	got := volumes(wrapped)
	want := []string{
		filepath.Join(home, ".config/gcloud"), filepath.Join(home, ".kube"), project,
		// The file that exists, then the directory of the one that does not.
		dump, filepath.Join(outside, "dumps"), kubeconfig,
	}

	for index, path := range want {
		want[index] = path + ":" + path
	}

	want = append(want, container.Passwd+":/etc/passwd:ro")

	if !slices.Equal(got, want) {
		t.Errorf("volumes:\n got %q\nwant %q", got, want)
	}

	// What follows -- of kubectl is a command for the pod.
	wrapped, err = container.Wrap(New(project, "kubectl", "exec", "web", "--", "cat", dump), false, false)

	if err != nil {
		t.Fatal(err)
	}

	if slices.Contains(volumes(wrapped), dump+":"+dump) {
		t.Errorf("a path of the pod is mounted: %q", volumes(wrapped))
	}
}

// A background tool gets a named container, which Stop removes when it had
// to kill the docker client.
func TestStopRemovesTheContainerOfAKilledCommand(t *testing.T) {
	container, _, project := testContainer(t, nil)

	wrapped, err := container.Background(New(project, "kubectl", "port-forward", "web", "8080"))

	if err != nil {
		t.Fatal(err)
	}

	name := wrapped.Arguments[slices.Index(wrapped.Arguments, "--name")+1]

	if !strings.HasPrefix(name, "taito-kubectl-") || wrapped.containerName != name {
		t.Fatalf("container name: %q in %q", name, wrapped.Arguments)
	}

	// A docker that ignores SIGTERM, and records what it removes.
	removed := filepath.Join(project, "removed")
	docker := filepath.Join(project, "docker")
	script := "#!/bin/sh\nif [ \"$1\" = rm ]; then echo \"$@\" > " + removed + "; exit 0; fi\ntrap '' TERM\nwhile :; do sleep 0.05; done\n"

	if err := os.WriteFile(docker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	wrapped.Arguments[0] = docker

	background, err := Start(wrapped, IO{})

	if err != nil {
		t.Fatal(err)
	}

	time.Sleep(200 * time.Millisecond)
	background.Stop(300 * time.Millisecond)

	if got, _ := os.ReadFile(removed); strings.TrimSpace(string(got)) != "rm --force "+name {
		t.Errorf("removed: %q", got)
	}
}

// On a network of its own, a container reaches the host by its alias, and
// the host reaches the ports of a proxy through published ports.
func TestContainerBridgesTheLoopbackAddress(t *testing.T) {
	container, _, project := testContainer(t, nil)
	container.Network = func() string { return "bridge" }
	container.Environ = []string{"PGHOST=localhost", "NO_PROXY=localhost,127.0.0.1"}

	command := New(project, "psql", "--host", "127.0.0.1", "--port=5432", "postgres://app@localhost:6000/db", "--command", "SELECT 'localhost'")
	command.Environment = []string{"MYSQL_HOST=127.0.0.1"}
	command.Secrets = []string{"DATABASE_URL=postgres://app:secret@127.0.0.1/db"}

	wrapped, err := container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(wrapped.Arguments, " ")

	for _, want := range []string{
		"--env DATABASE_URL --env MYSQL_HOST --env NO_PROXY --env PGHOST ",
		"--network bridge --add-host host.docker.internal:host-gateway ",
		"tools:1 --host host.docker.internal --port=5432 postgres://app@host.docker.internal:6000/db --command SELECT 'localhost'",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}

	// The changed settings reach the docker client as secrets, after those
	// of the command, and never show.
	secrets := []string{
		"DATABASE_URL=postgres://app:secret@127.0.0.1/db", "DATABASE_URL=postgres://app:secret@host.docker.internal/db",
		"MYSQL_HOST=host.docker.internal", "PGHOST=host.docker.internal",
	}

	if !slices.Equal(wrapped.Secrets, secrets) || strings.Contains(wrapped.String(), "secret@") {
		t.Errorf("secrets %q, command %s", wrapped.Secrets, wrapped.String())
	}

	for name, test := range map[string]struct {
		command Command
		want    string
	}{
		"port-forward": {
			New(project, "kubectl", "--context", "c", "port-forward", "web-1", "8080:80", "--address", "127.0.0.1"),
			"--publish 127.0.0.1:8080:8080 --pull never --workdir " + project + " --entrypoint kubectl tools:1 --context c port-forward web-1 8080:80 --address 0.0.0.0",
		},
		"port-forward on every address": {
			New(project, "kubectl", "port-forward", "web-1", "8080", "--address=0.0.0.0"),
			"--publish 0.0.0.0:8080:8080 --pull never --workdir " + project + " --entrypoint kubectl tools:1 port-forward web-1 8080 --address=0.0.0.0",
		},
		"Cloud SQL proxy": {
			New(project, "cloud-sql-proxy", "--address", "127.0.0.1", "--port", "5001", "p:r:i"),
			"--publish 127.0.0.1:5001:5001 --pull never --workdir " + project + " --entrypoint cloud-sql-proxy tools:1 --address 0.0.0.0 --port 5001 p:r:i",
		},
	} {
		wrapped, err := container.Background(test.command)

		if err != nil {
			t.Fatal(err)
		}

		if got := strings.Join(wrapped.Arguments, " "); !strings.HasSuffix(got, test.want) || !strings.Contains(got, " --name taito-") {
			t.Errorf("%s:\n got %s\nwant %s", name, got, test.want)
		}
	}

	// With the network of the host nothing changes.
	container.Network = func() string { return HostNetwork }

	wrapped, err = container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(wrapped.Arguments, " "); strings.Contains(got, HostAlias) || !strings.Contains(got, "--host 127.0.0.1") {
		t.Errorf("the host network: %s", got)
	}
}

// The values of the settings that a container on another network gets
// stay out of the docker command, and the value of the command wins over
// that of taito.
func TestContainerPassesBridgedSettingsByName(t *testing.T) {
	container, _, project := testContainer(t, nil)
	container.Network = func() string { return "bridge" }
	container.Environ = []string{"HTTPS_PROXY=http://user:pw@127.0.0.1:3128", "TF_VAR_database_url=postgres://app:stale@localhost/db"}

	command := New(project, "terraform", "plan")
	command.Secrets = []string{"TF_VAR_database_url=postgres://app:fresh@localhost/db"}
	command.Inherited = []string{"TF_VAR_cache=redis://localhost:6379"}

	wrapped, err := container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(wrapped.Arguments, " ")

	if !strings.Contains(got, "--env HTTPS_PROXY --env TF_VAR_cache --env TF_VAR_database_url --network bridge ") ||
		strings.Contains(got, "pw@") || strings.Contains(got, "stale") || strings.Contains(got, "fresh") || strings.Contains(wrapped.String(), "pw@") {
		t.Errorf("arguments: %s\ncommand: %s", got, wrapped.String())
	}

	// The process gets the last entry of a name.
	environment := map[string]string{}

	for _, entry := range slices.Concat(container.Environ, wrapped.Inherited, wrapped.Environment, wrapped.Secrets) {
		name, value, _ := strings.Cut(entry, "=")
		environment[name] = value
	}

	for name, want := range map[string]string{
		"HTTPS_PROXY":         "http://user:pw@host.docker.internal:3128",
		"TF_VAR_database_url": "postgres://app:fresh@host.docker.internal/db",
		"TF_VAR_cache":        "redis://host.docker.internal:6379",
	} {
		if environment[name] != want {
			t.Errorf("%s = %q, want %q", name, environment[name], want)
		}
	}
}

// A command for a pod and the SQL of a database client run on other
// computers, whose loopback hosts are their own.
func TestContainerKeepsTheLoopbackHostsOfOtherComputers(t *testing.T) {
	container, _, project := testContainer(t, nil)
	container.Network = func() string { return "bridge" }

	for _, test := range []struct{ argv, want []string }{
		{
			[]string{"kubectl", "--server", "https://localhost:6443", "exec", "web", "--", "curl", "http://localhost:3000"},
			[]string{"--server", "https://host.docker.internal:6443", "exec", "web", "--", "curl", "http://localhost:3000"},
		},
		{
			[]string{"psql", "-h", "localhost", "-c", "COPY t FROM PROGRAM 'curl http://localhost/x'", "--command=SELECT 'http://localhost/'"},
			[]string{"-h", "host.docker.internal", "-c", "COPY t FROM PROGRAM 'curl http://localhost/x'", "--command=SELECT 'http://localhost/'"},
		},
		{
			[]string{"mysql", "-h", "127.0.0.1", "--execute", "SELECT 'http://localhost/'", "-e", "SELECT '@localhost/'", "--execute=SELECT '/localhost/'"},
			[]string{"-h", "host.docker.internal", "--execute", "SELECT 'http://localhost/'", "-e", "SELECT '@localhost/'", "--execute=SELECT '/localhost/'"},
		},
		{
			// The options are SQL only for their own clients.
			[]string{"pg_dump", "-h", "localhost", "-c", "--file=/localhost/x"},
			[]string{"-h", "host.docker.internal", "-c", "--file=/host.docker.internal/x"},
		},
	} {
		wrapped, err := container.Wrap(New(project, test.argv...), false, false)

		if err != nil {
			t.Fatal(err)
		}

		if got := wrapped.Arguments[slices.Index(wrapped.Arguments, "tools:1")+1:]; !slices.Equal(got, test.want) {
			t.Errorf("%q:\n got %q\nwant %q", test.argv, got, test.want)
		}
	}
}

// Docker refuses two mounts on one path, so the home directory is either
// empty or mounted, and never mounted whole for a file in it.
func TestContainerMountsTheHomeDirectoryOnce(t *testing.T) {
	container, home, _ := testContainer(t, nil)
	container.Project = func() string { return "" }

	count := func(command Command, target string) int {
		found := 0

		for index, argument := range command.Arguments {
			if (argument == "--tmpfs" || argument == "--volume") && strings.HasPrefix(command.Arguments[index+1], target+":") {
				found++
			}
		}

		return found
	}

	// Outside a project in the home directory, the tool works in it.
	wrapped, err := container.Wrap(New(home, "psql", "-f", "in.sql"), false, false)

	if err != nil || count(wrapped, home) != 1 || slices.Contains(wrapped.Arguments, "--tmpfs") ||
		!slices.Contains(wrapped.Arguments, home+":"+home) || !slices.Contains(wrapped.Arguments, "HOME="+home) {
		t.Errorf("in the home directory: %v, %q", err, wrapped.Arguments)
	}

	// A new file directly in the home directory would need all of it.
	elsewhere := t.TempDir()

	for _, argument := range []string{filepath.Join(home, "new.sql"), "--file=" + filepath.Join(home, "new.sql"), home} {
		wrapped, err = container.Wrap(New(elsewhere, "pg_dump", argument), false, false)

		if err == nil || !strings.Contains(err.Error(), "does not mount the whole home directory") {
			t.Errorf("%s: %v, %q", argument, err, wrapped.Arguments)
		}
	}

	// An existing file of the home directory is mounted by itself, and one
	// in a directory under it with its directory.
	existing := filepath.Join(home, "old.sql")

	if err := os.WriteFile(existing, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(filepath.Join(home, "dumps"), 0o700); err != nil {
		t.Fatal(err)
	}

	wrapped, err = container.Wrap(New(elsewhere, "pg_dump", "-f", existing, filepath.Join(home, "dumps", "new.sql")), false, false)

	if err != nil || count(wrapped, home) != 1 || !slices.Contains(wrapped.Arguments, existing+":"+existing) ||
		!slices.Contains(wrapped.Arguments, filepath.Join(home, "dumps")+":"+filepath.Join(home, "dumps")) {
		t.Errorf("files in the home directory: %v, %q", err, wrapped.Arguments)
	}
}
