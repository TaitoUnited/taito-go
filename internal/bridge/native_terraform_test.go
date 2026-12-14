package bridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// terraformProject creates the Terraform modules in a project directory
// and returns a step of the dev environment in CI/CD mode.
func terraformProject(
	t *testing.T,
	env map[string]string,
	modules []string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("taito_home_path", t.TempDir())

	for _, module := range modules {
		if err := os.MkdirAll(module, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	values := map[string]string{
		"taito_project":           "preview",
		"taito_provider":          "gcp",
		"taito_env":               "dev",
		"taito_target_env":        "dev",
		"taito_mode":              "ci",
		"ci_exec_build":           "true",
		"terraform_init_options":  "-upgrade",
		"terraform_apply_options": "-no-color",
	}
	maps.Copy(values, env)
	// Terraform and the templates see the process environment, like in a
	// chain.
	for name, value := range values {
		t.Setenv(name, value)
	}

	step, output, runner := testStep(t, values, args...)
	step.state = newChainState()

	return step, output, runner
}

func terraformStep(command string, order int) commandStep {
	for _, added := range terraformSteps() {
		if added.command == command && added.step.Order == order {
			return added
		}
	}

	panic("no terraform step " + command)
}

// terraformCalls renders the commands that the step ran, without the
// prompts, as DIRECTORY ARGS [IMAGE TAG], like the mock of the Bats suite.
func terraformCalls(runner *processtest.Runner) string {
	var lines []string

	for _, command := range runner.Calls {
		if command.Arguments[0] != "/bin/bash" {
			lines = append(
				lines,
				filepath.Base(command.Directory)+" "+process.QuoteArgs(command.Arguments)+
					" ["+environmentValue(processEnv(command), "taito_build_image_tag")+"]",
			)
		}
	}

	return strings.Join(lines, "\n")
}

// environmentValue is the value that a command sees for name: the last
// entry wins.
// processEnv returns the environment entries that command adds to the
// environment of taito, in order of precedence.
func processEnv(command process.Command) []string {
	return slices.Concat(command.Inherited, command.Environment, command.Secrets)
}

func environmentValue(environment []string, name string) string {
	value := ""

	for _, entry := range environment {
		if found, rest, _ := strings.Cut(entry, "="); found == name {
			value = rest
		}
	}

	return value
}

// deploymentProject has the deployment module with a backend template and a
// state importer, and another deploy- module.
func deploymentProject(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()
	step, output, runner := terraformProject(
		t,
		env,
		[]string{"scripts/terraform/deploy-extra"},
		args...)
	writeFile(t, "scripts/terraform.yaml", "project: {base: true, setting: default}\n", 0o600)
	writeFile(t, "scripts/terraform-dev.yaml", "project: {setting: dev}\n", 0o600)
	writeFile(
		t,
		"scripts/terraform/gcp-deploy/templates/backend.tfvars",
		"prefix = \"${taito_project}\"\n",
		0o600,
	)
	writeFile(t, "scripts/terraform/gcp-deploy/import_state", "", 0o700)
	// The commands see the variables merged for the environment.
	merged := func(process.Command) string {
		data, err := os.ReadFile("scripts/terraform-merged.json.tmp")

		var variables struct{ Project map[string]any }

		if err != nil || json.Unmarshal(data, &variables) != nil ||
			variables.Project["base"] != true || variables.Project["setting"] != "dev" {
			t.Errorf("merged variables %s, %v", data, err)
		}

		return ""
	}
	runner.On("terraform").Respond = merged
	runner.On("./import_state").Respond = merged

	return step, output, runner
}

func TestTerraformDeployInitializesImportsAndAppliesTheUntestedImage(t *testing.T) {
	step, output, runner := deploymentProject(t, nil, "tested-commit")

	if err := step.terraformDeploy(); err != nil {
		t.Fatal(err)
	}

	want := `gcp-deploy terraform init -reconfigure -upgrade -backend-config=dev/backend.tfvars [tested-commit-untested]
gcp-deploy ./import_state [tested-commit-untested]
gcp-deploy terraform apply -no-color -auto-approve -state=dev/terraform.tfstate [tested-commit-untested]
deploy-extra terraform init -reconfigure -upgrade []
deploy-extra terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []`

	if got := terraformCalls(runner); got != want {
		t.Fatalf("ran\n%s", got)
	}

	data, err := os.ReadFile("scripts/terraform/gcp-deploy/dev/backend.tfvars")

	if err != nil || string(data) != "prefix = \"preview\"\n" {
		t.Errorf("backend %q, %v", data, err)
	}

	if fileExists("scripts/terraform-merged.json.tmp") || output.Len() != 0 {
		t.Errorf("kept the merged variables or printed %q", output)
	}

	var apply []string

	for _, command := range runner.Calls {
		if process.QuoteArgs(
			command.Arguments,
		) == "terraform apply -no-color -auto-approve -state=dev/terraform.tfstate" &&
			apply == nil {
			apply = processEnv(command)
		}
	}

	for name, want := range map[string]string{
		"TF_LOG_PATH": "./dev/terraform.log", "TF_VAR_taito_build_image_tag": "tested-commit-untested", "TF_VAR_taito_project": "preview",
	} {
		if got := environmentValue(apply, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

func TestTerraformDeployPlansWithoutImportingOrApplying(t *testing.T) {
	env := map[string]string{
		"taito_target_image":     "tested-commit",
		"terraform_init_options": "-migrate-state",
		"terraform_plan_options": "-no-color",
	}
	step, _, runner := deploymentProject(t, env, "--dry-run")

	if err := step.terraformDeploy(); err != nil {
		t.Fatal(err)
	}

	want := `gcp-deploy terraform init -reconfigure -backend-config=dev/backend.tfvars [tested-commit]
gcp-deploy terraform plan -no-color -state=dev/terraform.tfstate [tested-commit]
deploy-extra terraform init -reconfigure []
deploy-extra terraform plan -no-color -state=dev/terraform.tfstate []`

	if got := terraformCalls(runner); got != want {
		t.Fatalf("ran\n%s", got)
	}

	if got := environmentValue(processEnv(runner.Calls[1]), "TF_CLI_ARGS_init"); got != "" ||
		!strings.Contains(strings.Join(processEnv(runner.Calls[1]), "\n"), "TF_CLI_ARGS_init=") {
		t.Errorf("init environment %q", processEnv(runner.Calls[1]))
	}

	// Without a configured image, the plan uses a placeholder tag.
	step, _, runner = deploymentProject(t, nil, "--dry-run")

	if err := step.terraformDeploy(); err != nil ||
		!strings.Contains(
			terraformCalls(runner),
			"gcp-deploy terraform plan -state=dev/terraform.tfstate [DRY_RUN]",
		) {
		t.Fatalf("%v, ran\n%s", err, terraformCalls(runner))
	}
}

func TestTerraformDeployUsesTheConfiguredReleasedImage(t *testing.T) {
	step, _, runner := deploymentProject(
		t,
		map[string]string{"taito_target_image": "tested-commit"},
	)
	writeFile(t, "taitoflag_images_exist", "", 0o600)

	if err := step.terraformDeploy(); err != nil {
		t.Fatal(err)
	}

	got := terraformCalls(runner)

	if !strings.Contains(
		got,
		"gcp-deploy terraform apply -no-color -auto-approve -state=dev/terraform.tfstate [tested-commit]\n",
	) {
		t.Fatalf("ran\n%s", got)
	}

	step, output, runner := deploymentProject(t, map[string]string{"taito_mode": ""})

	if err := step.terraformDeploy(); !errors.Is(err, ExitStatus(1)) || len(runner.Calls) != 0 ||
		output.String() != "ERROR: image tag not given\n" {
		t.Fatalf("without an image: %v, ran %q, printed %q", err, runner.Lines(), output)
	}
}

func TestTerraformDeployStopsAtTheFirstFailure(t *testing.T) {
	for _, test := range []struct {
		prefix []string
		status int
		calls  int
	}{
		{[]string{"terraform", "init"}, 41, 1},
		{[]string{"./import_state"}, 42, 2},
		{[]string{"terraform", "apply"}, 43, 3},
	} {
		step, output, runner := deploymentProject(t, nil, "tested-commit")
		failing := runner.On(test.prefix...).Fails(test.status, "")
		runner.Responses = append(
			[]*processtest.Response{failing},
			runner.Responses[:len(runner.Responses)-1]...)
		err := step.terraformDeploy()

		if !errors.Is(err, ExitStatus(test.status)) ||
			strings.Count(terraformCalls(runner), "\n")+1 != test.calls {
			t.Errorf("%q: %v, ran\n%s", test.prefix, err, terraformCalls(runner))
		}

		if fileExists("scripts/terraform-merged.json.tmp") {
			t.Errorf("%q: kept the merged variables", test.prefix)
		}

		// CI/CD tells how to apply the changes manually.
		if !strings.Contains(output.String(), "\ntaito-go deployment deploy:dev tested-commit\n") {
			t.Errorf("%q: printed %q", test.prefix, output)
		}
	}
}

func TestTerraformDeployRespectsTheDeploymentPlatforms(t *testing.T) {
	step, _, runner := deploymentProject(t, map[string]string{"taito_deployment_platforms": "helm"})

	if err := step.terraformDeploy(); err != nil {
		t.Fatal(err)
	}

	got := terraformCalls(runner)

	if !strings.HasPrefix(got, "deploy-extra terraform init") ||
		strings.Contains(got, "gcp-deploy") {
		t.Fatalf("ran\n%s", got)
	}

	if terraformStep("down", 10).step.Applies(step) ||
		terraformStep("stop", 10).step.Applies(step) {
		t.Error("down or stop applies to another deployment platform")
	}

	for platforms, want := range map[string]bool{"": true, "helm terraform": true, "terraform-zone helm": false} {
		step, _, _ := deploymentProject(
			t,
			map[string]string{"taito_deployment_platforms": platforms},
		)

		if got := terraformDeploys(step); got != want {
			t.Errorf("platforms %q: terraform deploys %v, want %v", platforms, got, want)
		}
	}
}

func TestTerraformInitDoesNotImportState(t *testing.T) {
	step, _, runner := deploymentProject(t, nil)
	writeFile(t, "scripts/terraform/gcp/import_state", "", 0o700)

	if err := terraformStep("env-init", 15).step.Run(step); err != nil {
		t.Fatal(err)
	}

	got := terraformCalls(runner)

	if !strings.Contains(got, "gcp terraform init") || strings.Contains(got, "import_state") {
		t.Fatalf("ran\n%s", got)
	}
}

func TestTerraformEnvironmentStepsRunTheirModulesInOrder(t *testing.T) {
	modules := []string{
		"scripts/terraform/gcp",
		"scripts/terraform/gcp-deploy",
		"scripts/terraform/auth0-auth",
		"scripts/terraform/statuscake-uptime",
		"scripts/terraform/env-b",
		"scripts/terraform/env-a",
		"scripts/terraform/deploy-x",
		"scripts/terraform/project-p",
		"database/terraform",
		"scripts/terraform/README.md",
	}
	env := map[string]string{
		"taito_auth_provider":   "auth0",
		"taito_uptime_provider": "statuscake",
		"taito_targets":         "database server",
	}

	for _, test := range []struct {
		command string
		order   int
		want    string
	}{
		{"env-apply", 15, `gcp terraform init -reconfigure -upgrade []
gcp terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []
auth0-auth terraform init -reconfigure -upgrade []
auth0-auth terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []`},
		{"env-apply", 40, `env-a terraform init -reconfigure -upgrade []
env-a terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []
env-b terraform init -reconfigure -upgrade []
env-b terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []
terraform terraform init -reconfigure -upgrade []
terraform terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []
statuscake-uptime terraform init -reconfigure -upgrade []
statuscake-uptime terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []`},
		{"env-destroy", 55, `gcp-deploy terraform init -reconfigure -upgrade [dummy]
gcp-deploy terraform destroy -no-color -state=dev/terraform.tfstate [dummy]
deploy-x terraform init -reconfigure -upgrade []
deploy-x terraform destroy -no-color -state=dev/terraform.tfstate []
statuscake-uptime terraform init -reconfigure -upgrade []
statuscake-uptime terraform destroy -no-color -state=dev/terraform.tfstate []
terraform terraform init -reconfigure -upgrade []
terraform terraform destroy -no-color -state=dev/terraform.tfstate []
env-a terraform init -reconfigure -upgrade []
env-a terraform destroy -no-color -state=dev/terraform.tfstate []
env-b terraform init -reconfigure -upgrade []
env-b terraform destroy -no-color -state=dev/terraform.tfstate []
auth0-auth terraform init -reconfigure -upgrade []
auth0-auth terraform destroy -no-color -state=dev/terraform.tfstate []
gcp terraform init -reconfigure -upgrade []
gcp terraform destroy -no-color -state=dev/terraform.tfstate []`},
		{"env-init", 15, `gcp terraform init -reconfigure -upgrade -upgrade []`},
		{"env-output", 15, `gcp terraform init -reconfigure -upgrade []
gcp terraform output -no-color -state=dev/terraform.tfstate -json []
auth0-auth terraform init -reconfigure -upgrade []
auth0-auth terraform output -no-color -state=dev/terraform.tfstate -json []`},
		{"project-apply", 10, `project-p terraform init -reconfigure -upgrade []
project-p terraform apply -no-color -auto-approve -state=dev/terraform.tfstate []`},
		{"project-destroy", 90, `project-p terraform init -reconfigure -upgrade []
project-p terraform destroy -no-color -state=dev/terraform.tfstate []`},
		{"down", 10, `gcp-deploy terraform init -reconfigure -upgrade [destroy]
gcp-deploy terraform destroy -no-color -state=dev/terraform.tfstate [destroy]`},
	} {
		step, output, runner := terraformProject(t, env, modules, "-json")

		if err := terraformStep(test.command, test.order).step.Run(step); err != nil {
			t.Fatalf("%s-%d: %v", test.command, test.order, err)
		}

		if got := terraformCalls(runner); got != test.want {
			t.Errorf("%s-%d ran\n%s", test.command, test.order, got)
		}

		if output.Len() != 0 {
			t.Errorf("%s-%d printed %q", test.command, test.order, output)
		}
	}
}

func TestTerraformSkipsMissingAndDeclinedModules(t *testing.T) {
	step, _, runner := terraformProject(
		t,
		map[string]string{"taito_provider": ""},
		[]string{"scripts/terraform/gcp"},
	)

	if err := terraformStep(
		"env-destroy",
		55,
	).step.Run(
		step,
	); err != nil ||
		terraformCalls(runner) != "" {
		t.Fatalf("without a provider: %v, ran\n%s", err, terraformCalls(runner))
	}

	step, _, runner = terraformProject(t, nil, []string{"scripts/terraform/gcp"})
	runner.On("/bin/bash").Fails(1, "")

	if err := terraformStep(
		"env-apply",
		15,
	).step.Run(
		step,
	); err != nil || terraformCalls(runner) != "" ||
		len(runner.Calls) != 1 {
		t.Fatalf("declined: %v, ran %q", err, runner.Lines())
	}

	if !strings.Contains(runner.Calls[0].String(), "Run terraform scripts for gcp") {
		t.Errorf("asked %s", runner.Calls[0])
	}
}

func TestTerraformStopExplainsDown(t *testing.T) {
	step, _, _ := terraformProject(t, nil, nil)
	stop := terraformStep("stop", 10).step

	if stop.Applies(step) {
		t.Error("stop applies without a deployment module")
	}

	step, output, _ := terraformProject(t, nil, []string{"scripts/terraform/gcp-deploy"})

	if !stop.Applies(step) || stop.Run(step) != nil {
		t.Fatal("stop failed with a deployment module")
	}

	if want := "NOTE: 'taito-go stop:dev' is not supported by terraform plugin.\nRun 'taito-go down:dev' to destroy the deployments.\n\n"; output.String() != want {
		t.Errorf("printed %q", output)
	}
}

func TestZoneTerraformRetriesOnlyWhenAsked(t *testing.T) {
	t.Chdir(t.TempDir())

	previous := terminalInput

	t.Cleanup(func() { terminalInput = previous })

	applies := func(runner *processtest.Runner) int {
		return strings.Count(runner.Text(), "terraform apply")
	}

	// Without a terminal, the default answer retries only twice.
	terminalInput = func(any) bool { return false }
	step, _, runner := testStep(t, nil)
	runner.On("terraform", "apply").Fails(1, "")

	if err := step.zoneTerraform("", "apply"); exitCode(err) != 1 || applies(runner) != 3 {
		t.Fatalf("no terminal: %v, ran %q", err, runner.Lines())
	}

	// An interrupted apply is not retried.
	terminalInput = func(any) bool { return true }
	step, _, runner = testStep(t, nil)
	runner.On("terraform", "apply").Interrupts()

	if err := step.zoneTerraform(
		"",
		"apply",
	); !errors.As(err, new(process.Interrupted)) ||
		applies(runner) != 1 {
		t.Fatalf("interrupted: %v, ran %q", err, runner.Lines())
	}

	// The user retries once and then gives up.
	step, _, runner = testStep(t, nil)
	runner.On("terraform", "apply").Fails(1, "")
	runner.On("/bin/bash").Once()
	runner.On("/bin/bash").Fails(130, "")

	if err := step.zoneTerraform("", "apply"); exitCode(err) != 1 || applies(runner) != 2 {
		t.Fatalf("retried: %v, ran %q", err, runner.Lines())
	}
}
