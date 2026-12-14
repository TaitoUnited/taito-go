package plugins

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// fixture is the manifest of the fixture plugin of the end-to-end tests.
var fixture = filepath.Join(
	"..",
	"..",
	"test",
	"testdata",
	"plugins",
	"fixture",
	extension.ManifestName,
)

func loadFixture(t *testing.T) []Plugin {
	t.Helper()

	plugins, err := Load(project.Effective{Plugins: []project.Plugin{
		{Name: "fixture", Manifest: fixture, Settings: map[string]any{"channel": "#ops"}},
	}})

	if err != nil || len(plugins) != 1 {
		t.Fatalf("Load = %v, %v", plugins, err)
	}

	return plugins
}

func names(items []Item) []string {
	var out []string

	for _, item := range items {
		out = append(out, item.Name)
	}

	return out
}

func TestHooksStepsAndCommands(t *testing.T) {
	plugins := loadFixture(t)

	before, after, services := Hooks(plugins, "deploy", "dev")

	if !slices.Equal(names(before), []string{"hook.hook"}) ||
		!slices.Equal(names(after), []string{"hook.hook"}) ||
		services != nil {
		t.Errorf("deploy hooks: %v, %v, %v", names(before), names(after), names(services))
	}

	// Hooks name Go commands strictly: env apply is the 1.x name.
	if before, after, _ := Hooks(
		plugins,
		"environment apply",
		"dev",
	); before != nil ||
		after != nil {
		t.Errorf("environment apply hooks: %v, %v", names(before), names(after))
	}

	steps := Steps(plugins, "deploy", "dev")

	if !slices.Equal(names(steps), []string{"fixture.notify", "fixture.last"}) ||
		steps[0].After != "task.build" {
		t.Errorf("deploy steps: %+v", steps)
	}

	if steps := Steps(plugins, "environment apply", "dev"); steps != nil {
		t.Errorf("environment apply steps: %v", names(steps))
	}

	item, size, found := Command(plugins, []string{"fixture", "hello", "world"})

	if !found || size != 2 || item.Name != "fixture hello" || item.Kind != KindCommand {
		t.Errorf("Command = %+v, %d, %v", item, size, found)
	}

	if _, _, found := Command(plugins, []string{"fixture"}); found {
		t.Error("a prefix of a command is no command")
	}

	if _, err := Commands(
		append(plugins, plugins...),
	); err == nil ||
		!strings.Contains(err.Error(), `command "fixture hello" is already declared`) {
		t.Errorf("Commands of two plugins with the same command: %v", err)
	}
}

func TestPlace(t *testing.T) {
	plugin := Plugin{Manifest: &extension.Manifest{Name: "acme"}}
	step := func(name, after, before string) Item {
		return Item{Plugin: plugin, Kind: KindStep, Name: name, After: after, Before: before}
	}
	workflow := []string{"terraform.infra", "helm.app", "helm.worker", "task.smoke"}

	entries, skipped := Place(workflow, []Item{
		step("last", "", ""),
		step("pre", "", "helm"),
		step("post", "helm", ""),
		step("post2", "helm", ""),
		step("chained", "acme/post", ""),
		step("smoke", "task.smoke", ""),
		step("nowhere", "compose", ""),
	})

	var got []string

	for _, entry := range entries {
		if entry.Plugin() {
			got = append(got, "+"+entry.Item.Name)
		} else {
			got = append(got, workflow[entry.Step])
		}
	}

	want := []string{
		"terraform.infra", "+pre", "helm.app", "helm.worker", "+post", "+post2", "+chained",
		"task.smoke", "+smoke", "+last",
	}

	if !slices.Equal(got, want) {
		t.Errorf("Place:\n got %v\nwant %v", got, want)
	}

	if !slices.Equal(names(skipped), []string{"nowhere"}) {
		t.Errorf("skipped %v", names(skipped))
	}
}

