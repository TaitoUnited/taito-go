package bridge

import (
	"bytes"
	"encoding/base64"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// secretStep is a step that reads the process environment, which the
// secret steps update, and restores the environment after the test.
func secretStep(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()

	saved := os.Environ()

	t.Cleanup(func() {
		os.Clearenv()

		for _, variable := range saved {
			name, value, _ := strings.Cut(variable, "=")
			_ = os.Setenv(name, value)
		}
	})

	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")

		if strings.HasPrefix(name, "secret_") || strings.HasPrefix(name, "taito_") {
			_ = os.Unsetenv(name)
		}
	}

	for name, value := range env {
		_ = os.Setenv(name, value)
	}

	step, output, runner := testStep(t, env, args...)
	step.getenv = os.Getenv
	step.streams.Stdin = strings.NewReader("")

	return step, output, runner
}

func kubeSecretJSON(data map[string]string) string {
	var fields []string

	for key, value := range data {
		fields = append(fields, `"`+key+`":"`+base64.StdEncoding.EncodeToString([]byte(value))+`"`)
	}

	return `{"data":{` + strings.Join(fields, ",") + `}}`
}

func TestKubernetesStoreUsesTheStoredMethod(t *testing.T) {
	step, _, runner := secretStep(t, map[string]string{"taito_namespace": "acme-dev"})
	runner.On("kubectl", "--context", "acme-dev", "--namespace", "acme-dev", "get", "secret").
		Returns(kubeSecretJSON(map[string]string{"password": "hunter2\n", "password.METHOD": "manual", "cert": "PEM", "cert.METHOD": "file"}))

	store := step.secretStore("kubectl")

	if value, err := store.read(
		"acme-dev",
		"app_db.password",
		"",
	); err != nil ||
		value != "hunter2" {
		t.Fatalf("literal = %q, %v", value, err)
	}

	if value, err := store.read(
		"acme-dev",
		"app-db.cert",
		"",
	); err != nil ||
		value != base64.StdEncoding.EncodeToString([]byte("PEM")) {
		t.Fatalf("file = %q, %v", value, err)
	}

	if value, err := store.read(
		"acme-dev",
		"app-db.password.METHOD",
		"manual",
	); err != nil ||
		value != "manual" {
		t.Fatalf("method = %q, %v", value, err)
	}

	if got := runner.Calls[0].Arguments; got[len(got)-1] != "app-db" {
		t.Fatalf("read %q", got)
	}

	if err := store.delete("acme-dev", "app-db.password"); err != nil {
		t.Fatal(err)
	}

	last := len(runner.Calls) - 1

	if !strings.Contains(runner.Lines()[last], "patch secret --type=merge") ||
		runner.Inputs[last] != `{"data":{"password":null,"password.METHOD":null}}` {
		t.Fatalf("delete %q %q", runner.Lines()[last], runner.Inputs[last])
	}
}

func TestStoresNeedALocation(t *testing.T) {
	step, _, _ := secretStep(t, nil)

	for _, provider := range []string{"kubectl", "gcp", "aws-secrets"} {
		if _, err := step.secretStore(provider).read("ns", "a.b", ""); err == nil {
			t.Errorf("%s read without a location", provider)
		}
	}

	if err := step.secretStore("azure").write("ns", "a.b", "manual", nil); err == nil {
		t.Error("azure accepted a write")
	}
}

func TestGoogleStoreCommands(t *testing.T) {
	step, _, runner := secretStep(t, map[string]string{"taito_provider_secrets_location": "acme"})
	store := step.secretStore("gcp")

	runner.On("gcloud", "--project=acme", "secrets", "versions", "access").Returns("UEVN\n")

	if value, err := store.read("dev", "app.cert", "file"); err != nil || value != "UEVN" {
		t.Fatalf("file = %q, %v", value, err)
	}

	if value, err := store.read(
		"dev",
		"app.cert.METHOD",
		"manual",
	); err != nil || value != "" ||
		len(runner.Calls) != 1 {
		t.Fatalf("method = %q, %v, %q", value, err, runner.Lines())
	}

	if err := store.delete(
		"dev",
		"app.cert",
	); err != nil ||
		runner.Lines()[1] != "gcloud --project=acme secrets delete dev_app_cert --quiet" {
		t.Fatalf("delete: %v, %q", err, runner.Lines())
	}

	step, _, runner = secretStep(
		t,
		map[string]string{
			"taito_provider_secrets_location": "acme",
			"taito_provider_secrets_mode":     "backup",
		},
	)

	if err := step.secretStore("gcp").
		write("dev", "app.password", "random", []byte("x")); err != nil ||
		len(runner.Calls) != 0 {
		t.Fatalf("backup of a random value: %v, %q", err, runner.Lines())
	}
}

