package project

import (
	"reflect"
	"strings"
	"testing"
)

const settingsManifest = `version: 2
name: acme
settings:
  region: {type: string, required: true}
  replicas: {type: number, default: 2}
  debug: {type: boolean, default: false}
  zones: {type: list, default: [a]}
hooks:
  - run: [./audit]
`

func TestPluginEntries(t *testing.T) {
	root := writeProject(t, map[string]string{
		ConfigName: `version: 1
plugins:
  - tasks.yaml
  - path: acme.yaml
    settings: {region: eu, zones: [b, c]}
    environments: [dev, prod]
environments:
  dev:
    plugins:
      acme:
        settings: {replicas: 3, debug: true}
  prod:
    plugins:
      acme:
        settings: {zones: null}
  local: {}
`,
		"tasks.yaml": "version: 1\nname: tasks\ntasks: {show: {command: [pwd]}}\n",
		"acme.yaml":  settingsManifest,
	})

	file, err := LoadFrom(root)

	if err != nil {
		t.Fatal(err)
	}

	for environment, want := range map[string][]Plugin{
		"local": {{Name: "tasks", Manifest: root + "/tasks.yaml", Settings: map[string]any{}}},
		"dev": {
			{Name: "tasks", Manifest: root + "/tasks.yaml", Settings: map[string]any{}},
			{Name: "acme", Manifest: root + "/acme.yaml", Settings: map[string]any{
				"region": "eu", "replicas": 3, "debug": true, "zones": []string{"b", "c"}}},
		},
		// A null removes the value of the entry, so the default applies.
		"prod": {
			{Name: "tasks", Manifest: root + "/tasks.yaml", Settings: map[string]any{}},
			{Name: "acme", Manifest: root + "/acme.yaml", Settings: map[string]any{
				"region": "eu", "replicas": 2, "debug": false, "zones": []string{"a"}}},
		},
	} {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(config.Plugins, want) {
			t.Errorf("%s: plugins %#v, want %#v", environment, config.Plugins, want)
		}

		// The tasks of a plugin without environments apply to every one.
		if _, ok := config.Tasks["tasks.show"]; !ok {
			t.Errorf("%s: no plugin task", environment)
		}
	}
}

func TestPluginTasksFollowEnvironments(t *testing.T) {
	config := `version: 1
plugins:
  - {path: acme.yaml, environments: [dev, test]}
environments:
  dev: {}
  test: {}
  prod: {}
`
	root := writeProject(t, map[string]string{
		ConfigName:  config,
		"acme.yaml": "version: 1\nname: acme\ntasks: {seed: {command: [pwd]}}\n",
	})

	file, err := LoadFrom(root)

	if err != nil {
		t.Fatal(err)
	}

	for environment, enabled := range map[string]bool{"": false, "dev": true, "prod": false} {
		resolved, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		_, task := resolved.Tasks["acme.seed"]
		disabled, found := resolved.DisabledTasks["acme.seed"]

		if task != enabled || found == enabled ||
			found &&
				(disabled.Plugin != "acme" || strings.Join(disabled.Environments, ",") != "dev,test") {
			t.Errorf("%q: task %v, disabled %+v", environment, task, disabled)
		}
	}

	// A workflow can only run the task where the plugin applies.
	root = writeProject(t, map[string]string{
		ConfigName: strings.Replace(
			config,
			"environments:\n",
			"deployments:\n  workflows:\n    seed: [{task: acme.seed}]\nenvironments:\n",
			1,
		),
		"acme.yaml": "version: 1\nname: acme\ntasks: {seed: {command: [pwd]}}\n",
	})

	if file, err = LoadFrom(root); err != nil {
		t.Fatal(err)
	}

	err = file.Validate()

	if err == nil || strings.Count(err.Error(), "refers to") != 1 ||
		!strings.Contains(
			err.Error(),
			`step 1 refers to task "acme.seed" of plugin acme, which is not enabled in prod (only in dev, test)`,
		) {
		t.Fatalf("error %v", err)
	}
}

