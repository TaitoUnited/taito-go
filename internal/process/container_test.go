package process

import (
	"context"
	"errors"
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
		RunOptions: []string{"--memory", "1g"},
		Home:       home,
		Environ: []string{
			"KUBECONFIG=/k",
			"PGPASSWORD=p",
			"PATH=/bin",
			"EDITOR=vi",
			"TF_VAR_a=1",
		},
		UID: 501,
		GID: 20,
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
		"docker",
		"run",
		"--rm",
		"--init",
		"--pull",
		"never",
		"--interactive",
		"--tty",
		"--user",
		"501:20",
		"--env",
		"HOME=" + home,
		"--tmpfs",
		home + ":exec,mode=1777",
		"--mount",
		"type=bind,source=" + filepath.Join(home, ".config/gcloud") +
			",target=" + filepath.Join(home, ".config/gcloud"),
		"--mount",
		"type=bind,source=" + filepath.Join(
			home,
			".kube",
		) + ",target=" + filepath.Join(
			home,
			".kube",
		),
		"--mount",
		"type=bind,source=" + project + ",target=" + project,
		"--env",
		"KUBECONFIG",
		"--env",
		"TF_DATA_DIR",
		"--env",
		"TF_VAR_a",
		"--env",
		"TOKEN",
		"--network",
		"host",
		"--memory",
		"1g",
		"--workdir",
		filepath.Join(project, "infra"),
		"--entrypoint",
		"terraform",
		"tools:1",
		"plan",
		"-input=false",
	}

	if !slices.Equal(wrapped.Arguments, want) {
		t.Errorf("arguments:\n got %q\nwant %q", wrapped.Arguments, want)
	}

	// The values stay in the environment of the docker client, and the
	// summary still names the tool.
	if !slices.Equal(wrapped.Secrets, command.Secrets) ||
		!slices.Equal(wrapped.Environment, command.Environment) ||
		wrapped.Directory != command.Directory ||
		Summary(wrapped) != "terraform plan" ||
		strings.Contains(wrapped.String(), "secret") {
		t.Errorf("wrapped command: %+v", wrapped)
	}

	// Without input or a terminal the container gets neither, and a
	// directory outside the project is mounted too.
	elsewhere := t.TempDir()
	wrapped, err = container.Wrap(New(elsewhere, "psql", "-c", "select 1"), false, false)

	if err != nil || slices.Contains(wrapped.Arguments, "--interactive") ||
		slices.Contains(wrapped.Arguments, "--tty") ||
		!slices.Contains(volumes(wrapped), elsewhere+":"+elsewhere) ||
		!slices.Contains(volumes(wrapped), project+":"+project) {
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

	if err := RunAll(
		t.Context(),
		container,
		commands,
		IO{Stdin: strings.NewReader("yes\n"), Stdout: io.Discard},
	); err != nil {
		t.Fatal(err)
	}

	if len(record.commands) != 2 ||
		slices.Contains(record.commands[0].Arguments, "--interactive") ||
		!slices.Contains(record.commands[1].Arguments, "--interactive") ||
		!slices.Equal(record.input, []bool{false, true}) {
		t.Errorf("commands: %q, input %v", record.commands, record.input)
	}

	// On the host every command inherits the input, as before.
	record = &recorder{}

	if err := RunAll(
		t.Context(),
		record,
		commands,
		IO{Stdin: strings.NewReader("yes\n")},
	); err != nil ||
		!slices.Equal(record.input, []bool{true, true}) {
		t.Errorf("host sequence: %v, input %v", err, record.input)
	}
}

// volumes returns the bind mounts of command as SOURCE:TARGET, with :ro
// for a read-only one.
func volumes(command Command) []string {
	var mounts []string

	for index, argument := range command.Arguments {
		if argument != "--mount" {
			continue
		}

		mount := strings.TrimPrefix(command.Arguments[index+1], "type=bind,source=")
		mount = strings.Replace(mount, ",target=", ":", 1)
		mounts = append(mounts, strings.Replace(mount, ",readonly", ":ro", 1))
	}

	return mounts
}

