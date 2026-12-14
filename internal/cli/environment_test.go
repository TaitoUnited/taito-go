package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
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
		{
			"apply",
			[]string{
				"terraform init -reconfigure",
				"terraform apply -auto-approve -state=/",
				"helm --kube-context ctx --namespace dev-demo upgrade --install demo",
				"printf 'seed data'",
			},
		},
		{
			"destroy",
			[]string{
				"helm --kube-context ctx --namespace dev-demo uninstall demo",
				"terraform init -reconfigure",
				"terraform destroy -auto-approve -state=/",
			},
		},
		{
			"info",
			[]string{
				"terraform output -state=/",
				"helm --kube-context ctx --namespace dev-demo status demo",
			},
		},
	}

	for _, test := range tests {
		t.Run(test.action, func(t *testing.T) {
			args := []string{"environment", test.action, "--env=dev"}
			preview := invoke(
				t,
				environmentFixture,
				append(slices.Clone(args), "--plan", "--output=json", "--yes")...)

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

			if run.err != nil || len(run.runner.Calls) != len(test.expected) ||
				len(plan.Steps) != len(test.expected) {
				t.Fatalf(
					"ran %v and returned %v, plan %s",
					run.runner.Lines(),
					run.err,
					preview.stdout,
				)
			}

			// The project of the run is the parent of infra, where Terraform
			// runs.
			var runProject string

			for _, call := range run.runner.Calls {
				if filepath.Base(call.Directory) == "infra" {
					runProject = filepath.Dir(call.Directory)
				}
			}

			for i, line := range run.runner.Lines() {
				planned := slices.Clone(plan.Steps[i].Arguments)

				for j, arg := range planned {
					// Paths of the project, such as the -state of a Terraform
					// module, are absolute.
					if strings.Contains(
						arg,
						filepath.Dir(plan.ConfigPath)+string(filepath.Separator),
					) {
						planned[j] = strings.Replace(
							arg,
							filepath.Dir(plan.ConfigPath),
							runProject,
							1,
						)
					}
				}

				if !strings.HasPrefix(line, test.expected[i]) ||
					!slices.Equal(planned, run.runner.Calls[i].Arguments) {
					t.Errorf(
						"step %d ran %q, want prefix %q and arguments %v",
						i+1,
						line,
						test.expected[i],
						plan.Steps[i].Arguments,
					)
				}
			}
		})
	}
}

func TestTeardownNeedsConfirmationThroughBothEntryPoints(t *testing.T) {
	for _, args := range [][]string{{"environment", "destroy", "--env", "local"}, {"deploy", "--env", "local", "teardown"}} {
		out := invoke(t, environmentFixture, args...)

		if out.err == nil || !strings.Contains(out.err.Error(), "--yes") ||
			len(out.runner.Calls) != 0 {
			t.Errorf("%v ran %v and returned %v", args, out.runner.Lines(), out.err)
		}
	}
}

func TestDryRunSkipsWorkflowTasks(t *testing.T) {
	out := invoke(t, environmentFixture, "environment", "apply", "--env", "local", "--dry-run")
	lines := out.runner.Lines()

	if out.err != nil || len(lines) != 3 || !strings.HasPrefix(lines[1], "terraform plan") ||
		!strings.Contains(lines[2], "--dry-run=client") {
		t.Fatalf("dry run ran %v and returned %v", lines, out.err)
	}

	if !strings.Contains(out.stderr, `Skipping task "seed"`) {
		t.Errorf("stderr = %q", out.stderr)
	}

	// A teardown has no dry-run form.
	out = invoke(t, environmentFixture, "deploy", "--env", "local", "teardown", "--dry-run")

	if out.err == nil || !strings.Contains(out.err.Error(), "--plan") ||
		len(out.runner.Calls) != 0 {
		t.Fatalf("teardown dry run ran %v and returned %v", out.runner.Lines(), out.err)
	}
}

func TestWorkflowTasksGetTheSelectedEnvironment(t *testing.T) {
	for env, want := range map[string]string{"local": "TAITO_ENV=local", "dev": "TAITO_ENV=dev"} {
		args := []string{"environment", "apply", "--env", env}

		out := invoke(t, environmentFixture, args...)

		if out.err != nil || len(out.runner.Calls) != 4 {
			t.Fatalf("%q: ran %v and returned %v", env, out.runner.Lines(), out.err)
		}

		if task := out.runner.Calls[3]; !slices.Equal(task.Environment, []string{want}) ||
			task.Arguments[0] != "printf" {
			t.Errorf("%q: task ran as %+v", env, task)
		}

		if other := out.runner.Calls[2]; slices.Contains(other.Environment, want) {
			t.Errorf("%q: helm got %v", env, other.Environment)
		}
	}
}

