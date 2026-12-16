package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// check parses config and validates every environment, as config validate does.
func check(config string) error {
	file, err := parseConfig([]byte(config))

	if err != nil {
		return err
	}

	return file.Validate()
}

func TestProjectConfigValidation(t *testing.T) {
	tests := map[string]string{
		"":                            "configuration is empty",
		"version: 2":                  "taito.yaml:1:1: set version to 1",
		"version: 1\nunknown: true":   "taito.yaml:2:1: field unknown is not allowed here",
		"version: 1\nversion: 1":      "taito.yaml:2:1: mapping key \"version\" already defined at line 1",
		"version: 1\n---\nversion: 1": "single YAML document",
		"version: 1\nenvironments: {dev: {}}\nenvironments: {prod: {}}":                                         "taito.yaml:3:1: mapping key \"environments\" already defined at line 2",
		"version: 1\ntasks: {x: {command: {a: b}}}":                                                             "field a is not allowed here",
		"version: 1\ntasks: {x: {command: ' '}}":                                                                "task \"x\" needs a command that is not empty",
		"version: 1\ntasks: {x: {command: a, commands: [b]}}":                                                   "sets both command and commands",
		"version: 1\ntasks: {x: {commands: [{task: y}]}}":                                                       "taito.yaml:2:9: runs the unknown task \"y\"",
		"version: 1\ntasks: {x: {deps: [y], command: a}, y: {deps: [x]}}":                                       "runs itself: x → y → x",
		"version: 1\ntasks: {x: {deps: [x], command: a}}":                                                       "deps names the task itself",
		"version: 1\ntasks: {x: {commands: [{parallel: [a], command: b}]}}":                                     "step 1 sets parallel with command, task or for",
		"version: 1\ntasks: {x: {commands: [{parallel: [{}]}]}}":                                                "an entry of parallel needs one of command and task",
		"version: 1\ntasks: {x: {commands: [{command: a, failFast: true}]}}":                                    "failFast, which is for a step with parallel",
		"version: 1\ntasks: {x: {commands: [{command: a, timeout: soon}]}}":                                     "not a time such as 90s or 10m",
		"version: 1\ntasks: {x: {commands: [{command: a, platforms: [bsd]}]}}":                                  "the unknown platform \"bsd\"",
		"version: 1\ntasks: {x: {commands: [{command: a, workingDirectory: ../o}]}}":                            "a workingDirectory relative to the project root",
		"version: 1\ntasks: {x: {commands: [{command: a, colour: red}]}}":                                       "field colour is not allowed here",
		"version: 1\ntasks: {x: {command: a, env: {1A: b}}}":                                                    "an invalid env name \"1A\"",
		"version: 1\ntasks: {x: {command: a, requires: [A, A]}}":                                                "requires lists A more than once",
		"version: 1\ntasks: {x: {command: a, aliases: [y]}, y: {command: b}}":                                   "the alias \"y\" is the name of another task",
		"version: 1\ntasks: {x: {command: a, aliases: [z]}, y: {command: b, aliases: [z]}}":                     "the alias \"z\" is also an alias of task \"x\"",
		"version: 1\ntasks: {x: {command: []}}":                                                                 "taito.yaml:2:9: task \"x\" needs a command",
		"version: 1\ntasks: {x: {command: [echo], workingDirectory: ../outside}}":                               "relative to the project root",
		"version: 1\nenvironments: {ci: {compose: {files: [../outside.yaml]}}}":                                 "taito.yaml:2:31: environment \"ci\": compose.files",
		"version: 1\nenvironments: {ci: {version: 2}}":                                                          "environment \"ci\" cannot set version",
		"version: 1\nenvironments: {ci: {tasks: {x: {nope: 1}}}}":                                               "taito.yaml:2:33: environment \"ci\": field nope is not allowed here",
		"version: 1\nenvironments: {bad name: {}}":                                                              "invalid environment name",
		"version: 1\ncompose: {targets: {app: --flag}}":                                                         "compose.targets entry \"app\"",
		"version: 1\nkubernetes: {context: c, namespace: My_NS}":                                                "taito.yaml:2:26: kubernetes.namespace \"My_NS\" must be a lowercase DNS label",
		"version: 1\nkubernetes: {context: c, namespace: n}\ndeployments: {helm: {app: {name: App, chart: c}}}": "release name that is a lowercase DNS label",
		"version: 1\ntasks: {x: {command: [echo], secretEnv: [TOKEN=value]}}":                                   "invalid secretEnv name",
		"version: 1\ntasks: {x: {command: [echo], secretEnv: [TOKEN, TOKEN]}}":                                  "more than once",
	}

	for config, wantError := range tests {
		t.Run(wantError, func(t *testing.T) {
			err := check(config)

			if err == nil || !strings.Contains(err.Error(), wantError) {
				t.Fatalf("error = %v; want %q", err, wantError)
			}
		})
	}
}

