package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

const variablesConfig = `version: 1
name: shop
variables:
  DOMAIN: localhost
  REPLICAS: 1
  PUBLIC_URL: http://${var.DOMAIN}
databases:
  main: {dialect: postgres, host: db, name: "shop_${env.name}"}
compose:
  files: [docker-compose.yaml]
secrets:
  token: {file: {path: secrets/token}}
tasks:
  show:
    command: [printenv, DOMAIN]
  boxed:
    image: alpine:3
    command: [printenv, DOMAIN]
deployments:
  terraform:
    main:
      directory: infra
      backend: {path: "../state/${env.name}.tfstate"}
      variables:
        domain: ${var.DOMAIN}
        zones: [a, b]
      projectVariables: [REPLICAS]
      secretVariables: {api_token: token}
      render:
        files: [scripts/terraform.yaml, "scripts/terraform-${env.name}.yaml"]
  workflows:
    infra:
      - terraform: main
      - task: show
  lifecycle:
    apply: infra
environments:
  dev:
    variables:
      DOMAIN: dev.example.com
      PUBLIC_URL: https://${var.DOMAIN}
`

// variablesProject writes variablesConfig and the files that it names
// into a project.
func variablesProject(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml":             variablesConfig,
		"docker-compose.yaml":    "services: {}\n",
		"infra/main.tf":          "",
		"secrets/token":          "s3cret-value",
		"scripts/terraform.yaml": "settings:\n  url: https://${DOMAIN}\n  env: ${TAITO_ENV}\n",
	} {
		path := filepath.Join(directory, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return directory
}

func invokeVariables(t *testing.T, runner process.Runner, args ...string) (result, string) {
	t.Helper()

	directory := variablesProject(t)

	var stdout, stderr bytes.Buffer

	recorder, _ := runner.(*processtest.Runner)
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, recorder}, directory
}

func TestConfigExplainShowsVariablesAndTaitoValues(t *testing.T) {
	out, _ := invokeVariables(t, &processtest.Runner{}, "config", "explain", "--env", "dev")

	if out.err != nil {
		t.Fatal(out.err)
	}

	for _, want := range []string{
		"Variable             DOMAIN = dev.example.com (environments.dev.variables)",
		"Variable             PUBLIC_URL = https://dev.example.com (environments.dev.variables)",
		"Variable             REPLICAS = 1 (variables)",
		"Taito value          TAITO_ENV = dev",
		"Taito value          TAITO_PROJECT = shop",
		"Taito value          TAITO_DATABASE_MAIN_NAME = shop_dev",
		"  Backend            path=../state/dev.tfstate",
		"  Variable           domain = dev.example.com",
		`  Variable           zones = ["a","b"]`,
		"  Project variables  REPLICAS",
		"  Secret variable    api_token → token",
		"  Render             scripts/terraform.yaml, scripts/terraform-dev.yaml → -var-file",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("explain lacks %q:\n%s", want, out.stdout)
		}
	}

	out, _ = invokeVariables(t, &processtest.Runner{}, "config", "explain", "--output", "json")

	var report explanation

	if err := json.Unmarshal([]byte(out.stdout), &report); err != nil || out.err != nil {
		t.Fatalf("output %q: %v, %v", out.stdout, err, out.err)
	}

	if report.Variables["PUBLIC_URL"] != (explainedVariable{"http://localhost", "variables"}) ||
		report.TaitoValues["TAITO_ENV"] != "local" ||
		report.TaitoValues["TAITO_DATABASE_MAIN_HOST"] != "db" {
		t.Errorf("variables %+v, values %+v", report.Variables, report.TaitoValues)
	}
}

func TestConfigValidateWarnsAboutCredentialVariables(t *testing.T) {
	config := "version: 1\nvariables: {API_TOKEN: abc, DOMAIN: example.com}\n"
	out := invoke(t, config, "config", "validate")

	if out.err != nil ||
		!strings.Contains(out.stderr, "variable API_TOKEN: its name looks like a credential") ||
		strings.Contains(out.stderr, "DOMAIN") {
		t.Errorf("stderr %q, %v", out.stderr, out.err)
	}

	out = invoke(
		t,
		"version: 1\nlinks: {app: {url: \"https://${var.DOMAIN}\"}}\n",
		"config",
		"validate",
	)

	if out.err == nil ||
		!strings.Contains(out.err.Error(), "taito.yaml:2:20: unknown variable ${var.DOMAIN}") {
		t.Errorf("error %v", out.err)
	}
}

