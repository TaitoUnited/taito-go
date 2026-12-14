package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// pluginConfig enables the fixture plugin of test/testdata/plugins, which
// adds a command, before and after hooks of deploy, two deploy steps and
// a secret store.
const pluginConfig = `version: 1
plugins:
  - plugin/taito-plugin.yaml
environments:
  dev: {}
secrets:
  api.key:
    plugin:
      store: files
tasks:
  build:
    command: [echo, build]
  finish:
    command: [echo, finish]
deployments:
  workflows:
    app:
      - task: build
      - task: finish
`

// pluginProject writes config and the fixture plugin into a project.
func pluginProject(t *testing.T, config string) string {
	t.Helper()

	directory := t.TempDir()

	if err := os.CopyFS(
		filepath.Join(directory, "plugin"),
		os.DirFS(filepath.Join("..", "..", "test", "testdata", "plugins", "fixture")),
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	return directory
}

// invokePlugins runs taito in a project with the fixture plugin. The store
// of the plugin answers reads with the value s3cret.
func invokePlugins(t *testing.T, runner *processtest.Runner, config string, args ...string) result {
	t.Helper()

	return invokePluginsWith(t, runner, config, nil, args...)
}

// invokePluginsWith is invokePlugins with a function that sets up the
// runner for the project directory first.
func invokePluginsWith(
	t *testing.T,
	runner *processtest.Runner,
	config string,
	setup func(string),
	args ...string,
) result {
	t.Helper()

	directory := pluginProject(t, config)

	if setup != nil {
		setup(directory)
	}

	runner.On(filepath.Join(directory, "plugin", "bin", "store")).
		Returns(`{"found":true,"value":"s3cret"}`)

	var stdout, stderr bytes.Buffer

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

// programs lists the programs that the runner ran, by base name, with the
// first argument of the hooks.
func programs(runner *processtest.Runner) []string {
	var out []string

	for _, call := range runner.Calls {
		name := filepath.Base(call.Arguments[0])

		switch name {
		case "hook":
			name += " " + call.Arguments[1]
		case "echo":
			name = call.Arguments[1]
		}

		out = append(out, name)
	}

	return out
}

func TestDeployRunsPluginHooksAndSteps(t *testing.T) {
	runner := &processtest.Runner{}
	out := invokePlugins(t, runner, pluginConfig, "deploy", "--env", "dev", "app")

	if out.err != nil {
		t.Fatalf("deploy: %v\n%s", out.err, out.stderr)
	}

	want := []string{"hook before", "build", "store", "step", "finish", "step", "hook after"}

	if got := programs(runner); !slices.Equal(got, want) {
		t.Fatalf("ran %v, want %v", got, want)
	}

	// The step gets the secret in its environment, never in its arguments
	// or in the output.
	step := runner.Calls[3]

	if !slices.Contains(step.Secrets, "API_KEY=s3cret") ||
		strings.Contains(strings.Join(step.Arguments, " ")+out.stdout+out.stderr, "s3cret") {
		t.Errorf("step %+v\nstdout %s\nstderr %s", step, out.stdout, out.stderr)
	}

	// Each executable gets the arguments of the command.
	if hook := runner.Calls[0]; hook.Arguments[len(hook.Arguments)-1] != "app" {
		t.Errorf("hook arguments %v", hook.Arguments)
	}
}

func TestPluginHookFailureStopsTheCommand(t *testing.T) {
	runner := &processtest.Runner{}
	out := invokePluginsWith(t, runner, pluginConfig, func(directory string) {
		runner.On(filepath.Join(directory, "plugin", "bin", "hook"), "before").Fails(3, "")
	}, "deploy", "--env", "dev", "app")

	if out.err == nil || !strings.Contains(out.err.Error(), "plugin fixture hook.hook") {
		t.Fatalf("deploy: %v", out.err)
	}

	if got := programs(runner); !slices.Equal(got, []string{"hook before"}) {
		t.Errorf("ran %v", got)
	}
}

func TestPlanListsPluginItemsAndRunsNothing(t *testing.T) {
	runner := &processtest.Runner{}
	out := invokePluginsWith(t, runner, pluginConfig, func(directory string) {
		runner.On(filepath.Join(directory, "plugin", "bin", "step"), "--describe").
			Returns("Notify the channel")
	}, "deploy", "--env", "dev", "--plan", "app")

	if out.err != nil {
		t.Fatalf("plan: %v\n%s", out.err, out.stderr)
	}

	for _, want := range []string{
		"fixture hook hook.hook, before deploy (step 1)",
		"step fixture.notify, after task.build (step 3)",
		"Notify the channel",
		"step fixture.last (step 5)",
		"hook hook.hook, after deploy (step 6)",
		"API_KEY=***",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	// Only the plan describer of the step ran: no hook, step or secret
	// store.
	for _, call := range runner.Calls {
		if !slices.Contains(call.Arguments, "--describe") {
			t.Errorf("the plan ran %v", call.Arguments)
		}
	}

	runner = &processtest.Runner{}
	out = invokePlugins(
		t,
		runner,
		pluginConfig,
		"deploy",
		"--env",
		"dev",
		"--plan",
		"--output",
		"json",
		"app",
	)

	var plan struct {
		Plugins []struct{ Plugin, Kind, Name, Placement string }
	}

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&plan,
	); err != nil || len(plan.Plugins) != 4 ||
		plan.Plugins[1].Name != "fixture.notify" {
		t.Errorf("json plan %+v: %v\n%s", plan, err, out.stdout)
	}
}

func TestDryRunSkipsPluginHooks(t *testing.T) {
	runner := &processtest.Runner{}
	config := pluginConfig + "  lifecycle:\n    apply: app\n"
	out := invokePluginsWith(t, runner, config, func(directory string) {
		manifest := filepath.Join(directory, "plugin", "taito-plugin.yaml")
		data, err := os.ReadFile(manifest)

		if err != nil {
			t.Fatal(err)
		}

		hooked := strings.ReplaceAll(
			string(data),
			"commands: [deploy, fixture hello]",
			"commands: [environment apply]",
		)

		if err := os.WriteFile(manifest, []byte(hooked), 0o600); err != nil {
			t.Fatal(err)
		}
	}, "environment", "apply", "--env", "dev", "--dry-run", "--yes")

	if out.err != nil {
		t.Fatalf("environment apply --dry-run: %v\n%s", out.err, out.stderr)
	}

	got := programs(runner)

	if slices.Contains(got, "hook before") || slices.Contains(got, "hook after") {
		t.Errorf("a dry run ran the hooks: %v", got)
	}

	if !strings.Contains(out.stderr, "plugin hooks and steps do not run in a dry run") {
		t.Errorf("no note:\n%s", out.stderr)
	}

	// Without --dry-run the hooks run around the command.
	runner = &processtest.Runner{}
	out = invokePluginsWith(t, runner, config, func(directory string) {
		manifest := filepath.Join(directory, "plugin", "taito-plugin.yaml")
		data, _ := os.ReadFile(manifest)
		_ = os.WriteFile(
			manifest,
			[]byte(
				strings.ReplaceAll(
					string(data),
					"commands: [deploy, fixture hello]",
					"commands: [environment apply]",
				),
			),
			0o600,
		)
	}, "environment", "apply", "--env", "dev", "--yes")

	if got := programs(
		runner,
	); out.err != nil || len(got) < 2 || got[0] != "hook before" ||
		got[len(got)-1] != "hook after" {
		t.Errorf("environment apply: %v, ran %v\n%s", out.err, got, out.stderr)
	}
}

func TestPluginCommandRunsWithHooks(t *testing.T) {
	runner := &processtest.Runner{}
	out := invokePlugins(t, runner, pluginConfig, "fixture", "hello", "--env", "dev", "a", "--flag")

	if out.err != nil {
		t.Fatalf("fixture hello: %v\n%s", out.err, out.stderr)
	}

	if got := programs(runner); !slices.Equal(got, []string{"hook before", "hello", "hook after"}) {
		t.Errorf("ran %v", got)
	}

	if args := runner.Calls[1].Arguments; !slices.Equal(args[1:], []string{"a", "--flag"}) {
		t.Errorf("hello arguments %v", args)
	}
}

func TestPluginCommandClashesWithABuiltinCommand(t *testing.T) {
	directory := pluginProject(t, pluginConfig)
	manifest := filepath.Join(directory, "plugin", "taito-plugin.yaml")
	data, err := os.ReadFile(manifest)

	if err != nil {
		t.Fatal(err)
	}

	clashing := strings.Replace(
		string(data),
		"  fixture hello:",
		"  secret sync:\n    run: [./bin/hello]\n  fixture hello:",
		1,
	)

	if err := os.WriteFile(manifest, []byte(clashing), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}
	err = run(context.Background(), app, []string{"config", "validate"})

	if err == nil ||
		!strings.Contains(err.Error(), `command "secret sync": "secret" is a built-in command`) {
		t.Errorf("config validate: %v\n%s", err, stderr.String())
	}
}

func TestConfigValidateWarnsAboutPluginsThatDoNotRun(t *testing.T) {
	directory := pluginProject(t, pluginConfig+"legacy:\n  plugins: [docker-compose, gitlab-ci]\n")
	manifest := filepath.Join(directory, "plugin", "taito-plugin.yaml")
	data, err := os.ReadFile(manifest)

	if err != nil {
		t.Fatal(err)
	}

	changed := strings.Replace(string(data), "after: task.build", "after: helm.app", 1)
	changed = strings.Replace(
		changed,
		"commands: [deploy, fixture hello]\n    run: [./bin/hook, before]",
		"commands: [deplyo]\n    run: [./bin/hook, before]",
		1,
	)

	if err := os.WriteFile(manifest, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}

	if err := run(context.Background(), app, []string{"config", "validate"}); err != nil {
		t.Fatalf("config validate: %v\n%s", err, stderr.String())
	}

	// With a legacy section a hook may name a command of a 1.x extension.
	for _, want := range []string{
		`plugin "gitlab-ci" adds no steps`,
		`steps[0]: "helm.app" matches no step of the workflows that "deploy" runs`,
	} {
		if !strings.Contains(stderr.String(), want) {
			t.Errorf("no %q in:\n%s", want, stderr.String())
		}
	}

	if strings.Contains(stderr.String(), "docker-compose") ||
		strings.Contains(stderr.String(), "deplyo") {
		t.Errorf("unexpected warnings:\n%s", stderr.String())
	}

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(pluginConfig),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	stderr.Reset()

	app = &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}

	if err := run(
		context.Background(),
		app,
		[]string{"config", "validate"},
	); err != nil ||
		!strings.Contains(stderr.String(), `hooks[0]: "deplyo" is not a Go command`) {
		t.Errorf("config validate: %v\n%s", err, stderr.String())
	}
}

func TestConfigValidateChecksPluginSecretStores(t *testing.T) {
	directory := pluginProject(t, strings.Replace(pluginConfig, "store: files", "store: vault", 1))

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: &processtest.Runner{},
		Dir:    directory,
	}
	err := run(context.Background(), app, []string{"config", "validate"})

	if err == nil ||
		!strings.Contains(
			err.Error(),
			`has the secret store "vault"; the stores are fixture/files`,
		) {
		t.Errorf("config validate: %v", err)
	}
}