func TestEnvironmentInfoPrintsOneJSONDocument(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), environmentFixture)

	var stdout bytes.Buffer

	runner := &processtest.Runner{}
	runner.On("terraform", "output").
		Returns(`{"url":{"sensitive":false,"type":"string","value":"https://demo"},` +
			`"token":{"sensitive":true,"type":"string","value":"keep-out"}}`)
	runner.On("helm").
		Returns(`{"name":"demo","namespace":"dev-demo","version":3,"info":{"status":"deployed"},` +
			`"config":{"password":"keep-out"},"manifest":"keep-out"}`)

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &bytes.Buffer{},
		Runner: runner,
		Dir:    directory,
	}

	if err := run(
		context.Background(),
		app,
		[]string{"environment", "info", "--env=dev", "--output=json"},
	); err != nil {
		t.Fatal(err)
	}

	var results struct {
		Workflow string

		Steps []struct {
			Terraform, Helm, Action string
			Result                  map[string]json.RawMessage
		}
	}

	if err := json.Unmarshal(
		stdout.Bytes(),
		&results,
	); err != nil || results.Workflow != "inspect" ||
		len(results.Steps) != 2 {
		t.Fatalf("results %q: %v", stdout.String(), err)
	}

	lines := runner.Lines()

	if len(lines) != 2 || !strings.HasSuffix(lines[0], "/state.tfstate -json") ||
		!strings.Contains(lines[0], "terraform output -state=/") ||
		!strings.HasSuffix(lines[1], "status demo --output json") {
		t.Errorf("ran %q", lines)
	}

	terraform, helm := results.Steps[0], results.Steps[1]

	if terraform.Terraform != "app" || terraform.Action != "output" ||
		!strings.Contains(string(terraform.Result["url"]), "https://demo") ||
		!strings.Contains(string(terraform.Result["token"]), `"sensitive":true`) {
		t.Errorf("terraform step %+v", terraform)
	}

	if helm.Helm != "app" || helm.Action != "status" || string(helm.Result["version"]) != "3" ||
		len(helm.Result) != 4 {
		t.Errorf("helm step %+v", helm)
	}

	if strings.Contains(stdout.String(), "keep-out") {
		t.Errorf("results hold secrets: %s", stdout.String())
	}

	// A workflow with other steps has no JSON form, and runs nothing.
	out := invoke(
		t,
		strings.Replace(environmentFixture, "info: inspect", "info: provision", 1),
		"environment",
		"info",
		"--env",
		"local",
		"--output=json",
	)

	if code, message := exitStatus(
		out.err,
	); code != 2 || !strings.Contains(message, "step 1 has no JSON output") ||
		len(out.runner.Calls) != 0 {
		t.Errorf("provision as info: ran %q: %v", out.runner.Text(), out.err)
	}
}

func TestHelmForceConflictsAndTheConflictHint(t *testing.T) {
	config := strings.Replace(
		environmentFixture,
		"install: true}",
		"install: true, forceConflicts: true}",
		1,
	)

	out := invoke(t, config, "helm", "upgrade", "--env", "local", "--plan", "app")

	if out.err != nil ||
		!strings.Contains(out.stdout, " upgrade --install --force-conflicts demo ") {
		t.Errorf("plan %q: %v", out.stdout, out.err)
	}

	// A dry run renders on the client and applies nothing.
	if out := invoke(
		t, config, "helm", "upgrade", "--env", "local", "--plan", "--dry-run", "app",
	); out.err != nil || strings.Contains(out.stdout, "--force-conflicts") {
		t.Errorf("dry-run plan %q: %v", out.stdout, out.err)
	}

	if out := invoke(
		t, environmentFixture, "helm", "upgrade", "--env", "local", "--plan", "app",
	); strings.Contains(out.stdout, "--force-conflicts") {
		t.Errorf("plan without the setting: %q", out.stdout)
	}

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), environmentFixture)

	for _, test := range []struct {
		stderr string
		hint   bool
	}{
		{"Error: UPGRADE FAILED: conflict occurred while applying object demo/demo apps/v1, Kind=Deployment\n", true},
		{"Error: UPGRADE FAILED: timed out\n", false},
	} {
		var stderr bytes.Buffer

		runner := &processtest.Runner{}
		runner.On("helm").Fails(1, test.stderr)

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &bytes.Buffer{},
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}
		err := run(context.Background(), app, []string{"helm", "upgrade", "--env", "local", "app"})

		if err == nil || strings.Contains(stderr.String(), "forceConflicts: true") != test.hint {
			t.Errorf("stderr %q after %q: %v", stderr.String(), test.stderr, err)
		}
	}
}