func TestComposeGetsVariablesAndTaitoValues(t *testing.T) {
	out, directory := invokeVariables(t, &processtest.Runner{}, "compose", "start", "--detach")

	if out.err != nil {
		t.Fatalf("error %v, calls %s", out.err, out.runner.Text())
	}

	want := []string{
		"DOMAIN=localhost",
		"PUBLIC_URL=http://localhost",
		"REPLICAS=1",
		"TAITO_DATABASE_MAIN_HOST=db",
		"TAITO_DATABASE_MAIN_NAME=shop_local",
		"TAITO_DATABASE_MAIN_PORT=5432",
		"TAITO_DATABASE_MAIN_USER=shop_local",
		"TAITO_ENV=local",
		"TAITO_PROJECT=shop",
	}

	// The check for unset variables and the command get the same ones.
	for index, call := range out.runner.Calls {
		if !slices.Equal(call.Inherited, want) || call.Environment != nil {
			t.Errorf(
				"call %d: inherited %q, environment %q",
				index,
				call.Inherited,
				call.Environment,
			)
		}
	}

	if check := process.QuoteArgs(
		out.runner.Calls[0].Arguments,
	); !strings.HasSuffix(
		check,
		"config --quiet",
	) {
		t.Errorf("first call %s in %s", check, directory)
	}

	out, _ = invokeVariables(
		t,
		&processtest.Runner{},
		"compose",
		"start",
		"--plan",
		"--output",
		"json",
	)

	var plan processPlan

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || out.err != nil {
		t.Fatalf("output %q: %v, %v", out.stdout, err, out.err)
	}

	if !slices.Contains(plan.InheritedVariables, "DOMAIN") ||
		!slices.Contains(plan.InheritedVariables, "TAITO_ENV") ||
		strings.Contains(out.stdout, "localhost") {
		t.Errorf("plan %s", out.stdout)
	}
}

func TestTasksGetVariablesAndTaitoValues(t *testing.T) {
	t.Setenv("DOMAIN", "from-the-shell")

	config := project.Effective{
		Environment: "dev", Name: "shop",
		Variables: map[string]string{"DOMAIN": "dev.example.com"},
	}
	plan := taskPlan{directory: "/project", config: config, imageTag: "1.2.3"}
	environment := plan.environment(map[string]string{"TOKEN": "x"})

	for _, want := range []string{
		"DOMAIN=dev.example.com", "TAITO_ENV=dev", "TAITO_PROJECT=shop", "TAITO_IMAGE_TAG=1.2.3", "TOKEN=x",
	} {
		if !slices.Contains(environment, want) {
			t.Errorf("environment lacks %s", want)
		}
	}

	if slices.Contains(environment, "DOMAIN=from-the-shell") {
		t.Error("the value of the shell wins over taito.yaml")
	}

	out, _ := invokeVariables(
		t,
		&processtest.Runner{},
		"task",
		"run",
		"--env",
		"dev",
		"--plan",
		"show",
	)

	for _, want := range []string{
		"# Variables      DOMAIN, PUBLIC_URL, REPLICAS, TAITO_DATABASE_MAIN_HOST",
		"TAITO_ENV=dev TAITO_PROJECT=shop printenv DOMAIN",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q: %q, %v", want, out.stdout, out.err)
		}
	}

	// A container task gets the values through docker, by name.
	out, _ = invokeVariables(t, &processtest.Runner{}, "task", "run", "--plan", "boxed")

	for _, want := range []string{
		"--env TAITO_ENV=local --env TAITO_PROJECT=shop --env DOMAIN --env PUBLIC_URL --env REPLICAS " +
			"--env TAITO_DATABASE_MAIN_HOST",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("container plan lacks %q: %q, %v", want, out.stdout, out.err)
		}
	}
}

