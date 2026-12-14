package bridge

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// testRuntime returns a runtime writing to a buffer. The runtime changes
// the process environment, so the test's environment is restored afterwards.
func testRuntime(t *testing.T) (*runtime, *bytes.Buffer) {
	t.Helper()

	saved := os.Environ()

	t.Cleanup(func() {
		os.Clearenv()

		for _, entry := range saved {
			name, value, _ := strings.Cut(entry, "=")
			_ = os.Setenv(name, value)
		}
	})

	var stdout bytes.Buffer

	return &runtime{streams: process.IO{Stdout: &stdout, Stderr: &stdout}}, &stdout
}

func TestRuntimeOptionsStopAtTheCommand(t *testing.T) {
	run, _ := testRuntime(t)
	words, err := run.parseOptions(
		[]string{"-q", "-o", "acme", "-z", "--debug", "--unknown", "exec:server", "-q", "-v", "ls"},
	)

	if want := []string{"--unknown", "exec:server", "-q", "-v", "ls"}; !slices.Equal(words, want) {
		t.Fatalf("words = %q, want %q", words, want)
	}

	if err != nil || !run.quiet || !run.skipOverride || !run.debug || !run.verbose ||
		run.continueFlag {
		t.Fatalf("flags = %+v, err = %v", run, err)
	}
}

func TestRuntimeRefusesPlanAfterTheCommand(t *testing.T) {
	for args, want := range map[string]string{
		"env apply:dev --plan":        "taito-go --plan env apply:dev",
		"-v env apply:dev x --plan=1": "taito-go --plan=1 env apply:dev x",
		"env apply:dev -- --plan":     "",
		"-- ls --plan":                "",
		"--plan env apply:dev":        "",
	} {
		run, _ := testRuntime(t)
		_, err := run.parseOptions(strings.Fields(args))

		if want == "" && err != nil ||
			want != "" && (err == nil || !strings.HasSuffix(err.Error(), "\n  "+want)) {
			t.Errorf("%s: %v", args, err)
		}
	}
}

