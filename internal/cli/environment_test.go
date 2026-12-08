package cli

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const environmentFixture = `version: 1
kubernetes:
  context: ctx
  namespace: demo
deployments:
  terraform:
    app: {directory: infra, state: state.tfstate, destroyOptions: [-auto-approve]}
  helm:
    app: {name: demo, chart: charts/app, install: true}
  workflows:
    provision:
      - terraform: app
      - helm: app
      - task: seed
    inspect:
      - terraform: app
        action: output
      - helm: app
        action: status
    teardown:
      - helm: app
        action: uninstall
      - terraform: app
        action: destroy
  lifecycle:
    apply: provision
    destroy: teardown
    info: inspect
tasks:
  seed: {command: [printf, "seed data"]}
environments:
  dev:
    kubernetes:
      namespace: dev-demo
`

func TestEnvironmentPlanMatchesExecution(t *testing.T) {
	tests := []struct {
		action   string
		expected []string
	}{
		{"apply", []string{"terraform init -reconfigure", "terraform apply -state=state.tfstate", "helm --kube-context ctx --namespace dev-demo upgrade --install demo", "printf 'seed data'"}},
		{"destroy", []string{"helm --kube-context ctx --namespace dev-demo uninstall demo", "terraform init -reconfigure", "terraform destroy -auto-approve -state=state.tfstate"}},
		{"info", []string{"terraform output -state=state.tfstate", "helm --kube-context ctx --namespace dev-demo status demo"}},
	}

	for _, test := range tests {
		t.Run(test.action, func(t *testing.T) {
			args := []string{"environment", test.action, "--env=dev"}
			preview := invoke(t, environmentFixture, append(slices.Clone(args), "--plan", "--output=json")...)

			if preview.err != nil || len(preview.runner.Calls) != 0 {
				t.Fatalf("plan ran %v and returned %v", preview.runner.Lines(), preview.err)
			}

			var plan struct {
				ConfigPath string                         `json:"configPath"`
				Steps      []struct{ Arguments []string } `json:"steps"`
			}

			if err := json.Unmarshal([]byte(preview.stdout), &plan); err != nil {
				t.Fatal(err)
			}

			run := invoke(t, environmentFixture, append(args, "--yes")...)

			if run.err != nil || len(run.runner.Calls) != len(test.expected) || len(plan.Steps) != len(test.expected) {
				t.Fatalf("ran %v and returned %v, plan %s", run.runner.Lines(), run.err, preview.stdout)
			}

			for i, line := range run.runner.Lines() {
				planned := slices.Clone(plan.Steps[i].Arguments)

				for j, arg := range planned {
					if strings.HasPrefix(arg, filepath.Dir(plan.ConfigPath)+string(filepath.Separator)) {
						runProject := filepath.Dir(run.runner.Calls[0].Directory)
						planned[j] = strings.Replace(arg, filepath.Dir(plan.ConfigPath), runProject, 1)
					}
				}

				if !strings.HasPrefix(line, test.expected[i]) || !slices.Equal(planned, run.runner.Calls[i].Arguments) {
					t.Errorf("step %d ran %q, want prefix %q and arguments %v", i+1, line, test.expected[i], plan.Steps[i].Arguments)
				}
			}
		})
	}
}

func TestTeardownNeedsConfirmationThroughBothEntryPoints(t *testing.T) {
	for _, args := range [][]string{{"environment", "destroy"}, {"deploy", "teardown"}} {
		out := invoke(t, environmentFixture, args...)

		if out.err == nil || !strings.Contains(out.err.Error(), "--yes") || len(out.runner.Calls) != 0 {
			t.Errorf("%v ran %v and returned %v", args, out.runner.Lines(), out.err)
		}
	}
}

func TestDryRunDoesNotExecuteWorkflowTasks(t *testing.T) {
	out := invoke(t, environmentFixture, "environment", "apply", "--dry-run")

	if out.err == nil || !strings.Contains(out.err.Error(), "--plan") || len(out.runner.Calls) != 0 {
		t.Fatalf("dry run ran %v and returned %v", out.runner.Lines(), out.err)
	}
}