func TestTerraformPlanShowsVariablesWithoutSecrets(t *testing.T) {
	out, directory := invokeVariables(
		t, &processtest.Runner{}, "terraform", "module", "apply", "--env", "dev", "--plan", "main",
	)

	if out.err != nil {
		t.Fatal(out.err)
	}

	rendered := filepath.Join(
		directory, ".taito", "tmp", "rendered",
		"terraform-main-dev.tfvars.json",
	)

	for _, want := range []string{
		"# Rendered       " + rendered + " ← " + filepath.Join(directory, "scripts", "terraform.yaml") +
			" (from step 1, removed afterwards)",
		// A file of render.files that does not exist is skipped, and the
		// plan says so.
		"# Skipped        " + filepath.Join(directory, "scripts", "terraform-dev.yaml") +
			" (not found, left out of " + rendered + ")",
		"TF_VAR_domain=dev.example.com TF_VAR_zones='[\"a\",\"b\"]' TF_VAR_api_token=*** terraform init " +
			"-reconfigure -backend-config=path=../state/dev.tfstate",
		"TF_VAR_api_token=*** terraform apply -var-file=" + rendered,
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	if strings.Contains(out.stdout, "s3cret-value") {
		t.Errorf("the plan prints a secret:\n%s", out.stdout)
	}

	// A plan writes no file.
	if _, err := os.Stat(filepath.Join(directory, ".taito")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the plan wrote %s: %v", rendered, err)
	}

	out, directory = invokeVariables(
		t, &processtest.Runner{}, "terraform", "module", "apply", "--env", "dev", "--plan", "main",
		"--output", "json",
	)
	rendered = filepath.Join(
		directory, ".taito", "tmp", "rendered",
		"terraform-main-dev.tfvars.json",
	)

	var plan processPlan

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || out.err != nil {
		t.Fatalf("output %q: %v, %v", out.stdout, err, out.err)
	}

	if len(plan.Rendered) != 1 || plan.Rendered[0].Path != rendered ||
		!slices.Equal(
			plan.Rendered[0].Skipped,
			[]string{filepath.Join(directory, "scripts", "terraform-dev.yaml")},
		) ||
		!strings.Contains(out.stdout, `"TF_VAR_api_token=***"`) ||
		strings.Contains(out.stdout, "s3cret-value") {
		t.Errorf("plan %s", out.stdout)
	}
}

// rendering records the rendered file of the terraform calls while they
// run.
type rendering struct {
	processtest.Runner

	path     string
	rendered []string
}

func (runner *rendering) Run(
	ctx context.Context,
	command process.Command,
	streams process.IO,
) error {
	if len(command.Arguments) > 0 && command.Arguments[0] == "terraform" {
		data, err := os.ReadFile(runner.path)

		if err != nil {
			return err
		}

		runner.rendered = append(runner.rendered, string(data))
	}

	return runner.Runner.Run(ctx, command, streams)
}

func TestTerraformRunReadsSecretsAndRendersValues(t *testing.T) {
	for _, args := range [][]string{
		{"terraform", "module", "apply", "--env", "dev", "main"},
		{"environment", "apply", "--env", "dev"},
	} {
		runner := &rendering{}
		directory := variablesProject(t)
		runner.path = filepath.Join(
			directory,
			".taito",
			"tmp",
			"rendered",
			"terraform-main-dev.tfvars.json",
		)

		var stdout, stderr bytes.Buffer

		app := &App{
			Stdin: strings.NewReader(
				"",
			),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}

		if err := run(context.Background(), app, args); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, stderr.String())
		}

		if len(runner.rendered) != 2 ||
			!strings.Contains(runner.rendered[1], `"url": "https://dev.example.com"`) ||
			!strings.Contains(runner.rendered[1], `"env": "dev"`) {
			t.Errorf("%v: rendered %q", args, runner.rendered)
		}

		if _, err := os.Stat(filepath.Join(directory, ".taito")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%v: the rendered file is left behind: %v", args, err)
		}

		for _, call := range runner.Calls {
			if call.Arguments[0] != "terraform" {
				continue
			}

			if !slices.Contains(call.Secrets, "TF_VAR_api_token=s3cret-value") ||
				!slices.Contains(call.Inherited, "TF_VAR_REPLICAS=1") ||
				!slices.Contains(call.Inherited, "TF_VAR_taito_env=dev") ||
				strings.Contains(call.String(), "s3cret-value") {
				t.Errorf(
					"%v: call %s, secrets %d, inherited %q",
					args,
					call.String(),
					len(call.Secrets),
					call.Inherited,
				)
			}
		}
	}
}

func TestConfigValidateWarnsAboutComposeVariablesThatNothingSets(t *testing.T) {
	directory := variablesProject(t)
	compose := "services:\n  web:\n    image: app:${IMAGE_TAG:-latest}\n    environment:\n" +
		"      A: ${DOMAIN}\n      B: ${TAITO_ENV}\n      C: ${NOT_SET}\n      D: ${DOCKER_HOST}\n" +
		"      E: ${TAITO_DATABASE_MAIN_HOST}\n      F: $ALSO_NOT_SET\n"

	if err := os.WriteFile(
		filepath.Join(directory, "docker-compose.yaml"),
		[]byte(compose),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
		Runner: &processtest.Runner{}, Dir: directory,
	}

	if err := run(context.Background(), app, []string{"config", "validate"}); err != nil {
		t.Fatal(err)
	}

	want := "docker-compose.yaml reads ALSO_NOT_SET, NOT_SET, which taito.yaml does not set for local: " +
		"define each under variables, or give it a default in the file, such as ${ALSO_NOT_SET:-}"

	if !strings.Contains(stderr.String(), want) {
		t.Errorf("stderr %q", stderr.String())
	}
}
