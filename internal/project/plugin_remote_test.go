package project

import (
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/extension/remote"
)

const remoteConfig = `version: 1
plugins:
  - path: git+https://example.com/org/plugins.git#v1:acme
    settings: {region: eu}
  - https://example.com/tasks.tar.gz#sha256=9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
environments:
  dev:
    plugins:
      acme:
        settings: {replicas: 3}
deployments:
  workflows:
    dev: [{task: tasks.show}]
`

func TestRemotePlugins(t *testing.T) {
	t.Setenv("TAITO_HOME", t.TempDir())

	root := writeProject(t, map[string]string{
		ConfigName:        remoteConfig,
		"acme-cache.yaml": settingsManifest,
		"tasks-cache.yml": "version: 1\nname: tasks\ntasks: {show: {command: [pwd]}}\n",
	})
	path := filepath.Join(root, ConfigName)

	// Without the cache the plugins are left out, and what they could
	// declare is not reported.
	file, err := LoadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	if unfetched := file.Unfetched(); len(unfetched) != 2 || unfetched[0].Ref != "v1" ||
		unfetched[1].Kind != remote.Archive {
		t.Errorf("Unfetched() = %+v", unfetched)
	}

	// With a locator the manifests load like local ones.
	var located []string

	file, err = LoadFileWith(path, LoadOptions{Plugins: func(source remote.Source) (string, error) {
		located = append(located, source.Raw)

		if source.Kind == remote.Git {
			return filepath.Join(root, "acme-cache.yaml"), nil
		}

		return filepath.Join(root, "tasks-cache.yml"), nil
	}})

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	want := map[string]any{"region": "eu", "replicas": 3, "debug": false, "zones": []string{"a"}}

	if len(config.Plugins) != 2 || !reflect.DeepEqual(config.Plugins[0].Settings, want) ||
		len(located) != 2 {
		t.Errorf("plugins %#v, located %v", config.Plugins, located)
	}

	if _, ok := config.Tasks["tasks.show"]; !ok || len(file.Unfetched()) != 0 {
		t.Error("the task of the remote plugin is missing")
	}

	// Fetch problems are located in taito.yaml.
	_, err = LoadFileWith(path, LoadOptions{Plugins: func(remote.Source) (string, error) {
		return "", errors.New("fetch failed")
	}})

	if err == nil || !strings.Contains(err.Error(), "taito.yaml:3") ||
		!strings.Contains(err.Error(), "fetch failed") {
		t.Errorf("LoadFileWith = %v", err)
	}
}

func TestRemotePluginSources(t *testing.T) {
	root := writeProject(t, map[string]string{ConfigName: remoteConfig})
	sources, err := PluginSources(filepath.Join(root, ConfigName))

	if err != nil || len(sources) != 2 || sources[0].Subdir != "acme" ||
		sources[1].Kind != remote.Archive {
		t.Fatalf("PluginSources = %+v, %v", sources, err)
	}

	root = writeProject(
		t,
		map[string]string{
			ConfigName: "version: 1\nplugins:\n  - git+https://example.com/org/p.git\n  - local.yaml\n",
		},
	)

	if _, err := PluginSources(
		filepath.Join(root, ConfigName),
	); err == nil ||
		!strings.Contains(err.Error(), "taito.yaml:3") ||
		!strings.Contains(err.Error(), "#REF[:SUBDIR]") {
		t.Errorf("PluginSources of an unpinned source = %v", err)
	}

	if _, err := LoadFile(
		filepath.Join(root, ConfigName),
	); err == nil ||
		!strings.Contains(err.Error(), "pin a tag, branch or commit") {
		t.Errorf("LoadFile of an unpinned source = %v", err)
	}
}
