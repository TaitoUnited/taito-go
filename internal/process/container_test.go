package process

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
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
		"docker", "run", "--rm", "--interactive", "--tty", "--user", "501:20",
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
