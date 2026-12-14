package bridge

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func generateEnv(extra map[string]string) map[string]string {
	env := map[string]string{
		"taito_project":      "acme",
		"taito_env":          "dev",
		"taito_secret_names": "acme-dev-db.password acme-dev-api.key shared.token acme-dev-other.password",
		"secret_name_0":      "acme-dev-db.password",
		"secret_method_0":    "random",
		"secret_namespace_0": "dev",
		"secret_name_1":      "acme-dev-api.key",
		"secret_method_1":    "manual-10",
		"secret_namespace_1": "dev",
		"secret_name_2":      "shared.token",
		"secret_method_2":    "read/common",
		"secret_namespace_2": "dev",
		"secret_name_3":      "acme-dev-other.password",
		"secret_method_3":    "random-words-3",
		"secret_namespace_3": "dev",
	}

	maps.Copy(env, extra)

	return env
}

func TestGenerateSecretsByMethod(t *testing.T) {
	step, output, _ := secretStep(t, generateEnv(nil))
	step.streams.Stdin = strings.NewReader("short\nshort\nlong-enough-value\nlong-enough-value\n")

	if err := step.generateSecrets(true, ""); err != nil {
		t.Fatal(err)
	}

	if value := os.Getenv(
		"secret_value_0",
	); len(value) != 48 ||
		os.Getenv("secret_changed_0") != "true" {
		t.Fatalf("random = %q", value)
	}

	if value := os.Getenv("secret_value_1"); value != "long-enough-value" {
		t.Fatalf("manual = %q", value)
	}

	if os.Getenv("secret_changed_2") != "" {
		t.Fatal("generated a referenced secret")
	}

	if words := strings.Split(os.Getenv("secret_value_3"), "-"); len(words) != 3 {
		t.Fatalf("words = %q", words)
	}

	for _, want := range []string{"\ndb.password\n", "Random string generated (48 characters)", "New secret value (min 10 characters):", "Random words generated (3 words)"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, output.String())
		}
	}
}

func TestGenerateSecretsAskAndFilter(t *testing.T) {
	step, output, runner := secretStep(t, generateEnv(map[string]string{
		"taito_secret_hints": "db.password=Used by the API\nother=Unrelated",
	}))
	runner.On("/bin/bash").Fails(1, "")

	if err := step.generateSecrets(false, "db"); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("secret_changed_0") != "" || len(runner.Calls) != 1 ||
		runner.Calls[0].Arguments[4] != "Update value for 'db.password' with method random" {
		t.Fatalf("declined: %q", runner.Lines())
	}

	if !strings.Contains(output.String(), "Used by the API") ||
		strings.Contains(output.String(), "Unrelated") {
		t.Fatalf("hints %q", output.String())
	}
}

func TestGenerateLocalSecretsUseTheDefaultPassword(t *testing.T) {
	step, output, _ := secretStep(
		t,
		generateEnv(
			map[string]string{
				"taito_env":          "local",
				"taito_secret_names": "a",
				"secret_name_0":      "acme-local-db.password",
			},
		),
	)

	if err := step.generateSecrets(true, ""); !errors.Is(err, ExitStatus(1)) {
		t.Fatalf("without a default password: %v", err)
	}

	t.Setenv("taito_default_password", "local-password")

	if err := step.generateSecrets(
		true,
		"",
	); err != nil ||
		os.Getenv("secret_value_0") != "local-password" {
		t.Fatalf("local: %v, %q", err, os.Getenv("secret_value_0"))
	}

	if !strings.Contains(
		output.String(),
		"Using the configured default password for the local environment",
	) {
		t.Fatalf("output %q", output.String())
	}
}

func TestGenerateSecretsFromFilesAndTemplates(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.MkdirAll("scripts", 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		"scripts/config.json",
		[]byte(`{"project":"${PROJECT}"}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile("key.json", []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	step, _, _ := secretStep(t, map[string]string{
		"taito_project": "acme-app", "taito_env": "dev", "taito_secret_names": "a b c",
		"secret_name_0": "app.config", "secret_method_0": "template-config.json",
		"secret_name_1": "app.key", "secret_method_1": "file",
		"secret_name_2": "app.thing", "secret_method_2": "unknown",
	})
	step.streams.Stdin = strings.NewReader("missing.json\nkey.json\n")
	err := step.generateSecrets(true, "")

	if !errors.Is(err, ExitStatus(1)) {
		t.Fatalf("unknown method: %v", err)
	}

	template := strings.TrimPrefix(os.Getenv("secret_value_0"), "secret_file:")

	if data, err := os.ReadFile(template); err != nil || string(data) != `{"project":"acme_app"}` {
		t.Fatalf("template %q: %q, %v", template, data, err)
	}

	if os.Getenv("secret_value_1") != "secret_file:key.json" {
		t.Fatalf("file = %q", os.Getenv("secret_value_1"))
	}

	step.deleteGeneratedFiles(true)

	if fileExists(template) || !fileExists("key.json") {
		t.Fatal("cleanup removed the wrong files")
	}
}

func TestGenerateSecretsCleansUpAfterTheCommand(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.MkdirAll(filepath.Join("tmp", "taito-secret-x"), 0o700); err != nil {
		t.Fatal(err)
	}

	generated := filepath.Join("tmp", "taito-secret-x", "private.key")

	if err := os.WriteFile(generated, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	step, output, _ := secretStep(
		t,
		map[string]string{"taito_generated_secret_file_0": generated, "taito_secret_names": ""},
		"arg",
	)
	step.next = func([]string) error {
		if !fileExists(generated) {
			t.Error("removed before the command ended")
		}

		return errors.New("later step failed")
	}

	if err := step.generateSecretsThen(true, ""); err == nil || err.Error() != "later step failed" {
		t.Fatalf("err = %v", err)
	}

	if fileExists(generated) || fileExists(filepath.Dir(generated)) || output.Len() != 0 {
		t.Fatalf("kept generated files, output %q", output.String())
	}
}

func TestSecretHints(t *testing.T) {
	step, _, _ := testStep(t, map[string]string{
		"taito_global_secret_hints": "\n  db.password=Database *password*\n",
		"taito_secret_hints":        "\napi=API key\n",
	})

	if got := step.secretHint("acme-db.password"); got != "Database password" {
		t.Fatalf("hint %q", got)
	}

	if got := step.secretHint("other"); got != "" {
		t.Fatalf("hint %q", got)
	}
}