// gcloud container clusters get-credentials creates the first file of
// KUBECONFIG when it is missing, so it gets the directory of the file; a
// file that exists is mounted alone, and a missing later file not at all.
func TestContainerMountsTheDirectoryOfAMissingKubeconfig(t *testing.T) {
	container, _, _ := testContainer(t, nil)
	outside, other := t.TempDir(), t.TempDir()
	kubeconfig := filepath.Join(outside, "kubeconfig")

	mounted := func() []string {
		t.Helper()

		wrapped, err := container.Wrap(New("", "gcloud", "container", "clusters",
			"get-credentials", "c"), false, false)

		if err != nil {
			t.Fatal(err)
		}

		return volumes(wrapped)
	}

	container.Environ = []string{
		"KUBECONFIG=" + kubeconfig + string(os.PathListSeparator) + filepath.Join(other, "x"),
	}

	if got := mounted(); !slices.Contains(got, outside+":"+outside) ||
		slices.ContainsFunc(
			got,
			func(mount string) bool { return strings.HasPrefix(mount, other) },
		) {
		t.Errorf("missing kubeconfig: %q", got)
	}

	if err := os.WriteFile(kubeconfig, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if got := mounted(); !slices.Contains(got, kubeconfig+":"+kubeconfig) ||
		slices.Contains(got, outside+":"+outside) {
		t.Errorf("kubeconfig that exists: %q", got)
	}
}

// Files that a command names outside the project are mounted too.
func TestContainerMountsTheFilesOfACommand(t *testing.T) {
	container, home, project := testContainer(t, nil)
	outside := t.TempDir()
	dump, kubeconfig := filepath.Join(
		outside,
		"dumps",
		"old.sql",
	), filepath.Join(
		outside,
		"kubeconfig",
	)

	for _, path := range []string{dump, kubeconfig, filepath.Join(project, "in.sql"), filepath.Join(home, ".kube", "config")} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	container.Environ = []string{
		"KUBECONFIG=" + kubeconfig + string(
			os.PathListSeparator,
		) + filepath.Join(
			home,
			".kube",
			"config",
		),
		"PGSSLROOTCERT=/missing/ca.pem",
	}
	container.Passwd = filepath.Join(outside, "passwd")
	target := filepath.Join(outside, "new", "out.sql")

	wrapped, err := container.Wrap(
		New(
			project,
			"psql",
			"--file",
			dump,
			"--output="+filepath.Join(outside, "dumps", "new.sql"),
			"-f",
			"in.sql",
			"--log-file",
			target,
			"/bin/sh",
			"/",
			"https://example.com/a",
		),
		false,
		false,
	)

	if err != nil {
		t.Fatal(err)
	}

	// psql gets no credential directory, nor a kubeconfig: KUBECONFIG is
	// no variable of a database client.
	got := volumes(wrapped)
	want := []string{
		project,
		// The file that exists, then the directory of the one that does not.
		dump, filepath.Join(outside, "dumps"),
	}

	for index, path := range want {
		want[index] = path + ":" + path
	}

	want = append(want, container.Passwd+":/etc/passwd:ro")

	if !slices.Equal(got, want) {
		t.Errorf("volumes:\n got %q\nwant %q", got, want)
	}

	// What follows -- of kubectl is a command for the pod.
	wrapped, err = container.Wrap(
		New(project, "kubectl", "exec", "web", "--", "cat", dump),
		false,
		false,
	)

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

	// A docker that ignores SIGTERM, and records what it removes. It says
	// when it ignores SIGTERM: under load a shell may take longer than any
	// fixed wait to get there, and a SIGTERM before that ends it within the
	// grace period, so that Stop rightly removes nothing.
	removed, ready := filepath.Join(project, "removed"), filepath.Join(project, "ready")
	docker := filepath.Join(project, "docker")
	script := "#!/bin/sh\nif [ \"$1\" = rm ]; then echo \"$@\" > " + removed + "; exit 0; fi\ntrap '' TERM\n: > " + ready +
		"\nwhile :; do sleep 0.05; done\n"

	if err := os.WriteFile(docker, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	wrapped.Arguments[0] = docker

	background, err := Start(wrapped, IO{})

	if err != nil {
		t.Fatal(err)
	}

	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			break
		}

		if time.Now().After(deadline) {
			background.Stop(0)
			t.Fatal("the docker script did not start")
		}
	}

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

	command := New(
		project,
		"psql",
		"--host",
		"127.0.0.1",
		"--port=5432",
		"postgres://app@localhost:6000/db",
		"--command",
		"SELECT 'localhost'",
	)
	command.Environment = []string{"MYSQL_HOST=127.0.0.1"}
	// A password that reads like a host is no address.
	command.Secrets = []string{
		"DATABASE_URL=postgres://app:secret@127.0.0.1/db",
		"PGPASSWORD=localhost",
	}

	wrapped, err := container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(wrapped.Arguments, " ")

	for _, want := range []string{
		"--env DATABASE_URL --env MYSQL_HOST --env NO_PROXY --env PGHOST --env PGPASSWORD ",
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
		"DATABASE_URL=postgres://app:secret@127.0.0.1/db",
		"PGPASSWORD=localhost",
		"DATABASE_URL=postgres://app:secret@host.docker.internal/db",
		"MYSQL_HOST=host.docker.internal",
		"PGHOST=host.docker.internal",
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
			"--publish 127.0.0.1:8080:8080 --memory 1g --workdir " + project + " --entrypoint kubectl tools:1 --context c port-forward web-1 8080:80 --address 0.0.0.0",
		},
		"port-forward on every address": {
			New(project, "kubectl", "port-forward", "web-1", "8080", "--address=0.0.0.0"),
			"--publish 0.0.0.0:8080:8080 --memory 1g --workdir " + project + " --entrypoint kubectl tools:1 port-forward web-1 8080 --address=0.0.0.0",
		},
		"Cloud SQL proxy": {
			New(project, "cloud-sql-proxy", "--address", "127.0.0.1", "--port", "5001", "p:r:i"),
			"--publish 127.0.0.1:5001:5001 --memory 1g --workdir " + project + " --entrypoint cloud-sql-proxy tools:1 --address 0.0.0.0 --port 5001 p:r:i",
		},
	} {
		wrapped, err := container.Background(test.command)

		if err != nil {
			t.Fatal(err)
		}

		got := strings.Join(wrapped.Arguments, " ")

		if !strings.HasSuffix(got, test.want) || !strings.Contains(got, " --name taito-") {
			t.Errorf("%s:\n got %s\nwant %s", name, got, test.want)
		}
	}

	// With the network of the host nothing changes.
	container.Network = func() string { return HostNetwork }

	wrapped, err = container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	if got := strings.Join(
		wrapped.Arguments,
		" ",
	); strings.Contains(got, HostAlias) ||
		!strings.Contains(got, "--host 127.0.0.1") {
		t.Errorf("the host network: %s", got)
	}
}

