package extension

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseManifest(t *testing.T) {
	manifest, err := ParseManifest([]byte(`version: 2
name: acme
commands:
  vault login: {run: [./login], description: Log in}
steps:
  - {workflow: env apply, after: secrets.generate, run: [./sync], secretEnv: [TOKEN=api.token], when: {environments: [dev]}}
  - {workflow: env-apply, order: 40, run: [./second]}
hooks:
  - {commands: [db connect], service: [./tunnel], ready: {port: 15432}}
  - {phase: after, order: 90, run: [./audit]}
providers:
  secretStore:
    vault: [./vault-store]
tasks:
  show: {command: [pwd]}
`))

	if err != nil {
		t.Fatal(err)
	}

	if got := manifest.StepsOf("env-apply"); len(got) != 2 {
		t.Fatalf("steps of env-apply %v", got)
	}

	if got := manifest.HooksOf("db-connect"); len(got) != 2 {
		t.Fatalf("hooks of db-connect %v", got)
	}

	if got := manifest.HooksOf("env-apply"); len(got) != 1 || got[0] != 1 {
		t.Fatalf("hooks of env-apply %v", got)
	}

	if name, _, ok := manifest.CommandOf("vault-login"); !ok || name != "vault login" {
		t.Fatalf("command %q %v", name, ok)
	}

	if !manifest.Steps[0].When.Applies("dev") || manifest.Steps[0].When.Applies("prod") ||
		!manifest.Steps[1].When.Applies("prod") {
		t.Fatal("conditions")
	}

	if manifest.Steps[1].StepName() != "second" {
		t.Fatalf("step name %q", manifest.Steps[1].StepName())
	}

	for text, want := range map[string]string{
		"version: 3\nname: a\n": "version to 1 or 2",
		"version: 2\nname: A\n": "invalid plugin name",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [./a], after: b, before: c}]\n":   "not both",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [./a], order: 100}]\n":            "order between 0 and 99",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [./a], secretEnv: [token]}]\n":    "VARIABLE=SECRET",
		"version: 2\nname: a\nhooks: [{run: [./a], service: [./b]}]\n":                     "run or service, not both",
		"version: 2\nname: a\nhooks: [{run: [./a], ready: {port: 1}}]\n":                   "ready needs a service",
		"version: 2\nname: a\nhooks: [{service: [./a], ready: {port: 0}}]\n":               "port between 1 and 65535",
		"version: 2\nname: a\nhooks: [{run: [./a], phase: during}]\n":                      "phase to before or after",
		"version: 2\nname: a\nhooks: [{service: [./a], secretEnv: [T=token]}]\n":           "no plan, secretEnv or legacyEnvironment",
		"version: 2\nname: a\nhooks: [{service: [./a], legacyEnvironment: true}]\n":        "no plan, secretEnv or legacyEnvironment",
		"version: 2\nname: a\nhooks: [{run: [./a], secretEnv: [token]}]\n":                 "VARIABLE=SECRET",
		"version: 2\nname: a\nproviders: {secretStore: {vault: []}}\n":                     "set the provider command",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [./a], plan: [\"\"]}]\n":          "set plan to a command line",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [../a]}]\n":                       "run \"../a\" is outside the plugin directory",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [./bin/../../a]}]\n":              "is outside the plugin directory",
		"version: 2\nname: a\nsteps: [{workflow: x, run: [./a], plan: [../p]}]\n":          "plan \"../p\" is outside",
		"version: 2\nname: a\nhooks: [{service: [../a]}]\n":                                "service \"../a\" is outside",
		"version: 2\nname: a\nproviders: {secretStore: {vault: [../a]}}\n":                 "the provider \"../a\" is outside",
		"version: 2\nname: a\ncommands: {Vault: {run: [./a]}}\n":                           "lowercase words",
		"version: 2\nname: a\nunknown: 1\n":                                                "field unknown not found",
		"version: 2\nname: a\nsettings: {x: {type: map}}\n":                                "settings.x: set type to string, number, boolean, list",
		"version: 2\nname: a\nsettings: {x: {type: string, required: true, default: y}}\n": "a required setting has no default",
		"version: 2\nname: a\nsettings: {x: {type: number, default: y}}\n":                 "settings.x: default: want a number, got a string",
		"version: 2\nname: a\nsettings: {9x: {type: number}}\n":                            "settings: invalid name",
		"version: 2\nname: a\nsettings: {x: {type: string, nope: 1}}\n":                    "field nope not found",
		"version: 1\nname: a\nsettings: {x: {type: string}}\n":                             "settings need version 2",
		"": "empty",
	} {
		if _, err := ParseManifest(
			[]byte(text),
		); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want %q", text, err, want)
		}
	}
}

