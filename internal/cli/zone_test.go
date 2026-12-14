package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// zoneFixture is a zone whose lifecycle workflows apply a Terraform module
// and a Helm release of the shared infrastructure. Its environments are
// ignored by the zone commands.
const zoneFixture = `version: 1
zone:
  name: acme-dev
  provider: gcp
kubernetes:
  context: acme-dev
  namespace: infra-${env.name}
deployments:
  terraform:
    zone: {directory: terraform, state: zone.tfstate, destroyOptions: [-auto-approve]}
  helm:
    ingress: {name: ingress, chart: charts/ingress, install: true}
  workflows:
    provision:
      - terraform: zone
      - helm: ingress
    prepare:
      - terraform: zone
        action: plan
    inspect:
      - terraform: zone
        action: output
    teardown:
      - helm: ingress
        action: uninstall
      - terraform: zone
        action: destroy
  lifecycle:
    apply: provision
    init: prepare
    info: inspect
    destroy: teardown
environments:
  dev:
    kubernetes:
      namespace: wrong
`

// zoneStatePath matches the absolute state file of the zone module.
var zoneStatePath = regexp.MustCompile(`-state=/\S*/zone\.tfstate`)

func TestZoneCommandsRunTheLifecycleWorkflowsInZone(t *testing.T) {
	for action, want := range map[string][]string{
		"apply":   {"terraform init -reconfigure", "terraform apply -auto-approve -state=zone.tfstate", "helm --kube-context acme-dev --namespace infra-zone upgrade --install ingress"},
		"init":    {"terraform init -reconfigure", "terraform plan -state=zone.tfstate"},
		"status":  {"terraform output -state=zone.tfstate"},
		"destroy": {"helm --kube-context acme-dev --namespace infra-zone uninstall ingress", "terraform init -reconfigure", "terraform destroy -auto-approve -state=zone.tfstate"},
	} {
		t.Run(action, func(t *testing.T) {
			out := invoke(t, zoneFixture, "zone", action, "--yes")
			lines := out.runner.Lines()

			if out.err != nil || len(lines) != len(want) {
				t.Fatalf("ran %q, error %v", lines, out.err)
			}

			for index, line := range lines {
				// The state of a module resolves against the zone root.
				line = zoneStatePath.ReplaceAllString(line, "-state=zone.tfstate")

				if !strings.HasPrefix(line, want[index]) {
					t.Errorf("step %d ran %q, want %q", index+1, line, want[index])
				}
			}
		})
	}
}

func TestZonePlanShowsTheCommandsOfTheZone(t *testing.T) {
	out := invoke(t, zoneFixture, "zone", "apply", "--plan", "--output", "json")

	if out.err != nil || len(out.runner.Calls) != 0 {
		t.Fatalf("plan ran %q, error %v", out.runner.Lines(), out.err)
	}

	var plan struct {
		Environment string
		Steps       []struct{ Arguments []string }
	}

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&plan,
	); err != nil || plan.Environment != "zone" ||
		len(plan.Steps) != 3 ||
		!slices.Contains(plan.Steps[2].Arguments, "infra-zone") {
		t.Fatalf("plan %s: %v", out.stdout, err)
	}

	text := invoke(t, zoneFixture, "zone", "destroy", "--plan")

	if text.err != nil || !strings.Contains(text.stdout, "zone") ||
		!strings.Contains(text.stdout, "terraform destroy") ||
		len(text.runner.Calls) != 0 {
		t.Fatalf("destroy plan %s, error %v", text.stdout, text.err)
	}
}

func TestZoneCommandsRefuseEnvAndProjects(t *testing.T) {
	out := invoke(t, zoneFixture, "zone", "apply", "--env", "dev")

	if usage := (UsageError{}); !errors.As(out.err, &usage) ||
		!strings.Contains(out.err.Error(), "a zone has no environments") ||
		len(out.runner.Calls) != 0 {
		t.Errorf("--env: ran %q, error %v", out.runner.Lines(), out.err)
	}

	out = invoke(t, environmentFixture, "zone", "apply")

	if out.err == nil || !strings.Contains(out.err.Error(), "is not a zone") ||
		len(out.runner.Calls) != 0 {
		t.Errorf("project: ran %q, error %v", out.runner.Lines(), out.err)
	}

	missing := strings.Replace(zoneFixture, "    apply: provision\n", "", 1)
	out = invoke(t, missing, "zone", "apply")

	if out.err == nil ||
		!strings.Contains(out.err.Error(), "configure deployments.lifecycle.apply") {
		t.Errorf("no apply workflow: error %v", out.err)
	}

	// The environment commands refuse a zone directory, whose base
	// settings are the zone.
	for action, want := range map[string]string{"apply": "taito-go zone apply", "info": "taito-go zone status"} {
		out = invoke(t, zoneFixture, "environment", action, "--env", "local")

		if out.err == nil || !strings.Contains(out.err.Error(), "is a zone directory") ||
			!strings.Contains(out.err.Error(), want) ||
			len(out.runner.Calls) != 0 {
			t.Errorf("environment %s: ran %q, error %v", action, out.runner.Lines(), out.err)
		}
	}
}