func TestValidationReportsEveryProblem(t *testing.T) {
	err := check(`version: 1
tasks:
  a: {command: []}
  b: {command: [echo], secretRefs: {TOKEN: missing}}
images:
  web: {}
`)

	if err == nil {
		t.Fatal("expected errors")
	}

	lines := strings.Split(err.Error(), "\n")

	for _, want := range []string{
		`taito.yaml:6:3: images entry "web"`,
		`taito.yaml:3:3: task "a" needs a command`,
		`taito.yaml:4:37: task "b" references unknown secret "missing"`,
	} {
		if !slices.ContainsFunc(
			lines,
			func(line string) bool { return strings.HasPrefix(line, want) },
		) {
			t.Errorf("errors lack %q:\n%s", want, err)
		}
	}
}

func TestBrokenEnvironmentOnlyAffectsItself(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
tasks: {lint: {command: [echo]}}
environments:
  dev: {}
  prod: {compose: {files: [/absolute.yaml]}}
`))

	if err != nil {
		t.Fatal(err)
	}

	if _, err := file.Resolve(""); err != nil {
		t.Fatal(err)
	}

	if _, err := file.Resolve("dev"); err != nil {
		t.Fatal(err)
	}

	if _, err := file.Resolve("prod"); err == nil {
		t.Fatal("prod resolved")
	}

	if err := file.Validate(); err == nil || !strings.Contains(err.Error(), `environment "prod"`) {
		t.Fatalf("Validate = %v", err)
	}
}

func TestEnvironmentsDeepMerge(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
tasks:
  build:
    description: compile
    workingDirectory: src
    command: [make, default]
  clean: {command: [make, clean]}
databases:
  main: &db
    dialect: postgres
    host: localhost
    name: app
    user: app
    proxy: {cloudSQL: {project: p, region: r, instance: i}}
compose:
  projectName: demo
  files: [a.yaml, b.yaml]
environments:
  dev:
    tasks:
      build:
        command: [make, fast]
      clean: null
      inspect:
        command: [pwd]
    databases:
      main:
        host: dev-db
        proxy: null
    compose:
      files: [dev.yaml]
`))

	if err != nil {
		t.Fatal(err)
	}

	dev, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	build := dev.Tasks["build"]

	if !slices.Equal(build.Command.Args, []string{"make", "fast"}) ||
		build.Description != "compile" ||
		build.WorkingDirectory != "src" {
		t.Errorf("build = %+v", build)
	}

	if !slices.Equal(build.Sources, []string{"tasks.build", "environments.dev.tasks.build"}) {
		t.Errorf("build sources = %q", build.Sources)
	}

	if _, found := dev.Tasks["clean"]; found {
		t.Error("null did not remove clean")
	}

	if !slices.Equal(dev.Tasks["inspect"].Sources, []string{"environments.dev.tasks.inspect"}) {
		t.Errorf("inspect = %+v", dev.Tasks["inspect"])
	}

	if db := dev.Databases["main"]; db.Host != "dev-db" || db.Name != "app" ||
		db.Dialect != "postgres" ||
		db.Proxy != nil {
		t.Errorf("main = %+v", db)
	}

	if !slices.Equal(dev.Compose.Files, []string{"dev.yaml"}) || dev.Compose.ProjectName != "demo" {
		t.Errorf("compose = %+v", dev.Compose)
	}

	base, err := file.ResolveBase("")

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(base.Tasks["build"].Command.Args, []string{"make", "default"}) ||
		base.Databases["main"].Host != "localhost" ||
		base.Databases["main"].Proxy == nil ||
		len(base.Compose.Files) != 2 {
		t.Fatalf("base changed: %+v", base)
	}

	if _, err := file.Resolve("unknown"); err == nil {
		t.Fatal("expected an error for an unknown environment")
	}
}

