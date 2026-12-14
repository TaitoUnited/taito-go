package process_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// checking is a runner that looks at the files of a command while it
// runs.
type checking struct {
	processtest.Runner

	check func(process.Command) error
}

func (runner *checking) Run(
	ctx context.Context,
	command process.Command,
	streams process.IO,
) error {
	if err := runner.check(command); err != nil {
		return err
	}

	return runner.Runner.Run(ctx, command, streams)
}

func TestFilesExistOnlyWhileTheCommandRuns(t *testing.T) {
	root := t.TempDir()
	rendered := filepath.Join(root, ".taito", "rendered", "values.json")
	kept := filepath.Join(root, "scripts", "merged.json")

	if err := os.MkdirAll(filepath.Dir(kept), 0o755); err != nil {
		t.Fatal(err)
	}

	command := process.New(root, "terraform", "apply")
	command.Files = []process.File{
		{Path: rendered, Data: []byte("{}\n"), Parents: 2},
		{Path: kept, Data: []byte("{}\n")},
	}

	runner := &checking{check: func(process.Command) error {
		for _, path := range []string{rendered, kept} {
			info, err := os.Stat(path)

			if err != nil {
				return err
			}

			if info.Mode().Perm() != 0o600 {
				return errors.New(path + " is readable by others")
			}
		}

		return nil
	}}
	commands := []process.Command{command}

	if err := process.RunAll(context.Background(), runner, commands, process.IO{}); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{rendered, kept, filepath.Join(root, ".taito")} {
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is left behind: %v", path, err)
		}
	}

	// The directory of a file with no Parents stays.
	if _, err := os.Stat(filepath.Dir(kept)); err != nil {
		t.Error(err)
	}

	// A failing command leaves nothing behind either.
	runner.check = func(process.Command) error { return errors.New("failed") }

	if err := process.RunAll(context.Background(), runner, commands, process.IO{}); err == nil {
		t.Fatal("no error")
	}

	if _, err := os.Stat(rendered); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is left behind after a failure: %v", rendered, err)
	}
}

func TestSecretRefsPrintAsMasked(t *testing.T) {
	command := process.New("", "terraform", "apply")
	command.SecretRefs = []string{"TF_VAR_api_token=token"}

	if line := command.String(); line != "TF_VAR_api_token=*** terraform apply" {
		t.Errorf("line %q", line)
	}

	encoded, err := command.MarshalJSON()

	if err != nil || !strings.Contains(string(encoded), `"TF_VAR_api_token=***"`) ||
		strings.Contains(string(encoded), "=token") {
		t.Errorf("JSON %s, %v", encoded, err)
	}

	// Once the caller has read the secret, it prints once.
	command.Secrets = []string{"TF_VAR_api_token=s3cret"}

	if line := command.String(); line != "TF_VAR_api_token=*** terraform apply" {
		t.Errorf("line with the value read %q", line)
	}
}