func TestValidateReportsEveryHookProblem(t *testing.T) {
	_, err := ParseManifest(
		[]byte(
			"version: 2\nname: a\nhooks: [{run: [./a], order: 100, phase: during, ready: {port: 0}}]\n",
		),
	)

	for _, want := range []string{"order between 0 and 99", "phase to before or after", "ready needs a service", "port between"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
	}
}

func TestSettingDefaults(t *testing.T) {
	manifest, err := ParseManifest(
		[]byte("version: 2\nname: a\nsettings:\n  zones: {type: list, default: [a]}\n" +
			"  port: {type: number, default: 80}\n  token: {type: string, required: true}\n"),
	)

	if err != nil {
		t.Fatal(err)
	}

	defaults := manifest.DefaultSettings()

	if len(defaults) != 2 || defaults["port"] != 80 || len(defaults["zones"].([]string)) != 1 {
		t.Fatalf("defaults %#v", defaults)
	}

	if Suggest("tokn", manifest.SettingNames()) != "token" ||
		Suggest("xyz", manifest.SettingNames()) != "" {
		t.Fatal("suggestions")
	}
}

// An entry with a trailing * matches the environments that start with its
// prefix, but never local.
func TestConditionPatterns(t *testing.T) {
	condition := Condition{Environments: []string{"dev", "pr-*", "lo*"}}

	for name, want := range map[string]bool{"dev": true, "pr-1": true, "pr-": false, "pr": false, "prod": false, "local": false, "lol": true,
		// What the * matches starts with a letter or digit, as in
		// taito.yaml.
		"pr--x": false, "pr-.": false, "pr-..": false, "pr-a.b_c-1": true, "pr-1/x": false} {
		if condition.Applies(name) != want {
			t.Errorf("Applies(%q) = %v", name, !want)
		}
	}

	for _, pattern := range []string{"*", "pr-", "p*r*"} {
		if EnvironmentMatches(pattern, "pr-1") {
			t.Errorf("EnvironmentMatches(%q)", pattern)
		}
	}
}

// TestExecutablesStayInThePluginDirectory applies the rule of plugin task
// commands to the executables of manifests: a relative path with a / is
// relative to the plugin directory and may not leave it.
func TestExecutablesStayInThePluginDirectory(t *testing.T) {
	for executable, outside := range map[string]bool{
		"./bin/x": false, "bin/x": false, "make": false, "/usr/bin/env": false,
		"../x": true, "./../x": true, "bin/../../x": true, "./bin/../../x": true,
	} {
		if OutsidePlugin(executable) != outside {
			t.Errorf("OutsidePlugin(%q) = %v", executable, !outside)
		}
	}

	manifest := &Manifest{Directory: filepath.Join("plugins", "acme")}

	for line, want := range map[string]string{
		"bin/x":        filepath.Join("plugins", "acme", "bin", "x"),
		"./bin/x":      filepath.Join("plugins", "acme", "bin", "x"),
		"make":         "make",
		"/usr/bin/env": "/usr/bin/env",
	} {
		if got := manifest.Resolve([]string{line, "a"}); got[0] != want || got[1] != "a" {
			t.Errorf("Resolve(%q) = %q, want %s", line, got, want)
		}
	}
}