func TestAWSStoreFallsBackToDevopsInCI(t *testing.T) {
	step, _, runner := secretStep(
		t,
		map[string]string{
			"taito_provider_secrets_location": "acme",
			"taito_mode":                      "ci",
			"taito_provider_region":           "eu-west-1",
		},
	)
	runner.On("aws", "--region", "eu-west-1", "--profile", "default", "secretsmanager", "get-secret-value", "--secret-id", "/acme/devops/app.token").
		Returns(`{"SecretString": "shared"}`)
	runner.On("aws").Fails(254, "ResourceNotFoundException")

	if value, err := step.secretStore("aws-secrets").
		read("dev", "app.token", ""); err != nil ||
		value != "shared" {
		t.Fatalf("value = %q, %v, %q", value, err, runner.Lines())
	}
}

func TestComposeStoreFiles(t *testing.T) {
	project := t.TempDir()
	step, _, _ := secretStep(
		t,
		map[string]string{"taito_project_path": project, "taito_env": "local"},
	)
	store := step.secretStore("docker-compose")

	if err := store.write("ns", "app_db.password", "manual", []byte("secret-value")); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"secrets/local/app-db.password", "secrets/changed/local/app-db.password"} {
		if data, err := os.ReadFile(
			filepath.Join(project, path),
		); err != nil ||
			string(data) != "secret-value" {
			t.Fatalf("%s = %q, %v", path, data, err)
		}
	}

	if value, err := store.read(
		"ns",
		"app-db.password",
		"manual",
	); err != nil ||
		value != "secret-value" {
		t.Fatalf("literal = %q, %v", value, err)
	}

	if value, err := store.read(
		"ns",
		"app-db.password",
		"file",
	); err != nil ||
		value != base64.StdEncoding.EncodeToString([]byte("secret-value")) {
		t.Fatalf("file = %q, %v", value, err)
	}

	if value, err := store.read("ns", "missing.password", "manual"); err != nil || value != "" {
		t.Fatalf("missing = %q, %v", value, err)
	}

	if err := store.delete(
		"ns",
		"app-db.password",
	); err != nil ||
		fileExists(filepath.Join(project, "secrets/local/app-db.password")) {
		t.Fatalf("delete: %v", err)
	}

	if err := store.delete("ns", "app-db.password"); err != nil {
		t.Fatalf("delete again: %v", err)
	}
}