// A command without --env runs in local: the base configuration with the
// overrides of environments.local, when it is defined.
func TestResolveWithoutEnvironmentIsLocal(t *testing.T) {
	base := "version: 1\ndatabases:\n  main: {dialect: postgres, host: 127.0.0.1, port: 5001, name: app_dev}\n"

	for name, test := range map[string]struct {
		environments string
		database     string
	}{
		"local defined":     {"environments:\n  dev: {}\n  local:\n    databases:\n      main: {name: app_local}\n", "app_local"},
		"local not defined": {"environments:\n  dev: {}\n", "app_dev"},
		"no environments":   {"", "app_dev"},
	} {
		file, err := parseConfig([]byte(base + test.environments))

		if err != nil {
			t.Fatal(err)
		}

		for _, environment := range []string{"", LocalEnvironment} {
			config, err := file.Resolve(environment)

			if err != nil || config.Environment != LocalEnvironment ||
				config.Databases["main"].Name != test.database {
				t.Errorf(
					"%s, %q: environment %q, database %q, error %v",
					name,
					environment,
					config.Environment,
					config.Databases["main"].Name,
					err,
				)
			}
		}

		if config, err := file.ResolveBase(
			"",
		); err != nil || config.Environment != "" ||
			config.Databases["main"].Name != "app_dev" {
			t.Errorf(
				"%s: base environment %q, database %q, error %v",
				name,
				config.Environment,
				config.Databases["main"].Name,
				err,
			)
		}
	}
}

// Plugins and their tasks limited to local apply without --env, also when
// environments does not define local.
func TestLocalPluginsApplyWithoutEnvironment(t *testing.T) {
	root := writeProject(t, map[string]string{
		"plugin.yaml": "version: 1\nname: dev-tools\ntasks:\n  seed: {command: [echo, seed]}\n",
		ConfigName:    "version: 1\nplugins:\n  - {path: ./plugin.yaml, environments: [local]}\nenvironments: {dev: {}}\n",
	})

	file, err := LoadFrom(root)

	if err != nil {
		t.Fatal(err)
	}

	local, err := file.Resolve("")

	if err != nil || len(local.Plugins) != 1 || local.Tasks["dev-tools.seed"].Command.Empty() {
		t.Fatalf("local plugins %+v, tasks %+v, error %v", local.Plugins, local.Tasks, err)
	}

	if dev, err := file.Resolve("dev"); err != nil || len(dev.Plugins) != 0 {
		t.Fatalf("dev plugins %+v, error %v", dev.Plugins, err)
	}
}

// parseConfig parses taito.yaml with the remote plugins of the cache.
func parseConfig(data []byte) (File, error) {
	return parse(ConfigName, data, LoadOptions{})
}

// parseDraft parses a draft of config migrate, which may have a legacy
// section with the settings of taito-config.sh.
func parseDraft(data []byte) (File, error) {
	return parse(ConfigName, data, LoadOptions{draft: true})
}

// loadDraft reads a draft of config migrate.
func loadDraft(path string) (File, error) {
	return LoadFileWith(path, LoadOptions{draft: true})
}

