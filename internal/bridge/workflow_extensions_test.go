package bridge

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// writeExtension creates an extension with a version 2 plugin "acme" whose
// executables are shell scripts.
func writeExtension(t *testing.T, manifest string, scripts map[string]string) string {
	t.Helper()
	root := t.TempDir()
	plugin := filepath.Join(root, "acme")

	if err := os.MkdirAll(plugin, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(plugin, "taito-plugin.yaml"),
		[]byte(manifest),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	for name, body := range scripts {
		if err := os.WriteFile(
			filepath.Join(plugin, name),
			[]byte("#!/bin/sh\n"+body),
			0o755,
		); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

const acmeManifest = `version: 2
name: acme
commands:
  vault login:
    description: Log in to the vault
    run: [./login]
steps:
  - workflow: secret show
    name: vault.show
    after: secrets.show
    run: [./show]
  - workflow: secret show
    name: vault.first
    before: kubectl/secrets.show
    run: [./first]
  - workflow: secret show
    run: [./last]
    when: {environments: [prod]}
hooks:
  - run: [./audit]
  - commands: [secret show]
    phase: after
    run: [./done]
`

func TestExtensionStepsArePlacedByAnchor(t *testing.T) {
	root := writeExtension(t, acmeManifest, nil)
	plan, err := discoverChain(
		"secret-show",
		"dev",
		[]string{"kubectl", "acme"},
		[]string{root, filepath.Join(t.TempDir(), "plugins")},
		nil,
	)

	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for _, entry := range plan.entries {
		names = append(names, entry.Phase.String()+" "+entry.Plugin+"/"+entry.Step.Name)
	}

	want := []string{
		"before acme/hook.audit",
		"before kubectl/kubernetes.reset",
		"before kubectl/namespace.ensure",
		"before kubectl/secrets.fetch",
		"before kubectl/db.proxy.start",
		"main acme/vault.first",
		"main kubectl/secrets.show",
		"main acme/vault.show",
		"main acme/last",
		"after kubectl/proxy-credentials.delete",
		"after acme/hook.done",
	}

	if !slices.Equal(names, want) {
		t.Fatalf("workflow\n%s\nwant\n%s", strings.Join(names, "\n"), strings.Join(want, "\n"))
	}

	manifest := filepath.Join(root, "acme", "taito-plugin.yaml")

	if plan.command[0] != "ext:"+manifest+"#steps/1" {
		t.Fatalf("reference %s", plan.command[0])
	}

	// The child process of a Bash handler resolves the references.
	resolved, err := resolveChain(
		"secret-show",
		slices.Concat(plan.before, plan.command, plan.after),
	)

	if err != nil {
		t.Fatal(err)
	}

	for index, entry := range resolved {
		if entry.Ref() != plan.entries[index].Ref() ||
			entry.Step.Name != plan.entries[index].Step.Name {
			t.Fatalf("resolved %s as %s", plan.entries[index].Ref(), entry.Ref())
		}
	}

	// Commands of extensions are workflows of their own.
	plan, err = discoverChain(
		"vault-login",
		"dev",
		[]string{"acme"},
		[]string{root, filepath.Join(t.TempDir(), "plugins")},
		nil,
	)

	if err != nil {
		t.Fatal(err)
	}

	if len(plan.command) != 1 || !strings.HasSuffix(plan.command[0], "#command") {
		t.Fatalf("command %q", plan.command)
	}
}

func TestExtensionAnchorErrors(t *testing.T) {
	root := writeExtension(
		t,
		"version: 2\nname: acme\nsteps:\n  - workflow: secret show\n    after: nothing\n    run: [./x]\n",
		nil,
	)
	_, err := discoverChain(
		"secret-show",
		"dev",
		[]string{"kubectl", "acme"},
		[]string{root, filepath.Join(t.TempDir(), "plugins")},
		nil,
	)

	if err == nil || !strings.Contains(err.Error(), `no step "nothing"`) {
		t.Fatalf("error %v", err)
	}

	// A migrated step falls back to its former number.
	root = writeExtension(
		t,
		"version: 2\nname: acme\nsteps:\n  - workflow: secret show\n    after: terraform/secret-show-10\n    order: 40\n    run: [./x]\n"+
			"hooks:\n  - order: 55\n    run: [./h]\n",
		nil,
	)
	plan, err := discoverChain(
		"secret-show",
		"dev",
		[]string{"kubectl", "acme", "run"},
		[]string{root, filepath.Join(t.TempDir(), "plugins")},
		nil,
	)

	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for _, entry := range plan.entries {
		names = append(names, entry.Plugin+"/"+entry.Step.Name)
	}

	want := []string{
		"kubectl/kubernetes.reset",
		"kubectl/namespace.ensure",
		"kubectl/secrets.fetch",
		"kubectl/db.proxy.start",
		"run/secrets.script",
		"acme/hook.h",
		"run/commands.before",
		"acme/x",
		"kubectl/secrets.show",
		"kubectl/proxy-credentials.delete",
		"run/commands.after",
	}

	if !slices.Equal(names, want) {
		t.Fatalf("workflow %q, want %q", names, want)
	}

	root = writeExtension(
		t,
		"version: 2\nname: acme\ncommands:\n  secret show:\n    run: [./x]\n",
		nil,
	)
	_, err = discoverChain(
		"secret-show",
		"dev",
		[]string{"kubectl", "acme"},
		[]string{root, filepath.Join(t.TempDir(), "plugins")},
		nil,
	)

	if err == nil || !strings.Contains(err.Error(), "already implemented") {
		t.Fatalf("error %v", err)
	}

	root = writeExtension(t, "version: 2\nname: acme\nstep: []\n", nil)
	_, err = discoverChain("secret-show", "dev", []string{"acme"}, []string{root, ""}, nil)

	if err == nil || !strings.Contains(err.Error(), "field step not found") {
		t.Fatalf("error %v", err)
	}
}

func TestExtensionStepProtocol(t *testing.T) {
	root := writeExtension(t, `version: 2
name: acme
settings:
  level: {type: string, default: info}
steps:
  - workflow: env apply
    name: first
    run: [./first, fixed]
    secretEnv: [DB_PASSWORD=db.password, API_KEY=api.key, EMPTY=empty.value]
  - workflow: env apply
    name: second
    run: [./second]
`, map[string]string{
		"first": `cat "$TAITO_CONTEXT" > context.json
printf '%s|%s|%s|%s|%s\n' "$1" "$2" "$DB_PASSWORD" "${API_KEY-unset}" "${EMPTY-unset}" > args
echo '{"type":"value","name":"token","value":"t-1"}' >> "$TAITO_OUTPUT"
echo '{"type":"secret","name":"api.key","method":"random","value":"generated"}' >> "$TAITO_OUTPUT"
`,
		"second": `cat "$TAITO_CONTEXT" > second.json
echo '{"type":"stop"}' >> "$TAITO_OUTPUT"
`,
	})
	project := t.TempDir()
	t.Chdir(project)

	plan, err := discoverChain("env-apply", "dev", []string{"acme"}, []string{root, ""}, nil)

	if err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"taito_command":      "env-apply",
		"taito_env":          "dev",
		"taito_project":      "demo",
		"taito_quiet":        "true",
		"taito_project_path": project,
		"taito_secret_names": "db.password api.key empty.value",
		"secret_value_0":     "s3cret",
		"secret_value_2":     "",
		"taito_mode":         "ci",
		"taito_version":      "1",
		"taito_databases":    "database",
		"db_database_type":   "pg",
		"db_database_name":   "demo",
		"db_database_host":   "127.0.0.1",
		"db_database_port":   "5001",
	}

	var out bytes.Buffer

	executor := chainExecutor(
		t.Context(),
		process.Exec{},
		process.IO{Stdout: &out, Stderr: &out},
		lookupIn(env),
	)
	// A third step would fail: the second one stops the workflow.
	entries := append(slices.Clone(plan.entries), externalEntry("/nonexistent/acme/env-apply-99"))

	if err := executor.Run(t.Context(), entries, []string{"--flag"}); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	args, err := os.ReadFile(filepath.Join(project, "args"))

	if err != nil || string(args) != "fixed|--flag|s3cret|unset|\n" {
		t.Fatalf("args %q, %v", args, err)
	}

	var context struct {
		Protocol    int               `json:"protocol"`
		Command     string            `json:"command"`
		Step        string            `json:"step"`
		Args        []string          `json:"args"`
		Environment string            `json:"environment"`
		Options     map[string]bool   `json:"options"`
		Values      map[string]string `json:"values"`
		Secrets     []ext.Secret      `json:"secrets"`
		Databases   []ext.Database    `json:"databases"`
		Settings    map[string]any    `json:"settings"`
	}

	data, _ := os.ReadFile(filepath.Join(project, "context.json"))

	if err := json.Unmarshal(data, &context); err != nil {
		t.Fatal(err)
	}

	// An extension of taito_plugins gets the defaults of its settings.
	if context.Protocol != 1 || context.Command != "env-apply" || context.Step != "first" ||
		!slices.Equal(
			context.Args,
			[]string{"--flag"},
		) || context.Environment != "dev" || !context.Options["ci"] ||
		context.Settings["level"] != "info" {
		t.Fatalf("context %s", data)
	}

	// Secret names and variables reach the step, values only through
	// secretEnv, and only for the secrets that the command fetched.
	wantDatabase := ext.Database{
		Target:                "database",
		Type:                  "pg",
		Name:                  "demo",
		Host:                  "127.0.0.1",
		Port:                  "5001",
		User:                  "demo_app",
		PasswordSecret:        "demo-db-app.password",
		ManagerUser:           "demo",
		ManagerPasswordSecret: "demo-db-mgr.password",
	}
	wantSecrets := []ext.Secret{
		{Name: "db.password", Variable: "DB_PASSWORD"},
		{Name: "api.key", Variable: "API_KEY"},
		{Name: "empty.value", Variable: "EMPTY"},
	}

	if !slices.Equal(context.Secrets, wantSecrets) ||
		!slices.Equal(
			context.Databases,
			[]ext.Database{wantDatabase},
		) || strings.Contains(string(data), "s3cret") {
		t.Fatalf("context %s", data)
	}

	data, _ = os.ReadFile(filepath.Join(project, "second.json"))

	if err := json.Unmarshal(data, &context); err != nil || context.Values["acme.token"] != "t-1" {
		t.Fatalf("second context %s, %v", data, err)
	}
}

func TestExtensionOutputsUpdateSecrets(t *testing.T) {
	state := newChainState()
	env := map[string]string{"taito_secret_names": "db.password api.key"}
	step := nativeStep{state: state, getenv: func(name string) string {
		if value, ok := state.lookup(name); ok {
			return value
		}

		return env[name]
	}}
	root := writeExtension(t, "version: 2\nname: acme\n", nil)
	manifest, err := readManifest(filepath.Join(root, "acme", "taito-plugin.yaml"))

	if err != nil {
		t.Fatal(err)
	}

	if err := step.applyOutputs(manifest, nil); err != nil {
		t.Fatal(err)
	}

	if err := step.runExtensionOutputs(
		manifest,
		`{"type":"secret","name":"api.key","value":"v"}`,
	); err != nil {
		t.Fatal(err)
	}

	if value, _ := state.lookup("secret_value_1"); value != "v" {
		t.Fatalf("secret_value_1 %q", value)
	}

	if changed, _ := state.lookup("secret_changed_1"); changed != "true" {
		t.Fatalf("secret_changed_1 %q", changed)
	}

	if err := step.runExtensionOutputs(
		manifest,
		`{"type":"secret","name":"other","value":"v"}`,
	); err == nil {
		t.Fatal("accepted an undeclared secret")
	}
}

func (step nativeStep) runExtensionOutputs(manifest *extension.Manifest, lines string) error {
	outputs, err := ext.ParseOutputs(strings.NewReader(lines))

	if err != nil {
		return err
	}

	return step.applyOutputs(manifest, outputs)
}

func TestExtensionSecretStore(t *testing.T) {
	root := writeExtension(
		t,
		"version: 2\nname: acme\nproviders:\n  secretStore:\n    vault: [./vault]\n",
		map[string]string{
			"vault": `cat > /dev/null; echo '{"value":"from-vault","found":true}'`,
		},
	)
	builtin := filepath.Join(t.TempDir(), "plugins")
	plan, err := discoverChain(
		"secret-show",
		"dev",
		[]string{"kubectl", "acme"},
		[]string{root, builtin},
		nil,
	)

	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for _, entry := range plan.entries {
		names = append(names, entry.Phase.String()+" "+entry.Plugin+"/"+entry.Step.Name)
	}

	want := []string{
		"before kubectl/kubernetes.reset",
		"before kubectl/namespace.ensure",
		"before kubectl/secrets.fetch",
		"before kubectl/db.proxy.start",
		"before acme/secrets.fetch",
		"main kubectl/secrets.show",
		"main acme/secrets.show",
		"after kubectl/proxy-credentials.delete",
	}

	if !slices.Equal(names, want) {
		t.Fatalf("workflow %q, want %q", names, want)
	}

	resolved, err := resolveChain("secret-show", slices.Concat(plan.before, plan.command))

	if err != nil || len(resolved) != 7 ||
		resolved[6].Step.Description != "Show the secret values from secret store vault" {
		t.Fatalf("resolved %+v, %v", resolved, err)
	}

	manifest := filepath.Join(root, "acme", "taito-plugin.yaml")
	step := nativeStep{
		ctx:    t.Context(),
		runner: process.Exec{},
		getenv: func(string) string { return "" },
	}
	value, err := step.secretStore("ext:"+manifest+"#providers/secretStore/vault").
		read("ns", "db.password", "manual")

	if err != nil || value != "from-vault" {
		t.Fatalf("read %q, %v", value, err)
	}
}

func TestProjectPluginsJoinWorkflows(t *testing.T) {
	project := t.TempDir()
	// The directory is not the name of the plugin, which labels its steps.
	plugin := filepath.Join(project, "plugins", "acme-plugin")

	if err := os.MkdirAll(plugin, 0o755); err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		filepath.Join(project, "taito.yaml"): `version: 1
plugins:
  - path: plugins/acme-plugin/taito-plugin.yaml
    settings: {region: eu}
    environments: [dev]
environments:
  dev:
    plugins: {acme: {settings: {replicas: 3}}}
  prod: {}
`,
		filepath.Join(plugin, "taito-plugin.yaml"): `version: 2
name: acme
settings:
  region: {type: string, required: true}
  replicas: {type: number, default: 1}
steps:
  - workflow: env apply
    run: [./sync]
hooks:
  - commands: [env apply]
    run: [./audit]
`,
		filepath.Join(plugin, "sync"):  "#!/bin/sh\ncat \"$TAITO_CONTEXT\" > context.json\n",
		filepath.Join(plugin, "audit"): "#!/bin/sh\n",
	} {
		if err := os.WriteFile(name, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Chdir(project)

	plan := func(environment string) chainPlan {
		t.Helper()

		plugins, err := projectPlugins(project, environment)

		if err != nil {
			t.Fatal(err)
		}

		var manifests []string

		for _, plugin := range plugins {
			manifests = append(manifests, plugin.Manifest)
		}

		plan, err := discoverChain("env-apply", environment, nil, []string{""}, manifests)

		if err != nil {
			t.Fatal(err)
		}

		return plan
	}

	if entries := plan("prod").entries; len(entries) != 0 {
		t.Fatalf("prod workflow has %d steps", len(entries))
	}

	dev := plan("dev")
	var names []string

	for _, entry := range dev.entries {
		names = append(names, entry.Phase.String()+" "+entry.Plugin+"/"+entry.Step.Name)
	}

	want := []string{
		"before acme/hook.audit",
		"main acme/sync",
	}

	if !slices.Equal(names, want) || len(dev.plugins) != 0 {
		t.Fatalf("workflow %q, plugins %q", names, dev.plugins)
	}

	plugins, err := projectPlugins(project, "dev")

	if err != nil {
		t.Fatal(err)
	}

	settings, err := encodeSettings(plugins)

	if err != nil {
		t.Fatal(err)
	}

	// The steps read the settings that the planner resolved, not taito.yaml.
	if err := os.Remove(filepath.Join(project, "taito.yaml")); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"taito_command":      "env-apply",
		"taito_env":          "dev",
		"taito_quiet":        "true",
		"taito_project_path": project,
		settingsVariable:     settings,
	}
	var out bytes.Buffer

	if err := chainExecutor(
		t.Context(),
		process.Exec{},
		process.IO{Stdout: &out, Stderr: &out},
		lookupIn(env),
	).
		Run(t.Context(), dev.entries, nil); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}

	data, _ := os.ReadFile(filepath.Join(project, "context.json"))

	var context ext.Invocation

	if err := json.Unmarshal(
		data,
		&context,
	); err != nil || context.StringSetting("region") != "eu" ||
		context.Settings["replicas"] != 3.0 {
		t.Fatalf("context %s, %v", data, err)
	}
}