func TestSaveSecretsWritesChangedValues(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "key.json")

	if err := os.WriteFile(file, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	step, output, runner := secretStep(t, map[string]string{
		"taito_namespace":    "acme-dev",
		"taito_secret_names": " app.password app.key unchanged.password other.password shared_x.password",
		"secret_name_0":      "app.password",
		"secret_namespace_0": "acme-dev",
		"secret_method_0":    "manual",
		"secret_value_0":     "long-enough",
		"secret_changed_0":   "true",
		"secret_name_1":      "app.key",
		"secret_namespace_1": "acme-dev",
		"secret_method_1":    "file",
		"secret_value_1":     "secret_file:" + file,
		"secret_changed_1":   "true",
		"secret_name_2":      "unchanged.password",
		"secret_namespace_2": "acme-dev",
		"secret_method_2":    "manual",
		"secret_value_2":     "long-enough",
		"secret_name_3":      "other.password",
		"secret_namespace_3": "common",
		"secret_method_3":    "read/common",
		"secret_changed_3":   "true",
		"secret_value_3":     "x",
		"secret_name_4":      "shared_x.password",
		"secret_namespace_4": "acme-dev",
		"secret_method_4":    "copy/devops",
		"secret_changed_4":   "true",
	})
	runner.On("kubectl", "--context", "acme-dev", "--namespace", "devops", "get", "secret").
		Returns(kubeSecretJSON(map[string]string{"password": "copied-value", "password.METHOD": "random"}))

	if err := step.saveSecrets(step.secretStore("kubectl"), false); err != nil {
		t.Fatal(err)
	}

	var writes []string

	for index, call := range runner.Calls {
		if strings.Join(call.Arguments[5:], " ") == "create --filename=-" {
			writes = append(writes, runner.Inputs[index])
		}
	}

	encoded := base64.StdEncoding.EncodeToString

	if all := strings.Join(
		writes,
		"\n",
	); len(writes) != 3 || !strings.Contains(all, encoded([]byte("long-enough"))) ||
		!strings.Contains(all, encoded([]byte("{}"))) ||
		!strings.Contains(all, `"password":"`+encoded([]byte("copied-value"))) {
		t.Fatalf("writes %q", writes)
	}

	if !strings.Contains(
		output.String(),
		"Secret name 'shared_x.password' contains an underscore",
	) {
		t.Fatalf("output %q", output.String())
	}

	step, output, _ = secretStep(t, map[string]string{
		"taito_secret_names": "short", "secret_name_0": "short", "secret_namespace_0": "dev",
		"secret_method_0": "manual", "secret_value_0": "1234567",
	})

	if err := step.saveSecrets(
		step.secretStore("kubectl"),
		false,
	); !errors.Is(
		err,
		ExitStatus(1),
	) ||
		output.String() != "ERROR: secret dev/short too short or not set\n" {
		t.Fatalf("short: %v, %q", err, output.String())
	}
}

