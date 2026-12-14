package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestConfigValidateChecksProjectPlugins(t *testing.T) {
	directory := t.TempDir()
	manifest := filepath.Join(directory, "acme", "taito-plugin.yaml")

	if err := os.MkdirAll(filepath.Dir(manifest), 0o755); err != nil {
		t.Fatal(err)
	}

	for path, content := range map[string]string{
		filepath.Join(directory, "taito.yaml"): "version: 1\nplugins: [{path: acme/taito-plugin.yaml}]\nenvironments: {dev: {}}\n",
		manifest:                               "version: 2\nname: acme\nsteps:\n  - workflow: env apply\n    after: secrets.genrate\n    run: [./typo]\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}
	err := run(context.Background(), app, []string{"config", "validate"})

	want := manifest + `: steps[0]: "env apply" is not a command that runs a workflow`

	if err != nil || !strings.Contains(stderr.String(), "warning: "+want) {
		t.Fatalf("error %v, stderr %q, want %q", err, stderr.String(), want)
	}

	// Doctor reports it too.
	stdout.Reset()

	if err := run(context.Background(), app, []string{"doctor"}); err != nil {
		t.Fatal(err)
	}

	if want := "warning: " + want; !strings.Contains(stdout.String(), want) {
		t.Fatalf("doctor lacks %q:\n%s", want, stdout.String())
	}

	report := doctorReport{PluginProblems: []pluginProblem{{Error: true}, {}}}

	if report.problems() != 1 {
		t.Fatalf("problems %d", report.problems())
	}
}