// checkDraft validates a draft of config migrate.
func checkDraft(config string) error {
	file, err := parseDraft([]byte(config))

	if err != nil {
		return err
	}

	return file.Validate()
}

func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	t.Chdir(root)

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return root
}

func TestDuplicatePluginNamesFail(t *testing.T) {
	manifest := "version: 1\nname: duplicate\ntasks: {show: {command: [pwd]}}\n"
	root := writeProject(t, map[string]string{
		ConfigName: "version: 1\nplugins: [one.yaml, two.yaml]\n",
		"one.yaml": manifest,
		"two.yaml": manifest,
	})

	if _, err := LoadFrom(
		root,
	); err == nil ||
		!strings.Contains(err.Error(), "already registered") {
		t.Fatalf("error = %v; want duplicate plugin error", err)
	}
}

func TestPluginSecretsAreCheckedPerEnvironment(t *testing.T) {
	root := writeProject(t, map[string]string{
		ConfigName: `version: 1
plugins: [plugin.yaml]
kubernetes: {context: c, namespace: n}
secrets: {token: {kubernetes: {name: s, key: k}}}
environments:
  dev: {}
  prod:
    secrets: {token: null}
`,
		"plugin.yaml": "version: 1\nname: p\ntasks: {show: {command: [pwd], secretRefs: {TOKEN: token}}}\n",
	})

	file, err := LoadFrom(root)

	if err != nil {
		t.Fatal(err)
	}

	if _, err := file.Resolve("dev"); err != nil {
		t.Fatal(err)
	}

	_, err = file.Resolve("prod")

	if err == nil || !strings.Contains(err.Error(), `environment "prod": plugin `) ||
		!strings.Contains(err.Error(), `task "p.show" references unknown secret "token"`) {
		t.Fatalf("error = %v", err)
	}
}

func TestLegacySetting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "taito-config.sh")
	config := "taito_extensions=\"./a\"\n# taito_extensions=x\nexport taito_extensions='./ext ~/more' # local\ntaito_global_extensions=\"$HOME/x\"\n"

	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	if value, ok, err := LegacySetting(
		path,
		"taito_extensions",
	); err != nil || !ok ||
		value != "./ext ~/more" {
		t.Fatalf("extensions = %q, %v, %v", value, ok, err)
	}

	if _, ok, _ := LegacySetting(path, "taito_global_extensions"); ok {
		t.Fatal("expanded value reported as literal")
	}

	if _, ok, _ := LegacySetting(path, "taito_plugins"); ok {
		t.Fatal("missing setting found")
	}
}

func TestVersionTwoPluginTasks(t *testing.T) {
	root := writeProject(t, map[string]string{
		ConfigName: "version: 1\nplugins: [plugin.yaml]\n",
		"plugin.yaml": "version: 2\nname: p\ncommands: {vault login: {run: [./login]}}\n" +
			"tasks: {show: {command: [pwd]}}\n",
	})

	if _, err := LoadFrom(root); err != nil {
		t.Fatal(err)
	}

	for manifest, want := range map[string]string{
		"version: 2\nname: p\nsteps: [{workflow: env apply}]\n":        "set run to a command line",
		"version: 2\nname: p\ntasks: {show: {command: [pwd], x: 1}}\n": "field x is not allowed",
		"version: 1\nname: p\ncommands: {a: {run: [./a]}}\n":           "field commands is not allowed",
		"version: 1\nname: p\ntasks: {show: {command: []}}\n":          "plugin.yaml:3:9: task \"show\" needs a command",
		"version: 3\nname: p\n":                                        "plugin.yaml:1:1: set plugin version to 1 or 2",
	} {
		root := writeProject(
			t,
			map[string]string{
				ConfigName:    "version: 1\nplugins: [plugin.yaml]\n",
				"plugin.yaml": manifest,
			},
		)

		if _, err := LoadFrom(root); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want %q", manifest, err, want)
		}
	}
}