func TestPluginEntryErrors(t *testing.T) {
	for config, want := range map[string]string{
		"version: 1\nplugins: [{path: acme.yaml, nope: 1}]\n":                                                                                                     "taito.yaml:2:29: field nope is not allowed here",
		"version: 1\nplugins: [[acme.yaml]]\n":                                                                                                                    "taito.yaml:2:11: a plugin is a manifest path or a mapping",
		"version: 1\nplugins: [{path: ../acme.yaml}]\n":                                                                                                           "taito.yaml:2:11: plugin path \"../acme.yaml\" must be relative",
		"version: 1\nplugins:\n  - {path: acme.yaml, environments: [dew]}\nenvironments: {dev: {}}\n":                                                             "taito.yaml:3:5: plugin acme.yaml: environment \"dew\" is not defined; did you mean \"dev\"?",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu}}]\nenvironments: {dev: {plugins: [acme]}}\n":                                              "taito.yaml:3:31: environment \"dev\": plugins must map plugin names to settings",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu}}]\nenvironments: {dev: {plugins: {acmee: {}}}}\n":                                         "taito.yaml:3:32: environment \"dev\": plugins.acmee: no plugin \"acmee\" in plugins; did you mean \"acme\"?",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu}}]\nenvironments: {dev: {plugins: {acme: {x: 1}}}}\n":                                      "taito.yaml:3:39: field x is not allowed here",
		"version: 1\nplugins: [{path: acme.yaml, settings: {regoin: eu}}]\n":                                                                                      "taito.yaml:2:40: plugin acme: unknown setting \"regoin\"; did you mean \"region\"?",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu, replicas: many}}]\n":                                                                      "taito.yaml:2:62: plugin acme: setting replicas: want a number, got a string",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu, zones: [a, 1]}}]\n":                                                                       "setting zones: want a list of strings",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: 1}}]\n":                                                                                       "setting region: want a string, got a number",
		"version: 1\nplugins: [acme.yaml]\n":                                                                                                                      "taito.yaml:2:11: plugin acme: set required setting \"region\"; limit the plugin with environments",
		"version: 1\nplugins: [{path: acme.yaml, environments: [dev]}]\nenvironments: {dev: {}}\n":                                                                "taito.yaml:2:11: environment \"dev\": plugin acme: set required setting \"region\"",
		"version: 1\nplugins: [{path: acme.yaml, environments: [dev], settings: {region: eu}}]\nenvironments: {dev: {plugins: {acme: {settings: {debug: 1}}}}}\n": "taito.yaml:3:57: environment \"dev\": plugin acme: setting debug: want a boolean",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu}}]\nenvironments: {dev: {plugins: {acme: nonsense}}}\n":                                    "taito.yaml:3:38: environment \"dev\": plugins.acme must be a mapping with settings",
		"version: 1\nplugins: [{path: acme.yaml, settings: {region: eu}}]\nenvironments: {dev: {plugins: {acme: {settings: [1, 2]}}}}\n":                          "taito.yaml:3:49: environment \"dev\": plugins.acme.settings must map setting names to values",
	} {
		root := writeProject(
			t,
			map[string]string{ConfigName: config, "acme.yaml": settingsManifest},
		)
		file, err := LoadFrom(root)

		if err == nil {
			err = file.Validate()
		}

		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want %q", config, err, want)
		}
	}
}

func TestVersionOnePluginsHaveNoSettings(t *testing.T) {
	root := writeProject(t, map[string]string{
		ConfigName:   "version: 1\nplugins: [{path: tasks.yaml, settings: {x: 1}}]\n",
		"tasks.yaml": "version: 1\nname: tasks\n",
	})

	if _, err := LoadFrom(
		root,
	); err == nil ||
		!strings.Contains(err.Error(), `unknown setting "x"`) {
		t.Fatalf("error %v", err)
	}
}

// TestNullPluginOverrides keeps the settings of the entry when an
// environment overrides a plugin or its settings with null.
func TestNullPluginOverrides(t *testing.T) {
	root := writeProject(t, map[string]string{
		ConfigName: "version: 1\nplugins: [{path: acme.yaml, settings: {region: eu, replicas: 3}}]\n" +
			"environments: {dev: {plugins: {acme: {settings: null}}}, test: {plugins: {acme: null}}}\n",
		"acme.yaml": settingsManifest,
	})
	file, err := LoadFrom(root)

	if err != nil {
		t.Fatal(err)
	}

	for _, environment := range []string{"dev", "test"} {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		if settings := config.Plugins[0].Settings; settings["region"] != "eu" ||
			settings["replicas"] != 3 {
			t.Errorf("%s: settings %v", environment, settings)
		}
	}
}
