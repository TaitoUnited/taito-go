package bridge

import (
	"bytes"
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestDockerArgumentsPreserveBoundaries(t *testing.T) {
	run := dockerRun{
		interactive:     true,
		user:            "501:20",
		home:            "/Users/test user",
		project:         "/work/my project",
		image:           "registry.example/taito:pinned",
		settings:        []string{"taito_host_project_path=/work/my project"},
		userMounts:      []string{"/tmp/data directory:/data:ro"},
		projectMounts:   []string{"/tmp/cache:/cache"},
		extensionMounts: []string{"/work/my project/extension:/extension"},
	}
	got := run.arguments([]string{"example-exec:dev", "hello world", "*"})
	want := []string{
		"docker", "run", "-it", "--user", "501:20", "-w", "/project",
		"-v", "/Users/test user/.ssh:/home/taito/.ssh",
		"-v", "/Users/test user/.taito:/home/taito/.taito",
		"-v", "/Users/test user/.terraform.d:/home/taito/.terraform.d",
		"-v", "/work/my project:/project",
		"-v", "/Users/test user/.aws:/home/taito/.aws",
		"-v", "/Users/test user/.azure:/home/taito/.azure",
		"-v", "/Users/test user/.config/doctl:/home/taito/.config/doctl",
		"-v", "/Users/test user/.config/gcloud:/home/taito/.config/gcloud",
		"-v", "/Users/test user/.taito/.docker:/home/taito/.docker",
		"-v", "/Users/test user/.kube:/home/taito/.kube",
		"-v", "/tmp/data directory:/data:ro",
		"-v", "/tmp/cache:/cache",
		"-v", "/work/my project/extension:/extension",
		"-e", "taito_host_project_path=/work/my project",
		"--entrypoint", "taito", "--rm", "registry.example/taito:pinned",
		"example-exec:dev", "hello world", "*",
	}

	if !slices.Equal(got, want) {
		t.Fatalf("arguments = %q; want %q", got, want)
	}
}

func TestImageRuntimeMustKnowThePlanOption(t *testing.T) {
	t.Setenv("taito_image", "ghcr.io/example/taito:cli")

	for _, test := range []struct {
		options    []string
		entrypoint string
		contract   string
		fails      bool
	}{
		{[]string{"--plan"}, "taito", ContractVersion + "\n", false},
		{[]string{"--plan"}, "taito", "7\n", true},
		{[]string{"--plan"}, "taito", "", true},
		{[]string{"--plan"}, "/opt/taito-preview/legacy/src/taito", "", false},
		{[]string{"-q"}, "taito", "", false},
	} {
		var stderr bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("docker", "run", "--rm", "--entrypoint", "taito").Returns(test.contract)
		launch := &host{
			ctx:     context.Background(),
			runner:  runner,
			streams: process.IO{Stderr: &stderr},
		}
		launch.options, launch.entrypoint = test.options, test.entrypoint

		err := launch.checkImageRuntime()

		if test.fails != (err != nil) ||
			test.fails &&
				!strings.Contains(stderr.String(), "docker pull ghcr.io/example/taito:cli") {
			t.Errorf("%+v: %v, %q", test, err, stderr.String())
		}

		if wants := slices.Contains(test.options, "--plan") &&
			test.entrypoint == "taito"; wants != (len(runner.Calls) == 1) {
			t.Errorf("%+v: ran %q", test, runner.Text())
		}
	}
}