func TestZoneDestroyConfirmsTheZone(t *testing.T) {
	out := invoke(t, zoneFixture, "zone", "destroy")

	if out.err == nil || !strings.Contains(out.err.Error(), "--yes") || len(out.runner.Calls) != 0 {
		t.Fatalf("without a terminal: ran %q, error %v", out.runner.Lines(), out.err)
	}

	t.Setenv("taito_mode", "")

	terminal := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }

	t.Cleanup(func() { stdinIsTerminal = terminal })

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), zoneFixture)

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader("n\n"),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}

	if err := run(
		context.Background(),
		app,
		[]string{"zone", "destroy"},
	); !errors.Is(err, errCancelled) ||
		len(runner.Calls) != 0 {
		t.Fatalf("declined: ran %q, error %v", runner.Lines(), err)
	}

	if !strings.Contains(stderr.String(), `Run teardown workflow "teardown" for zone acme-dev?`) {
		t.Fatalf("prompt %q", stderr.String())
	}
}

func TestZoneDoctorChecksTheToolsOfTheZone(t *testing.T) {
	out := invoke(t, zoneFixture, "zone", "doctor", "--output", "json")

	if out.err != nil {
		t.Fatal(out.err)
	}

	var report struct {
		Environment string
		Tools       []struct{ Name string }
	}

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&report,
	); err != nil ||
		report.Environment != "zone" {
		t.Fatalf("report %s: %v", out.stdout, err)
	}

	var names []string

	for _, tool := range report.Tools {
		names = append(names, tool.Name)
	}

	for _, tool := range []string{"terraform", "helm", "kubectl"} {
		if !slices.Contains(names, tool) {
			t.Errorf("doctor does not check %s: %v", tool, names)
		}
	}

	if out := invoke(
		t, environmentFixture, "zone", "doctor",
	); out.err == nil || !strings.Contains(out.err.Error(), "is not a zone") {
		t.Errorf("project: %v", out.err)
	}
}

// TestZoneCommandsOfA1xZoneGoToTheRuntime routes the zone actions of a
// zone that has no lifecycle workflow for them but lists 1.x zone plugins,
// and of a directory with only taito-config.sh, to the compatibility
// runtime, and keeps help, the zone doctor and Go zones native.
func TestZoneCommandsOfA1xZoneGoToTheRuntime(t *testing.T) {
	legacyZone := "version: 1\nzone: {name: acme-dev, provider: gcp}\nlegacy: {plugins: [terraform-zone, kubectl-zone]}\n"
	mixed := legacyZone + "deployments:\n  terraform: {zone: {directory: terraform}}\n  workflows: {status: [{terraform: zone, action: output}]}\n" +
		"  lifecycle: {info: status}\n"

	for _, test := range []struct {
		config, legacyConfig string
		args                 []string
		legacy               bool
	}{
		{legacyZone, "", []string{"zone", "apply"}, true},
		{legacyZone, "", []string{"-v", "zone", "destroy"}, true},
		{legacyZone, "", []string{"zone", "apply", "continue"}, true},
		{legacyZone, "", []string{"zone", "apply", "--help"}, false},
		{legacyZone, "", []string{"zone", "doctor"}, false},
		{mixed, "", []string{"zone", "status"}, false},
		{mixed, "", []string{"zone", "apply"}, true},
		{zoneFixture, "", []string{"zone", "apply"}, false},
		{"", "taito_type=zone\n", []string{"zone", "apply"}, true},
		{"", "", []string{"zone", "apply"}, false},
		{environmentFixture, "", []string{"zone", "apply"}, false},
	} {
		directory := t.TempDir()

		if test.config != "" {
			writeFile(t, filepath.Join(directory, "taito.yaml"), test.config)
		}

		if test.legacyConfig != "" {
			if err := os.WriteFile(
				filepath.Join(directory, "taito-config.sh"),
				[]byte(test.legacyConfig),
				0o600,
			); err != nil {
				t.Fatal(err)
			}
		}

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &bytes.Buffer{},
			Stderr: &bytes.Buffer{},
			Runner: &processtest.Runner{},
			Dir:    directory,
		}

		if got := app.legacyZone(newRoot(app), test.args); got != test.legacy {
			t.Errorf("%q in %q: 1.x runtime %v, want %v", test.args, test.config, got, test.legacy)
		}
	}
}

// TestCommandsWithoutEnvSeeTheZone resolves a zone directory as the zone
// commands do for a command without --env, such as config explain, which
// still counts as naming no environment.
func TestCommandsWithoutEnvSeeTheZone(t *testing.T) {
	out := invoke(t, zoneFixture, "config", "explain", "--output", "json")

	if out.err != nil || !strings.Contains(out.stdout, `"infra-zone"`) ||
		strings.Contains(out.stdout, "infra-local") {
		t.Fatalf("explain %s: %v", out.stdout, out.err)
	}

	if out := invoke(
		t, zoneFixture, "environment", "apply",
	); out.err == nil || !strings.Contains(out.err.Error(), "needs an environment") {
		t.Fatalf("environment apply without --env: %v", out.err)
	}
}