// The values of the settings that a container on another network gets
// stay out of the docker command, and the value of the command wins over
// that of taito.
func TestContainerPassesBridgedSettingsByName(t *testing.T) {
	container, _, project := testContainer(t, nil)
	container.Network = func() string { return "bridge" }
	container.Environ = []string{
		"HTTPS_PROXY=http://user:pw@127.0.0.1:3128",
		"TF_VAR_database_url=postgres://app:stale@localhost/db",
	}

	command := New(project, "terraform", "plan")
	command.Secrets = []string{"TF_VAR_database_url=postgres://app:fresh@localhost/db"}
	command.Inherited = []string{"TF_VAR_cache=redis://localhost:6379"}

	wrapped, err := container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	got := strings.Join(wrapped.Arguments, " ")

	if !strings.Contains(
		got,
		"--env HTTPS_PROXY --env TF_VAR_cache --env TF_VAR_database_url --network bridge ",
	) ||
		strings.Contains(got, "pw@") ||
		strings.Contains(got, "stale") ||
		strings.Contains(got, "fresh") ||
		strings.Contains(wrapped.String(), "pw@") {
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

		if got := wrapped.Arguments[slices.Index(wrapped.Arguments, "tools:1")+1:]; !slices.Equal(
			got,
			test.want,
		) {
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
			value := command.Arguments[index+min(1, len(command.Arguments)-index-1)]

			if argument == "--tmpfs" && strings.HasPrefix(value, target+":") ||
				argument == "--mount" && strings.HasSuffix(value, ",target="+target) {
				found++
			}
		}

		return found
	}

	// Outside a project in the home directory, the tool works in it.
	wrapped, err := container.Wrap(New(home, "psql", "-f", "in.sql"), false, false)

	if err != nil || count(wrapped, home) != 1 || slices.Contains(wrapped.Arguments, "--tmpfs") ||
		!slices.Contains(
			volumes(wrapped),
			home+":"+home,
		) || !slices.Contains(wrapped.Arguments, "HOME="+home) {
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

	wrapped, err = container.Wrap(
		New(elsewhere, "pg_dump", "-f", existing, filepath.Join(home, "dumps", "new.sql")),
		false,
		false,
	)

	if err != nil || count(wrapped, home) != 1 ||
		!slices.Contains(volumes(wrapped), existing+":"+existing) ||
		!slices.Contains(
			volumes(wrapped),
			filepath.Join(home, "dumps")+":"+filepath.Join(home, "dumps"),
		) {
		t.Errorf("files in the home directory: %v, %q", err, wrapped.Arguments)
	}
}

// Each tool gets only the credential directories that it needs, read only
// where it only reads them.
func TestContainerMountsTheCredentialsOfEachTool(t *testing.T) {
	container, home, project := testContainer(t, nil)

	for _, directory := range credentialDirectories {
		if err := os.MkdirAll(filepath.Join(home, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	path := func(name string) string { return filepath.Join(home, name) + ":" + filepath.Join(home, name) }

	// With --gcloud-auth the proxy runs gcloud, which writes its directory.
	got := credentialsOf([]string{"cloud-sql-proxy", "--gcloud-auth", "p:r:i"})

	if len(got) != 1 || got[0] != (credential{".config/gcloud", false}) {
		t.Errorf("proxy with --gcloud-auth: %v", got)
	}

	for program, want := range map[string][]string{
		"psql":            nil,
		"pg_dump":         nil,
		"mysql":           nil,
		"sqitch":          nil,
		"cloud-sql-proxy": {path(".config/gcloud") + ":ro"},
		"gcloud":          {path(".config/gcloud"), path(".kube")},
		"aws":             {path(".aws"), path(".kube")},
		"az":              {path(".azure"), path(".kube")},
		"kubelogin":       {path(".azure"), path(".kube")},
		"kubectl":         {path(".aws"), path(".azure"), path(".config/gcloud"), path(".kube")},
		"helm":            {path(".aws"), path(".azure"), path(".config/gcloud"), path(".kube")},
		"terraform": {
			path(".aws"), path(".azure"), path(".config/gcloud"), path(".kube"), path(".ssh") + ":ro", path(".terraform.d"),
		},
	} {
		wrapped, err := container.Wrap(New(project, program, "--version"), false, false)

		if err != nil {
			t.Fatal(err)
		}

		got := slices.DeleteFunc(
			volumes(wrapped),
			func(volume string) bool { return !strings.HasPrefix(volume, home+"/") },
		)

		if !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", program, got, want)
		}

		if !slices.Contains(volumes(wrapped), project+":"+project) {
			t.Errorf("%s: no project in %q", program, volumes(wrapped))
		}
	}

	// Every tool of the image has its own list; another program would get
	// every directory.
	for _, program := range containerTools {
		if _, known := toolCredentials[program]; !known {
			t.Errorf("no credentials of %s", program)
		}
	}

	if got := credentialsOf(
		[]string{"other"},
	); len(got) != len(credentialDirectories) ||
		slices.ContainsFunc(got, func(c credential) bool { return c.readOnly }) {
		t.Errorf("credentials of another program: %v", got)
	}
}

// A proxy in the foreground gets a name too, the same as in the
// background.
func TestContainerNamesAProxy(t *testing.T) {
	container, _, project := testContainer(t, nil)

	for _, argv := range [][]string{{"cloud-sql-proxy", "--port", "5001", "p:r:i"}, {"kubectl", "port-forward", "web", "8080"}} {
		wrapped, err := container.Wrap(New(project, argv...), false, false)

		if err != nil {
			t.Fatal(err)
		}

		index := slices.Index(wrapped.Arguments, "--name")

		if index < 0 || !strings.HasPrefix(wrapped.Arguments[index+1], "taito-"+argv[0]+"-") ||
			wrapped.containerName != wrapped.Arguments[index+1] {
			t.Errorf("%q: %q", argv, wrapped.Arguments)
		}

		// In the background it keeps that one name.
		background, err := container.Background(New(project, argv...))

		if err != nil || strings.Count(strings.Join(background.Arguments, " "), "--name") != 1 {
			t.Errorf("background %q: %v, %q", argv, err, background.Arguments)
		}
	}

	if wrapped, err := container.Wrap(
		New(project, "psql", "-c", "select 1"),
		false,
		false,
	); err != nil ||
		slices.Contains(wrapped.Arguments, "--name") {
		t.Errorf("psql: %v, %q", err, wrapped.Arguments)
	}
}

// Prepare runs before the tools of the image, and stops them when it
// fails; the commands of the host do not need it.
func TestContainerPreparesTheImage(t *testing.T) {
	record := &recorder{}
	container, _, project := testContainer(t, record)

	var prepared []string

	failure := errors.New("no image")
	container.Prepare = func(_ context.Context, image string) error {
		prepared = append(prepared, image)

		return nil
	}

	if err := container.Run(
		t.Context(),
		New(project, "git", "status"),
		IO{},
	); err != nil ||
		len(prepared) != 0 {
		t.Fatalf("host command: %v, prepared %q", err, prepared)
	}

	if _, err := container.Output(
		t.Context(),
		New(project, "psql", "-c", "select 1"),
		nil,
	); err != nil ||
		!slices.Equal(prepared, []string{"tools:1"}) {
		t.Fatalf("psql: %v, prepared %q", err, prepared)
	}

	container.Prepare = func(context.Context, string) error { return failure }

	if err := container.Run(t.Context(), New(project, "psql"), IO{}); !errors.Is(err, failure) {
		t.Errorf("run: %v", err)
	}

	if _, err := container.Background(
		New(project, "cloud-sql-proxy", "--port", "5001", "p:r:i"),
	); !errors.Is(
		err,
		failure,
	) {
		t.Errorf("background: %v", err)
	}

	if len(record.commands) != 2 {
		t.Errorf("commands: %q", record.commands)
	}
}

// A tools image that docker would read as an option, or as several words,
// is refused before docker runs.
func TestContainerRefusesAnImageThatIsAnOption(t *testing.T) {
	for _, image := range []string{"--privileged", "-v/:/host", "tools:1 --privileged", ""} {
		container, _, project := testContainer(t, nil)
		container.Image = func() (string, error) { return image, nil }
		prepared := false
		container.Prepare = func(context.Context, string) error {
			prepared = true

			return nil
		}

		if _, err := container.Wrap(
			New(project, "psql"),
			false,
			false,
		); err == nil ||
			!strings.Contains(err.Error(), "invalid tools image") {
			t.Errorf("image %q: Wrap error %v", image, err)
		}

		if err := container.prepare(t.Context(), New(project, "psql")); err == nil || prepared {
			t.Errorf("image %q: prepare error %v, prepared %v", image, err, prepared)
		}
	}
}

// A path with a colon, a comma or a quote in it is mounted as it is, which
// --volume SOURCE:TARGET cannot do.
func TestContainerMountsPathsWithSeparators(t *testing.T) {
	for source, want := range map[string]string{
		"/work/a:b":   "type=bind,source=/work/a:b,target=/work/a:b",
		"/work/a,b":   `type=bind,"source=/work/a,b","target=/work/a,b",readonly`,
		`/work/a"b`:   `type=bind,"source=/work/a""b","target=/work/a""b"`,
		"/work/plain": "type=bind,source=/work/plain,target=/work/plain",
	} {
		got := bind(source, source, strings.Contains(source, ","))

		if len(got) != 2 || got[0] != "--mount" || got[1] != want {
			t.Errorf("bind(%q) = %q, want %q", source, got, want)
		}
	}
}

// An argument cannot name a file in the credential directory of another
// tool, which a setting cannot either.
func TestContainerRefusesTheCredentialsOfAnotherTool(t *testing.T) {
	container, home, _ := testContainer(t, nil)
	credentials := filepath.Join(home, ".aws")

	if err := os.MkdirAll(credentials, 0o700); err != nil {
		t.Fatal(err)
	}

	file := filepath.Join(credentials, "credentials")

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	wrapped, err := container.Wrap(New(t.TempDir(), "psql", "-f", file), false, false)

	if err == nil || !strings.Contains(err.Error(), "credential directory") {
		t.Errorf("psql with a file of ~/.aws: %v, %q", err, wrapped.Arguments)
	}

	// A link to the file, a link to the directory and a directory that
	// holds the credential directory lead there as well.
	links := t.TempDir()
	config := filepath.Join(home, ".config", "gcloud")

	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(file, filepath.Join(links, "creds.sql")); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(credentials, filepath.Join(links, "dir")); err != nil {
		t.Fatal(err)
	}

	for _, argument := range []string{
		filepath.Join(links, "creds.sql"),
		filepath.Join(links, "dir", "credentials"),
		filepath.Join(home, ".config", "dump.sql"),
	} {
		wrapped, err := container.Wrap(New(t.TempDir(), "psql", "-f", argument), false, false)

		if err == nil || !strings.Contains(err.Error(), "credential directory") {
			t.Errorf("psql with %s: %v, %q", argument, err, wrapped.Arguments)
		}
	}

	// gcloud gets its own directory, so a file beside it is no problem.
	if _, err := container.Wrap(
		New(t.TempDir(), "gcloud", "--file", filepath.Join(config, "key.json")),
		false,
		false,
	); err != nil {
		t.Errorf("gcloud with a file of its own directory: %v", err)
	}
}

// A tool gets the variables of the shell that are its own, and not the
// credentials of another tool because the shell has them. What the command
// itself sets always goes.
func TestContainerPassesEachToolItsOwnVariables(t *testing.T) {
	container, _, project := testContainer(t, nil)
	container.Environ = []string{
		"AWS_SECRET_ACCESS_KEY=a",
		"GOOGLE_APPLICATION_CREDENTIALS=/missing/key.json",
		"HTTPS_PROXY=http://proxy",
		"KUBECONFIG=/missing/config",
		"PGPASSWORD=p",
		"PGSSLMODE=require",
		"TF_VAR_password=t",
		"UPCLOUD_TOKEN=u",
	}

	passed := func(command Command) []string {
		t.Helper()

		wrapped, err := container.Wrap(command, false, false)

		if err != nil {
			t.Fatal(err)
		}

		var names []string

		for index, argument := range wrapped.Arguments {
			if argument == "--env" && !strings.HasPrefix(wrapped.Arguments[index+1], "HOME=") {
				names = append(names, wrapped.Arguments[index+1])
			}
		}

		return names
	}

	psql := New(project, "psql", "-c", "select 1")
	psql.Environment = []string{"TAITO_ENV=dev"}

	for name, test := range map[string]struct {
		command Command
		want    []string
	}{
		"psql": {psql, []string{"HTTPS_PROXY", "PGPASSWORD", "PGSSLMODE", "TAITO_ENV"}},
		"kubectl": {New(project, "kubectl", "get", "pods"), []string{
			"AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "HTTPS_PROXY", "KUBECONFIG",
		}},
		"terraform": {New(project, "terraform", "plan"), []string{
			"AWS_SECRET_ACCESS_KEY", "GOOGLE_APPLICATION_CREDENTIALS", "HTTPS_PROXY", "KUBECONFIG",
			"TF_VAR_password", "UPCLOUD_TOKEN",
		}},
		"gcloud": {New(project, "gcloud", "auth", "list"), []string{
			"GOOGLE_APPLICATION_CREDENTIALS", "HTTPS_PROXY", "KUBECONFIG",
		}},
	} {
		if got := passed(test.command); !slices.Equal(got, test.want) {
			t.Errorf("%s gets %q, want %q", name, got, test.want)
		}
	}
}

// kubectl cp names the file of this computer after the --, where an exec
// has the command of the pod.
func TestContainerMountsTheFilesOfKubectlCopy(t *testing.T) {
	project, outside := t.TempDir(), t.TempDir()
	local := filepath.Join(outside, "dump.sql")

	if err := os.WriteFile(local, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	container := Container{
		Runner:  Exec{},
		Image:   func() (string, error) { return "tools:1", nil },
		Project: func() string { return project },
		Network: func() string { return HostNetwork },
		Home:    t.TempDir(), UID: 1000, GID: 1000,
	}

	for name, test := range map[string]struct {
		arguments []string
		mounted   bool
	}{
		"copy to a pod": {
			[]string{"--namespace", "n", "cp", "--retries=5", "--", local, "pod-1:/tmp/dump.sql"}, true,
		},
		"copy from a pod": {
			[]string{"cp", "--", "pod-1:/tmp/dump.sql", filepath.Join(outside, "out.sql")}, true,
		},
		"exec": {
			[]string{"--namespace", "cp", "exec", "pod-1", "--", "cat", local}, false,
		},
	} {
		wrapped, err := container.Wrap(
			New(project, "kubectl").With(test.arguments...),
			false,
			false,
		)

		if err != nil {
			t.Fatal(name, err)
		}

		line := strings.Join(wrapped.Arguments, " ")

		if got := strings.Contains(line, "source="+outside); got != test.mounted {
			t.Errorf("%s: mounted %v, want %v: %s", name, got, test.mounted, line)
		}
	}
}

// The TLS files of a database client, which the database commands write
// to a temporary directory outside the project, are mounted at their own
// paths, so that the variables that name them hold in the container.
func TestContainerMountsTheTLSFilesOfADatabaseClient(t *testing.T) {
	container, _, project := testContainer(t, nil)
	directory := t.TempDir()

	var files []string

	for _, name := range []string{"ca.pem", "certificate.pem", "key.pem"} {
		path := filepath.Join(directory, name)

		if err := os.WriteFile(path, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}

		files = append(files, path)
	}

	command := New(project, "psql", "-h", "127.0.0.1")
	command.Environment = []string{
		"PGSSLMODE=verify-ca",
		"PGSSLROOTCERT=" + files[0],
		"PGSSLCERT=" + files[1],
		"PGSSLKEY=" + files[2],
	}

	wrapped, err := container.Wrap(command, false, false)

	if err != nil {
		t.Fatal(err)
	}

	got := volumes(wrapped)

	for _, path := range files {
		if !slices.Contains(got, path+":"+path) {
			t.Errorf("%s is not mounted: %q", path, got)
		}
	}
}
