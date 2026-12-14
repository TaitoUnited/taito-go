package bridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func TestDefaultSecretSource(t *testing.T) {
	for env, want := range map[string]string{"prod": "stag", "prod-eu": "stag", "stag": "prod", "test": "dev", "f-login": "dev", "dev": ""} {
		if got := defaultSecretSource(env); got != want {
			t.Errorf("defaultSecretSource(%q) = %q, want %q", env, got, want)
		}
	}
}

func TestParseSecretExports(t *testing.T) {
	values, err := parseSecretExports(
		"export secret_value_0='plain';\nexport secret_value_1='it'\\''s\nmulti';\n",
	)

	if err != nil || values["secret_value_0"] != "plain" ||
		values["secret_value_1"] != "it's\nmulti" {
		t.Fatalf("values %q, %v", values, err)
	}

	if _, err := parseSecretExports("export secret_value_0='open"); err == nil {
		t.Fatal("an unterminated value was accepted")
	}
}

func TestFetchDefaultSecretsExportsTheSourceValues(t *testing.T) {
	t.Setenv("default_secret_value_0", "")
	os.Unsetenv("default_secret_value_0")

	project := t.TempDir()
	file := filepath.Join(project, "tmp", "secrets", "taito-secrets")
	env := map[string]string{
		"taito_env":          "test",
		"taito_environments": "dev test prod",
		"taito_project_path": project,
	}
	step, output, runner := testStep(t, env)
	runner.On("taito").Returns("")
	// The fake taito writes the file the real one would.
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}

	original := step.runner
	step.runner = writeOnRun{
		Runner: original,
		file:   file,
		data:   "export secret_value_0='from dev';\n",
	}

	if err := step.fetchDefaultSecrets(); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("default_secret_value_0") != "from dev" || fileExists(file) ||
		!strings.Contains(output.String(), "Default values were read successfully") {
		t.Fatalf(
			"default %q, output %q, ran %q",
			os.Getenv("default_secret_value_0"),
			output.String(),
			runner.Lines(),
		)
	}

	if want := "taito -q secret-show:dev --save-as-taito-secrets"; runner.Lines()[1] != want {
		t.Fatalf("ran %q", runner.Lines())
	}

	step, output, _ = testStep(t, env)

	if err := step.fetchDefaultSecrets(); err != nil ||
		!strings.Contains(output.String(), "already exist") {
		t.Fatalf("existing defaults: %v, %q", err, output.String())
	}
}

// writeOnRun writes a file when it runs taito, as a nested taito command
// would.
type writeOnRun struct {
	process.Runner
	file, data string
}

func (runner writeOnRun) Run(
	ctx context.Context,
	command process.Command,
	streams process.IO,
) error {
	if command.Arguments[0] == "taito" {
		if err := os.WriteFile(runner.file, []byte(runner.data), 0o600); err != nil {
			return err
		}
	}

	return runner.Runner.Run(ctx, command, streams)
}
