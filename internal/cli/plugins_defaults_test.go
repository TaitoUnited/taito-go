package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// TestPlanNamesTheDefaultsThatListThePlugins shows in the plan which file
// added the plugins whose hooks and steps the command runs, when the
// organization defaults list them rather than taito.yaml.
func TestPlanNamesTheDefaultsThatListThePlugins(t *testing.T) {
	config := strings.Replace(
		pluginConfig,
		"plugins:\n  - plugin/taito-plugin.yaml\n",
		"defaults:\n  organization: org.yaml\n",
		1,
	)
	setup := func(directory string) {
		if err := os.WriteFile(
			filepath.Join(directory, "org.yaml"),
			[]byte("version: 1\nplugins:\n  - plugin/taito-plugin.yaml\n"),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}

	out := invokePluginsWith(
		t,
		&processtest.Runner{},
		config,
		setup,
		"deploy",
		"--env",
		"dev",
		"--plan",
		"app",
	)

	if out.err != nil || !strings.Contains(out.stdout, "# Plugins from") ||
		!strings.Contains(out.stdout, "org.yaml (organization defaults)") ||
		!strings.Contains(out.stdout, "fixture hook hook.hook, before deploy") {
		t.Fatalf("plan: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	out = invokePluginsWith(
		t,
		&processtest.Runner{},
		config,
		setup,
		"deploy",
		"--env",
		"dev",
		"--plan",
		"--output",
		"json",
		"app",
	)

	var plan struct{ PluginsFrom string }

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&plan,
	); err != nil ||
		!strings.HasSuffix(plan.PluginsFrom, "org.yaml (organization defaults)") {
		t.Errorf("json plan %+v: %v", plan, err)
	}

	// taito.yaml listing them adds no line.
	listed := strings.Replace(pluginConfig, "  dev: {}\n", "  dev: {}\n  prod: {}\n", 1)

	if out = invokePlugins(
		t, &processtest.Runner{}, listed, "deploy", "--env", "prod", "--plan", "app",
	); out.err != nil ||
		strings.Contains(out.stdout, "# Plugins from") ||
		!strings.Contains(out.stdout, "# Plugin ") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}
}