func TestInvocation(t *testing.T) {
	plugins := loadFixture(t)
	config := project.Effective{
		Environment: "dev", Directory: "/project",
		Secrets: map[string]project.Secret{"api.key": {}, "other": {}},
		Databases: map[string]project.Database{"main": {
			Dialect: "postgres", Host: "database", Port: 5432, Name: "app", User: "app",
			Proxy: &project.DatabaseProxy{Local: &project.LocalProxy{Port: 6000}},
		}},
	}
	session := &Session{Config: config, Command: "deploy", Args: []string{"app"}}
	step := Steps(plugins, "deploy", "dev")[0]

	invocation, err := session.Invocation(step, map[string]string{"api.key": "s3cret"})

	if err != nil {
		t.Fatal(err)
	}

	command := invocation.Command

	if command.Directory != "/project" || !strings.HasSuffix(command.Arguments[0], "bin/step") ||
		command.Arguments[len(command.Arguments)-1] != "app" {
		t.Errorf("command %+v", command)
	}

	if !slices.Equal(command.Secrets, []string{"API_KEY=s3cret"}) ||
		slices.ContainsFunc(
			command.Arguments,
			func(arg string) bool { return strings.Contains(arg, "s3cret") },
		) {
		t.Errorf("secrets %v, arguments %v", command.Secrets, command.Arguments)
	}

	context := invocation.Context

	if context.Command != "deploy" || context.Step != "fixture.notify" ||
		context.Settings["channel"] != "#ops" ||
		context.Environment != "dev" {
		t.Errorf("context %+v", context)
	}

	want := []ext.Secret{{Name: "api.key", Variable: "API_KEY"}, {Name: "other"}}

	if !slices.Equal(context.Secrets, want) {
		t.Errorf("secrets %+v", context.Secrets)
	}

	// Steps reach the database where the Go database commands do: at the
	// local proxy, not inside the Compose network.
	if len(context.Databases) != 1 || context.Databases[0].Host != project.LocalAddress ||
		context.Databases[0].Port != "6000" {
		t.Errorf("databases %+v", context.Databases)
	}

	// A secret that taito.yaml does not declare fails before anything runs.
	delete(session.Config.Secrets, "api.key")

	if _, err := session.Prepare(
		context0(),
		step,
	); err == nil ||
		!strings.Contains(err.Error(), "api.key") {
		t.Errorf("undeclared secret: %v", err)
	}
}

func context0() context.Context { return context.Background() }

func TestLegacyVariables(t *testing.T) {
	session := &Session{
		Config: project.Effective{
			Environment: "dev",
			Directory:   "/project",
			Legacy: &project.LegacyConfig{
				Project:     "demo",
				Environment: "development",
				Variables:   map[string]string{"taito_zone": "z"},
			},
		},
		Command: "environment apply", CI: true,
	}
	variables := session.legacyVariables(&extension.Manifest{Directory: "/plugin"})

	for _, want := range []string{
		"taito_command=environment-apply", "taito_env=development", "taito_target_env=dev", "taito_mode=ci",
		"taito_plugin_path=/plugin", "taito_project=demo", "taito_project_path=/project", "taito_zone=z",
	} {
		if !slices.Contains(variables, want) {
			t.Errorf("no %s in %v", want, variables)
		}
	}
}

func TestApply(t *testing.T) {
	plugin := loadFixture(t)[0]
	item := Item{Plugin: plugin, Kind: KindHook, Name: "hook.hook"}
	stored := map[string]string{}
	session := &Session{
		Config: project.Effective{Secrets: map[string]project.Secret{"api.key": {}}},
		WriteSecret: func(_ context.Context, name string, value []byte) error {
			stored[name] = string(value)
			return nil
		},
	}

	err := session.apply(context0(), item, []ext.Output{
		{Type: ext.OutputValue, Name: "url", Value: "https://x"},
		{Type: ext.OutputSecret, Name: "api.key", Value: "v"},
	})

	if err != nil || stored["api.key"] != "v" || session.values["fixture.url"] != "https://x" {
		t.Errorf("apply = %v, %v, %v", err, stored, session.values)
	}

	if err := session.apply(
		context0(),
		item,
		[]ext.Output{{Type: ext.OutputSecret, Name: "nope", Value: "v"}},
	); err == nil {
		t.Error("a secret that taito.yaml does not declare must fail")
	}

	if err := session.apply(
		context0(),
		item,
		[]ext.Output{{Type: ext.OutputStop}},
	); !errors.Is(
		err,
		ErrStop,
	) {
		t.Errorf("stop: %v", err)
	}
}

func TestRunReportsAFailingHook(t *testing.T) {
	plugin := loadFixture(t)[0]
	runner := &processtest.Runner{}
	runner.On(filepath.Join(plugin.Manifest.Directory, "bin", "hook")).Fails(3, "")

	session := &Session{
		Config:  project.Effective{Directory: t.TempDir()},
		Command: "deploy",
		Runner:  runner,
	}
	before, _, _ := Hooks([]Plugin{plugin}, "deploy", "dev")

	err := session.RunAll(context0(), append(before, before...))

	if err == nil || !strings.Contains(err.Error(), "plugin fixture hook.hook") ||
		len(runner.Calls) != 1 {
		t.Errorf("RunAll = %v, calls %v", err, runner.Lines())
	}
}

func TestPlanCommandShowsNoSecret(t *testing.T) {
	plugins := loadFixture(t)
	session := &Session{
		Config: project.Effective{
			Directory: "/project",
			Secrets:   map[string]project.Secret{"api.key": {}},
		},
		Command: "deploy",
		ReadSecret: func(context.Context, string) (string, error) {
			t.Fatal("a plan reads no secret")
			return "", nil
		},
	}

	command, err := session.PlanCommand(Steps(plugins, "deploy", "dev")[0])

	if err != nil || !slices.Equal(command.Secrets, []string{"API_KEY="}) {
		t.Errorf("PlanCommand = %+v, %v", command, err)
	}
}
