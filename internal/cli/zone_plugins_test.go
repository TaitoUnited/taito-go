package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// zonePluginManifest hooks the zone commands and adds a step to the
// workflows of zone apply and zone status.
const zonePluginManifest = `version: 2
name: fixture
steps:
  - workflow: zone apply
    name: fixture.notify
    after: terraform.zone
    run: [./bin/step]
  - workflow: zone status
    name: fixture.report
    run: [./bin/step]
hooks:
  - commands: [zone apply, zone destroy]
    run: [./bin/hook, before]
  - commands: [zone apply]
    phase: after
    run: [./bin/hook, after]
`

// invokeZonePlugins runs taito in a zone with the fixture plugin, whose
// manifest is zonePluginManifest.
func invokeZonePlugins(t *testing.T, runner *processtest.Runner, args ...string) result {
	t.Helper()

	config := strings.Replace(
		zoneFixture,
		"zone:\n",
		"plugins:\n  - plugin/taito-plugin.yaml\nzone:\n",
		1,
	)
	directory := pluginProject(t, config)

	if err := os.WriteFile(
		filepath.Join(directory, "plugin", "taito-plugin.yaml"),
		[]byte(zonePluginManifest),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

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

func TestZoneCommandsRunPluginHooksAndSteps(t *testing.T) {
	runner := &processtest.Runner{}
	out := invokeZonePlugins(t, runner, "zone", "apply")

	if out.err != nil {
		t.Fatalf("zone apply: %v\n%s", out.err, out.stderr)
	}

	want := []string{"hook before", "terraform", "terraform", "step", "helm", "hook after"}

	if got := programs(runner); !slices.Equal(got, want) {
		t.Errorf("ran %v, want %v", got, want)
	}

	// The confirmation of destroy comes first: without --yes and a
	// terminal it refuses, and no hook runs.
	runner = &processtest.Runner{}

	if out = invokeZonePlugins(
		t, runner, "zone", "destroy",
	); out.err == nil || len(runner.Calls) > 0 {
		t.Errorf("zone destroy without --yes: %v, ran %v", out.err, programs(runner))
	}
}

func TestZonePlanAndDryRunWithPluginSteps(t *testing.T) {
	runner := &processtest.Runner{}
	out := invokeZonePlugins(t, runner, "zone", "apply", "--plan")

	if out.err != nil || len(runner.Calls) > 0 {
		t.Fatalf("zone apply --plan: %v, ran %v\n%s", out.err, programs(runner), out.stderr)
	}

	for _, want := range []string{"hook hook.hook, before zone apply", "step fixture.notify, after terraform.zone", "hook hook.hook, after zone apply"} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	runner = &processtest.Runner{}
	out = invokeZonePlugins(t, runner, "zone", "apply", "--dry-run")

	got := programs(runner)

	if out.err != nil || slices.Contains(got, "step") || slices.Contains(got, "hook before") {
		t.Errorf("zone apply --dry-run: %v, ran %v\n%s", out.err, got, out.stderr)
	}

	if !strings.Contains(out.stderr, "plugin hooks and steps do not run in a dry run") {
		t.Errorf("no dry-run note:\n%s", out.stderr)
	}

	// A plugin step has no JSON output, so status refuses it, as
	// environment info does; the plan has a JSON form.
	if out = invokeZonePlugins(
		t,
		&processtest.Runner{},
		"zone",
		"status",
		"--output",
		"json",
	); out.err == nil ||
		!strings.Contains(out.err.Error(), "has plugin steps, which have no JSON output") {
		t.Errorf("zone status --output json: %v", out.err)
	}

	if out = invokeZonePlugins(
		t,
		&processtest.Runner{},
		"zone",
		"status",
		"--plan",
		"--output",
		"json",
	); out.err != nil ||
		!strings.Contains(out.stdout, `"fixture.report"`) {
		t.Errorf("zone status --plan --output json: %v\n%s", out.err, out.stdout)
	}
}

func TestZonePluginStepsPassConfigValidate(t *testing.T) {
	out := invokeZonePlugins(t, &processtest.Runner{}, "config", "validate")

	if out.err != nil || strings.Contains(out.stderr, "never runs") {
		t.Errorf("config validate: %v\n%s", out.err, out.stderr)
	}
}

func TestNilHooksHaveNoSteps(t *testing.T) {
	var hooks *commandPlugins

	if hooks.steps("dev") != nil || hooks.any() {
		t.Error("nil hooks have steps")
	}
}
