package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/compose"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// storeCalls lists the operations of the fixture store that the runner
// ran, such as "write api.key", with what each read on stdin.
func storeCalls(runner *processtest.Runner) (operations, inputs []string) {
	for index, call := range runner.Calls {
		if strings.HasSuffix(call.Arguments[0], "/bin/store") {
			operations = append(operations, call.Arguments[1])
			inputs = append(inputs, runner.Inputs[index])
		}
	}

	return operations, inputs
}

// TestPluginStoreGeneratesAndRemovesSecrets generates and deletes the
// secrets of a plugin store through the store, with values only on stdin.
func TestPluginStoreGeneratesAndRemovesSecrets(t *testing.T) {
	// local keeps the secret in a file, so that destroy of dev deletes it
	// from the store, which no other environment shares.
	config := strings.Replace(
		pluginConfig,
		"      store: files\n",
		"      store: files\n    generate: {type: string, length: 16}\n",
		1,
	) +
		"  lifecycle:\n    destroy: app\n"
	config = strings.Replace(
		config,
		"environments:\n  dev: {}\n",
		"environments:\n  dev: {}\n  local:\n    secrets:\n      api.key: {plugin: null, file: {path: secrets/api.key}}\n",
		1,
	)

	runner := &processtest.Runner{}
	out := invokePluginsWith(t, runner, config, func(directory string) {
		runner.On(directory+"/plugin/bin/store", "read").Returns(`{"found":false}`)
		runner.On(directory+"/plugin/bin/store", "write").Returns(`{"found":true}`)
	}, "secret", "generate", "--env", "dev", "--all")

	if out.err != nil {
		t.Fatalf("secret generate --all: %v\n%s", out.err, out.stderr)
	}

	operations, inputs := storeCalls(runner)

	if !slices.Contains(operations, "write") {
		t.Fatalf("store operations %v", operations)
	}

	for index, call := range runner.Calls {
		if strings.HasSuffix(call.Arguments[0], "/bin/store") && call.Arguments[1] == "write" {
			if strings.Contains(strings.Join(call.Arguments, " "), "value") {
				t.Errorf("the value is in the arguments: %v", call.Arguments)
			}

			if !strings.Contains(runner.Inputs[index], `"value"`) {
				t.Errorf("write read %q on stdin", inputs)
			}
		}
	}

	runner = &processtest.Runner{}
	out = invokePluginsWith(t, runner, config, func(directory string) {
		runner.On(directory+"/plugin/bin/store", "delete").Returns(`{"found":true}`)
	}, "environment", "destroy", "--env", "dev", "--secrets", "--yes")

	if out.err != nil {
		t.Fatalf("environment destroy --secrets: %v\n%s", out.err, out.stderr)
	}

	if operations, _ := storeCalls(runner); !slices.Contains(operations, "delete") {
		t.Errorf("destroy --secrets ran the store operations %v", operations)
	}
}

// TestBeforeHooksRunAfterTheRefusals runs no hook for a command that its
// checks or its confirmation stop, and the before hook before the first
// program of a command that goes ahead.
func TestBeforeHooksRunAfterTheRefusals(t *testing.T) {
	t.Setenv("TAITO_TEST_PASSWORD", "pw")

	config := strings.Replace(
		pluginConfig,
		"deployments:\n",
		"databases:\n  app:\n    dialect: postgres\n    host: db\n    name: demo\n"+
			"    user: demo\n    passwordEnv: TAITO_TEST_PASSWORD\n    masterUser: postgres\n    masterPasswordEnv: TAITO_TEST_PASSWORD\ndeployments:\n",
		1,
	)
	hooked := func(directory string) {
		manifest := directory + "/plugin/taito-plugin.yaml"
		data, err := os.ReadFile(manifest)

		if err != nil {
			t.Fatal(err)
		}

		changed := strings.ReplaceAll(
			string(data), "commands: [deploy, fixture hello]", "commands: [database drop]")

		if err := os.WriteFile(manifest, []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Without --yes and without a terminal, drop refuses: no hook runs.
	runner := &processtest.Runner{}

	if out := invokePluginsWith(
		t, runner, config, hooked, "database", "drop", "--env", "dev", "app",
	); out.err == nil || len(runner.Calls) > 0 {
		t.Errorf("database drop without --yes: %v, ran %v", out.err, programs(runner))
	}

	runner = &processtest.Runner{}
	out := invokePluginsWith(
		t,
		runner,
		config,
		hooked,
		"database",
		"drop",
		"--env",
		"dev",
		"--yes",
		"app",
	)

	got := programs(runner)

	if out.err != nil || len(got) < 3 || got[0] != "hook before" ||
		got[len(got)-1] != "hook after" {
		t.Errorf("database drop --yes: %v, ran %v\n%s", out.err, got, out.stderr)
	}
}

// TestPluginStepsInADeployToAComposeServer places plugin steps around the
// compose up step of a server: the secrets still go on the stdin of the
// copy, whatever the plugin steps shift.
func TestPluginStepsInADeployToAComposeServer(t *testing.T) {
	directory := pluginProject(t, remoteComposeConfig+"plugins:\n  - plugin/taito-plugin.yaml\n")
	manifest := "version: 2\nname: fixture\nsteps:\n" +
		"  - {workflow: deploy, name: fixture.before, before: compose.up, run: [./bin/step, before]}\n" +
		"  - {workflow: deploy, name: fixture.after, after: compose.up, run: [./bin/step, after]}\n"

	for name, content := range map[string]string{
		"plugin/taito-plugin.yaml":        manifest,
		"secrets/prod/api-key.secret":     apiKeyValue,
		"secrets/prod/db-password.secret": dbPasswordValue,
		"compose.yaml":                    "services: {}\n",
		"compose.prod.yaml":               "services: {}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(directory, name)), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr strings.Builder

	t.Setenv("TAITO_CONTEXT", "")

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}

	if err := run(t.Context(), app, []string{"deploy", "--env", "prod", "app"}); err != nil {
		t.Fatalf("deploy: %v\n%s", err, stderr.String())
	}

	commands, _ := splitChecks(runner)

	var got []string

	for _, call := range commands.Calls {
		got = append(got, filepath.Base(call.Arguments[0])+" "+call.Arguments[1])
	}

	if len(got) != 5 || got[0] != "step before" || !strings.HasPrefix(got[1], "ssh ") ||
		got[4] != "step after" {
		t.Fatalf("ran %q", got)
	}

	if commands.Inputs[1] != string(
		compose.SecretStream([][]byte{[]byte(apiKeyValue), []byte(dbPasswordValue)}),
	) {
		t.Errorf("the copy did not get the secrets on stdin: %v", commands.Inputs)
	}

	if leaksSecret(result{stdout.String(), stderr.String(), nil, commands}) {
		t.Error("a secret value leaked")
	}
}