func TestRuntimeExportsSecretNamesAndMethods(t *testing.T) {
	t.Setenv("taito_namespace", "fixture")
	t.Setenv("taito_secrets", " db.password:random manual:token/other cert-file:file")
	run, _ := testRuntime(t)

	if err := run.exportSecrets(); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"secret_name_0": "db.password", "secret_method_0": "random", "secret_namespace_0": "fixture",
		"secret_name_1": "token", "secret_method_1": "manual", "secret_namespace_1": "other",
		"secret_name_2": "cert-file", "secret_method_2": "file",
		"taito_secret_names": " db.password token cert-file",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestRuntimeSecretsSwapASuffixMethod(t *testing.T) {
	t.Setenv("taito_namespace", "fixture")
	t.Setenv("taito_secrets", "random:a-longer-secret-name")
	run, _ := testRuntime(t)

	if err := run.exportSecrets(); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("secret_name_0") != "a-longer-secret-name" ||
		os.Getenv("secret_method_0") != "random" {
		t.Fatalf("got %q with method %q", os.Getenv("secret_name_0"), os.Getenv("secret_method_0"))
	}
}

func TestRuntimeDryRunKeepsOnlyBuiltInDeploymentHandlers(t *testing.T) {
	cli := t.TempDir()
	plugins := filepath.Join(cli, "plugins")
	extension := t.TempDir()

	for _, path := range []string{
		filepath.Join(plugins, "helm", "README.md"),
		filepath.Join(plugins, "basic", "hooks", "pre-05"),
		filepath.Join(extension, "custom", "deployment-deploy-60"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("taito_cli_path", cli)
	t.Setenv("taito_plugins", "helm custom")
	t.Setenv("taito_global_plugins", "")
	t.Setenv("taito_enabled_extensions", extension)
	t.Setenv("taito_target_image", "")

	run, _ := testRuntime(t)
	run.command, run.env, run.params = "deployment-deploy", "dev", []string{"1.2.3", "--dry-run"}

	if err := run.planChain(extension); err != nil {
		t.Fatal(err)
	}

	handler := "go:/helm/release.deploy"

	if got := os.Getenv("TAITO_GO_CALL_CHAIN"); got != handler {
		t.Fatalf("chain = %q, want only %q", got, handler)
	}

	if !slices.Equal(run.params, []string{"--dry-run"}) ||
		os.Getenv("taito_target_image") != "1.2.3" {
		t.Fatalf("params = %q, image = %q", run.params, os.Getenv("taito_target_image"))
	}

	if got := os.Getenv("taito_enabled_plugins"); got != "helm custom basic" {
		t.Fatalf("enabled plugins = %q", got)
	}
}

func TestRuntimeDryRunKeepsTheTerraformStep(t *testing.T) {
	cli := t.TempDir()
	extension := t.TempDir()

	for _, path := range []string{
		filepath.Join(cli, "plugins", "terraform", "README.md"),
		filepath.Join(extension, "project-hooks", "hooks", "pre-50"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("taito_cli_path", cli)
	t.Setenv("taito_plugins", "terraform project-hooks")
	t.Setenv("taito_global_plugins", "")
	t.Setenv("taito_enabled_extensions", extension)

	run, _ := testRuntime(t)
	run.command, run.env, run.params = "deployment-deploy", "dev", []string{"--dry-run"}

	if err := run.planChain(extension); err != nil {
		t.Fatal(err)
	}

	if got := os.Getenv("TAITO_GO_CALL_CHAIN"); got != "go:/terraform/deployment.apply" {
		t.Fatalf("chain = %q", got)
	}

	// A project without a supported deployment plugin cannot preview.
	t.Setenv("taito_plugins", "project-hooks")
	run, output := testRuntime(t)
	run.command, run.env, run.params = "deployment-deploy", "dev", []string{"--dry-run"}

	if err := run.planChain(
		extension,
	); err == nil ||
		!strings.Contains(output.String(), "requires the built-in Terraform or Helm plugin") {
		t.Fatalf("%v, printed %q", err, output)
	}

	run, output = testRuntime(t)
	run.command, run.env, run.params = "deployment-deploy", "dev", []string{
		"tested-commit",
		"--dry-run=false",
	}

	if err := run.planChain(
		extension,
	); err == nil ||
		!strings.Contains(output.String(), "use --dry-run without a value") {
		t.Fatalf("%v, printed %q", err, output)
	}
}

func TestRuntimeChainIncludesHooksInOrder(t *testing.T) {
	cli := t.TempDir()
	plugins := filepath.Join(cli, "plugins")

	for _, path := range []string{"basic/hooks/pre-05", "basic/hooks/post-95", "basic/status-50", "custom/status-40"} {
		path = filepath.Join(plugins, path)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("taito_cli_path", cli)
	t.Setenv("taito_plugins", "custom:-local")
	t.Setenv("taito_global_plugins", "")
	t.Setenv("taito_enabled_extensions", "")

	run, _ := testRuntime(t)
	run.command, run.env = "status", "dev"

	if err := run.planChain(""); err != nil {
		t.Fatal(err)
	}

	// The basic hooks are Go steps, which replace the handler files.
	want := []string{
		"go:/basic/ci.user",
		"go:/basic/ci.secrets",
		"custom/status-40",
		"basic/status-50",
		"go:/basic/command.finish",
	}

	for i := 2; i < 4; i++ {
		want[i] = filepath.Join(plugins, want[i])
	}

	if got := os.Getenv("taito_command_chain"); got != strings.Join(want, " ") {
		t.Fatalf("chain = %q", got)
	}

	if got := os.Getenv("taito_commands_only_chain"); got != strings.Join(want[2:4], " ") {
		t.Fatalf("handlers = %q", got)
	}
}

func TestRuntimeRequirementsFollowTheHandlers(t *testing.T) {
	t.Setenv(
		"taito_commands_only_chain",
		"/plugins/postgres-db/db-connect-50 /plugins/kubectl/db-proxy-50",
	)
	t.Setenv(
		"taito_command_chain",
		"/plugins/postgres-db/db-connect-50 /plugins/kubectl/db-proxy-50",
	)
	t.Setenv("taito_env", "dev")
	t.Setenv("taito_project", "")
	t.Setenv("ci_disable_db_proxy", "true")
	run, _ := testRuntime(t)
	run.command = "db-connect"
	run.exportRequirements("ci")

	for name, want := range map[string]string{
		"taito_command_requires_database":           "true",
		"taito_command_requires_db_proxy":           "false",
		"taito_command_requires_secrets":            "true",
		"taito_command_requires_kubernetes":         "true",
		"taito_command_requires_container_registry": "false",
		"taito_tmp_secrets_dir":                     "/tmp/secrets/zone/dev",
	} {
		if got := os.Getenv(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestRuntimeRejectsUnknownTargets(t *testing.T) {
	t.Setenv("taito_env", "dev")
	t.Setenv("taito_environments", "dev prod")
	t.Setenv("taito_target", "worker")
	t.Setenv("taito_containers", "server")

	for _, name := range []string{"taito_functions", "taito_static_contents", "taito_databases", "taito_buckets", "taito_command_context"} {
		t.Setenv(name, "")
	}

	run, stdout := testRuntime(t)
	run.command, run.quiet = "status", true
	err := run.checkCommand("normal")

	status, ok := err.(ExitStatus) //nolint:errorlint // ExitStatus is returned directly.

	if !ok || status != 1 {
		t.Fatalf("err = %v", err)
	}

	if !strings.Contains(stdout.String(), "ERROR: Unknown target 'worker'") {
		t.Fatalf("output = %q", stdout.String())
	}
}

func TestRuntimeRetiredCommandsExplainTheReplacement(t *testing.T) {
	if !strings.Contains(retiredCommand("workspace-kill"), "taito-go stop") ||
		retiredCommand("status") != "" ||
		!strings.Contains(retiredCommand("project-create"), "templates were retired") ||
		retiredCommand("project-apply") != "" ||
		!strings.Contains(retiredCommand("project-generate"), "README.md links") ||
		!strings.Contains(retiredCommand("curl-server"), "curl was retired") ||
		!strings.Contains(retiredCommand("template-create"), "open conventions") ||
		!strings.Contains(retiredCommand("commit-empty"), "'git commit'") ||
		!strings.Contains(retiredCommand("stage"), "'git add .'") ||
		!strings.Contains(retiredCommand("feat"), "feat branch workflow was retired") ||
		!strings.Contains(retiredCommand("feat-merge"), "git switch") ||
		!strings.Contains(retiredCommand("discard"), "git restore") ||
		!strings.Contains(retiredCommand("util-browser"), "taito-go open") ||
		!strings.Contains(retiredCommand("helm2-convert"), "Helm 2") ||
		!strings.Contains(retiredCommand("helm2-down"), "Helm 2 support was retired") ||
		!strings.Contains(retiredCommand("storage-copy-to"), "gcloud storage") ||
		retiredCommand("storage-mount") != "" {
		t.Fatal("unexpected retired command guidance")
	}
}

func TestReplaceEnvironmentKeepsShellLevel(t *testing.T) {
	testRuntime(t)
	t.Setenv("SHLVL", "2")

	data := "SHLVL=4\x00_=/bin/env\x00taito_project=example\x00multi=line\none\x00BASH_FUNC_taito::x%%=() {  true\n}\x00"

	if err := replaceEnvironment([]byte(data)); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("SHLVL") != "2" || os.Getenv("_") != "" ||
		os.Getenv("taito_project") != "example" ||
		os.Getenv("multi") != "line\none" ||
		os.Getenv("BASH_FUNC_taito::x%%") == "" {
		t.Fatalf("environment = %q", os.Environ())
	}

	if err := replaceEnvironment([]byte("truncated")); err == nil {
		t.Fatal("accepted an unterminated environment")
	}
}

func TestRuntimePlanListsTheWorkflow(t *testing.T) {
	cli := t.TempDir()
	plugins := filepath.Join(cli, "plugins")
	extension := filepath.Join(t.TempDir(), "acme", "secret-show-55")

	for _, path := range []string{filepath.Join(plugins, "kubectl", "secret-show.bats"), extension} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("taito_cli_path", cli)
	t.Setenv("taito_plugins", "kubectl acme gcp-secrets")
	t.Setenv("taito_global_plugins", "")
	t.Setenv("taito_enabled_extensions", filepath.Dir(filepath.Dir(extension)))
	t.Setenv("taito_provider_secrets_location", "acme-project")

	run, out := testRuntime(t)

	if words, err := run.parseOptions(
		[]string{"--plan", "secret-show:dev"},
	); err != nil || !run.plan ||
		len(words) != 1 {
		t.Fatalf("plan %v, words %q", run.plan, words)
	}

	run.command, run.env = "secret-show", "dev"

	if err := run.planChain(filepath.Dir(filepath.Dir(extension))); err != nil {
		t.Fatal(err)
	}

	if err := run.writePlan(); err != nil {
		t.Fatal(err)
	}

	var lines []string

	for _, line := range strings.Split(out.String(), "\n") {
		lines = append(lines, strings.Join(strings.Fields(line), " "))
	}

	directory := filepath.Dir(filepath.Dir(extension))
	want := []string{
		"NOTE: extension " + directory + " uses legacy handler files; convert it with 'taito-go extension migrate " + directory + "'.",
		"Workflow secret-show:",
		"1. main kubectl secrets.show Show the secret values from Kubernetes",
		"2. main acme " + extension + " legacy extension handler",
		"3. main gcp-secrets secrets.show Show the secret values from Google Cloud Platform",
		"4. after basic command.finish Run command aliases and report commands that no plugin implements",
		"",
	}

	if !slices.Equal(lines, want) {
		t.Fatalf("plan:\n%s", out.String())
	}

	// Steps that do not apply are left out: secret-show needs no secrets
	// fetched, and Google Cloud steps need a location.
	out.Reset()
	t.Setenv("taito_provider_secrets_location", "")

	if err := run.writePlan(); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(out.String(), "gcp-secrets") {
		t.Fatalf("plan:\n%s", out.String())
	}

	t.Setenv("taito_command_requires_secrets", "true")
	t.Setenv("taito_commands_only_chain", "/x/postgres-db/db-connect-50")
	t.Setenv("taito_provider_secrets_location", "acme-project")
	t.Setenv("taito_command", "db-connect")
	out.Reset()

	if err := run.writePlan(); err != nil {
		t.Fatal(err)
	}

	if !regexp.MustCompile(`gcp-secrets +secrets\.fetch`).MatchString(out.String()) {
		t.Fatalf("plan:\n%s", out.String())
	}
}

func TestRuntimePlanPassesPluginSettingsOn(t *testing.T) {
	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml": "version: 1\nplugins: [{path: acme/taito-plugin.yaml, settings: {region: eu}, environments: [dev]}]\n" +
			"environments: {dev: {}, prod: {}}\n",
		"acme/taito-plugin.yaml": "version: 2\nname: acme\nsettings: {region: {type: string, required: true}}\n" +
			"steps: [{workflow: status, run: [./status]}]\n",
	} {
		path := filepath.Join(directory, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("taito_cli_path", t.TempDir())
	t.Setenv("taito_plugins", "")
	t.Setenv("taito_global_plugins", "")
	t.Setenv("taito_enabled_extensions", "")
	t.Setenv("taito_project_path", directory)
	t.Setenv(settingsVariable, "")

	run, _ := testRuntime(t)
	manifest := filepath.Join(directory, "acme", "taito-plugin.yaml")

	for environment, want := range map[string]string{
		"dev":  `{"acme":{"manifest":"` + manifest + `","settings":{"region":"eu"}}}`,
		"prod": "{}",
	} {
		run.command, run.env = "status", environment

		if err := run.planChain(""); err != nil {
			t.Fatal(err)
		}

		if got := os.Getenv(settingsVariable); got != want {
			t.Errorf("%s: settings %s, want %s", environment, got, want)
		}
	}
}