func TestExportSecretsSetsAndSavesValues(t *testing.T) {
	project := t.TempDir()
	secrets := filepath.Join(project, "tmp", "secrets", "dev")

	for name, value := range map[string]string{"app.password": "plain-value", "app.ca": "CERT"} {
		if err := os.MkdirAll(filepath.Join(project, "secrets", "dev"), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(
			filepath.Join(project, "secrets", "dev", name),
			[]byte(value),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}

	step, output, _ := secretStep(t, map[string]string{
		"taito_project_path":    project,
		"taito_env":             "dev",
		"taito_tmp_secrets_dir": secrets,
		"taito_mode":            "ci",
		"taito_secret_names":    "app.password app.ca app.missing",
		"secret_name_0":         "app.password",
		"secret_namespace_0":    "dev",
		"secret_method_0":       "manual",
		"secret_name_1":         "app.ca",
		"secret_namespace_1":    "dev",
		"secret_name_2":         "app.missing",
		"secret_namespace_2":    "dev",
		"secret_method_2":       "manual",
	})

	var errorOutput bytes.Buffer

	step.streams.Stderr = &errorOutput
	set := map[string]string{}

	if err := step.exportSecrets(
		step.secretStore("docker-compose"),
		true,
		"app",
		func(name, value string) { set[name] = value },
	); err != nil {
		t.Fatal(err)
	}

	caFile := filepath.Join(secrets, "app.ca")
	want := map[string]string{
		"secret_value_0": "plain-value", "secret_value_app_password": "plain-value",
		"secret_method_0": "manual", "secret_orig_method_0": "manual",
		"secret_value_1": "secret_file:" + caFile, "secret_value_app_ca": "secret_file:" + caFile,
		"secret_method_1": "file", "secret_orig_method_app_ca": "",
	}

	for name, value := range want {
		if set[name] != value {
			t.Errorf("%s = %q, want %q", name, set[name], value)
		}
	}

	if _, ok := set["secret_value_2"]; ok {
		t.Error("exported a missing value")
	}

	if data, err := os.ReadFile(caFile); err != nil || string(data) != "CERT" {
		t.Fatalf("ca file %q, %v", data, err)
	}

	if !strings.Contains(
		errorOutput.String(),
		"Secret method not set for app.ca. Using 'file' as method.",
	) ||
		!strings.Contains(output.String(), "Saving secret to "+caFile) {
		t.Fatalf("stdout %q stderr %q", output.String(), errorOutput.String())
	}
}

func TestRequiredSecrets(t *testing.T) {
	t.Chdir(t.TempDir())

	base := map[string]string{"taito_command_requires_secrets": "true", "taito_env": "dev"}
	with := func(extra map[string]string) map[string]string {
		env := map[string]string{}

		for _, values := range []map[string]string{base, extra} {
			maps.Copy(env, values)
		}

		return env
	}

	for _, test := range []struct {
		env     map[string]string
		refetch bool
		want    secretRequest
	}{
		{with(map[string]string{"taito_command": "build-release", "taito_secret_names": "a github-buildbot.token"}), false,
			secretRequest{true, true, "version control release", "github-buildbot"}},
		{with(map[string]string{"taito_command": "build-prepare"}), false, secretRequest{true, true, "version control release", "version-control"}},
		{with(map[string]string{"taito_command": "db-connect", "taito_commands_only_chain": "postgres-db/db-connect"}), false,
			secretRequest{true, true, "database access", "db"}},
		{with(map[string]string{"taito_command": "db-proxy", "taito_commands_only_chain": "postgres-db/db-proxy"}), false, secretRequest{}},
		{with(map[string]string{"taito_command": "db-details", "taito_secrets_retrieved": "true"}), false, secretRequest{}},
		{with(map[string]string{"taito_command": "db-details", "taito_secrets_retrieved": "true"}), true, secretRequest{true, true, "database access", "db"}},
		{map[string]string{"taito_command": "db-details"}, false, secretRequest{}},
	} {
		step, _, _ := testStep(t, test.env)

		if got := step.requiredSecrets(test.refetch); got != test.want {
			t.Errorf("%v: %+v, want %+v", test.env, got, test.want)
		}
	}
}

func TestFetchSecretsSetsTheValues(t *testing.T) {
	project := t.TempDir()

	if err := os.MkdirAll(filepath.Join(project, "secrets", "dev"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(project, "secrets", "dev", "app-db.password"),
		[]byte("it's secret"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Chdir(project)
	step, out, _ := secretStep(t, map[string]string{
		"taito_project_path":             project,
		"taito_env":                      "dev",
		"taito_mode":                     "local",
		"taito_command":                  "db-details",
		"taito_command_requires_secrets": "true",
		"taito_tmp_secrets_dir":          filepath.Join(project, "tmp", "secrets", "dev"),
		"taito_quiet":                    "true",
		"taito_secret_names":             "app-db.password",
		"secret_name_0":                  "app-db.password",
		"secret_namespace_0":             "dev",
		"secret_method_0":                "manual",
	})
	values := map[string]string{}

	if err := step.fetchSecrets(
		"docker-compose",
		false,
		false,
		func(name, value string) { values[name] = value },
	); err != nil {
		t.Fatal(err)
	}

	if values["secret_value_app_db_password"] != "it's secret" ||
		values["taito_secrets_retrieved"] != "true" ||
		!strings.Contains(out.String(), "Getting secrets from ./secrets/dev for database access") {
		t.Fatalf("values %q, output %q", values, out.String())
	}
}

func TestComposeHookRemovesCopiesAfterTheCommand(t *testing.T) {
	project := t.TempDir()

	for _, directory := range []string{"secrets/dev", "secrets/changed/dev"} {
		if err := os.MkdirAll(filepath.Join(project, directory), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	step, _, _ := secretStep(
		t,
		map[string]string{
			"taito_project_path": project,
			"taito_env":          "dev",
			"taito_mode":         "local",
			"taito_command":      "status",
		},
		"arg",
	)

	var nextArgs []string

	step.next = func(args []string) error {
		nextArgs = args

		if !fileExists(filepath.Join(project, "secrets/dev")) {
			t.Error("removed the secrets before the command")
		}

		return nil
	}

	if err := step.composeSecretsHook(); !errors.Is(err, errStopChain) || len(nextArgs) != 1 {
		t.Fatalf("hook: %v, %q", err, nextArgs)
	}

	if fileExists(filepath.Join(project, "secrets/dev")) ||
		fileExists(filepath.Join(project, "secrets/changed/dev")) {
		t.Fatal("kept the secret copies")
	}
}

func TestExportStepUsesUpItsArguments(t *testing.T) {
	project := t.TempDir()
	step, output, _ := secretStep(t, map[string]string{
		"taito_project_path":    project,
		"taito_env":             "dev",
		"taito_tmp_secrets_dir": filepath.Join(project, "tmp"),
	}, "db", "api")
	called := false
	step.next = func(args []string) error {
		called = len(args) == 0
		return nil
	}

	if err := exportSecretsStep(
		"docker-compose",
		0,
	)(
		step,
	); !errors.Is(err, errStopChain) ||
		!called {
		t.Fatalf("export: %v, %v", err, called)
	}

	if output.String() != "Exporting secrets to "+filepath.Join(project, "tmp")+"\ndb\napi\n" {
		t.Fatalf("output %q", output.String())
	}
}

func TestSecretStepsFollowTheConfiguration(t *testing.T) {
	step, _, _ := secretStep(
		t,
		map[string]string{
			"taito_provider_secrets_location": "acme",
			"taito_provider_secrets_mode":     "backup",
		},
	)

	if deleteStep(
		"gcp-secrets",
		"gcp",
		60,
		"Delete ${taito_namespace}",
		secretsLocated|secretsPrimary,
	).Applies(step) {
		t.Fatal("deletes from a backup store")
	}

	step, _, _ = secretStep(t, nil)

	if saveStep("gcp-secrets", "gcp", 30, "Save", secretsLocated).Applies(step) {
		t.Fatal("saves without a location")
	}

	if !saveStep("docker-compose", "docker-compose", 28, "Save", 0).Applies(step) {
		t.Fatal("skips an unconditional step")
	}

	step, _, runner := secretStep(t, map[string]string{"taito_secret_names": "a"})
	runner.On("/bin/bash").Fails(1, "")

	if err := deleteSecretsStep(
		"docker-compose",
		"Delete ${taito_namespace}",
		0,
	)(
		step,
	); !errors.Is(
		err,
		ExitStatus(1),
	) {
		t.Fatalf("missing namespace: %v", err)
	}

	step, _, runner = secretStep(
		t,
		map[string]string{"taito_namespace": "dev", "taito_secret_names": "a"},
	)
	runner.On("/bin/bash").Fails(1, "")

	if err := deleteSecretsStep(
		"docker-compose",
		"Delete ${taito_namespace}",
		0,
	)(
		step,
	); err != nil ||
		len(runner.Calls) != 1 ||
		runner.Calls[0].Arguments[4] != "Delete dev" {
		t.Fatalf("declined: %v, %q", err, runner.Lines())
	}
}

func TestShowSecretsPrintsOrSavesValues(t *testing.T) {
	project := t.TempDir()

	if err := os.MkdirAll(filepath.Join(project, "secrets", "local"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(project, "secrets", "local", "app.password"),
		[]byte("local-secret"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Chdir(project)

	if err := os.WriteFile(
		"docker-compose.yaml",
		[]byte("services:\n  DB_PASSWORD: x\n  image: y\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"taito_project_path":    project,
		"taito_env":             "local",
		"taito_secret_names":    "app.password",
		"taito_tmp_secrets_dir": filepath.Join(project, "tmp", "secrets", "local"),
		"secret_name_0":         "app.password",
		"secret_namespace_0":    "local",
		"secret_method_0":       "manual",
	}
	step, output, _ := secretStep(t, env)

	if err := showSecretsStep("docker-compose", 0)(step); err != nil {
		t.Fatal(err)
	}

	if want := "Secrets in docker-compose.yaml:\n  DB_PASSWORD: x\n\nSecret app.password:\nlocal-secret\n\n"; output.String() != want {
		t.Fatalf("output %q", output.String())
	}

	step, output, _ = secretStep(t, env, "--save-as-taito-secrets")

	if err := showSecretsStep("docker-compose", 0)(step); err != nil || output.Len() != 0 {
		t.Fatalf("save: %v, %q", err, output.String())
	}

	data, err := os.ReadFile(filepath.Join(project, "tmp", "secrets", "taito-secrets"))

	if err != nil || string(data) != "export secret_value_0='local-secret';\n" {
		t.Fatalf("saved %q, %v", data, err)
	}
}
