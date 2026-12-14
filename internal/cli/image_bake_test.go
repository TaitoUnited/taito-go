package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const bakeConfig = `version: 1
images:
  web:
    bakeFile: docker-bake.hcl
    bakeTarget: web
    imageTagVariable: TAG
  plain:
    bakeFile: docker-bake.hcl
    bakeTarget: web
  undeclared:
    bakeFile: docker-bake.hcl
    bakeTarget: web
    imageTagVariable: VERSION
`

const bakeFile = `# variable "VERSION" {} is only a comment
variable "TAG" {
  default = "dev"
}

target "web" {
  tags = ["registry.example.com/web:${TAG}"]
}
`

// invokeBake runs taito in a project with bakeConfig and bakeFile.
func invokeBake(t *testing.T, args ...string) result {
	t.Helper()
	directory := t.TempDir()

	for name, content := range map[string]string{"taito.yaml": bakeConfig, "docker-bake.hcl": bakeFile} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func TestImageBakePassesTheTagInTheBakeVariable(t *testing.T) {
	out := invokeBake(t, "image", "bake", "--image-tag", "1.4.2", "web")

	if out.err != nil {
		t.Fatal(out.err)
	}

	if len(out.runner.Calls) != 1 ||
		!slices.Contains(out.runner.Calls[0].Environment, "TAG=1.4.2") {
		t.Fatalf("calls: %v", out.runner.Calls)
	}

	plan := invokeBake(t, "image", "bake", "--plan", "--image-tag", "1.4.2", "web")

	if plan.err != nil || len(plan.runner.Calls) != 0 ||
		!strings.Contains(plan.stdout, "TAG=1.4.2 docker buildx bake -f ") {
		t.Fatalf("plan: %v\n%s", plan.err, plan.stdout)
	}

	// Without --image-tag, the Bake file keeps its default.
	out = invokeBake(t, "image", "bake", "plain")

	if out.err != nil || len(out.runner.Calls) != 1 || len(out.runner.Calls[0].Environment) != 0 {
		t.Fatalf("err %v, calls: %v", out.err, out.runner.Calls)
	}
}

func TestImageBakeRefusesATagThatBakeWouldIgnore(t *testing.T) {
	for _, test := range []struct{ target, tag, want string }{
		{"plain", "1.4.2", "set images.plain.imageTagVariable"},
		{"undeclared", "1.4.2", "docker-bake.hcl does not declare variable VERSION"},
		{"web", "-x", `invalid image tag "-x"`},
	} {
		out := invokeBake(t, "image", "bake", "--image-tag", test.tag, test.target)

		if out.err == nil || !strings.Contains(out.err.Error(), test.want) ||
			len(out.runner.Calls) != 0 {
			t.Errorf(
				"%s: err %v, calls %v; want %q",
				test.target,
				out.err,
				out.runner.Lines(),
				test.want,
			)
		}
	}
}
