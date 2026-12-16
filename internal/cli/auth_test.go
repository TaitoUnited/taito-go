package cli

import (
	"bytes"
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

const authConfig = `version: 1
images:
  server:
    promote:
      from: 123456789012.dkr.ecr.eu-north-1.amazonaws.com/demo/server:untested
      to: 123456789012.dkr.ecr.eu-north-1.amazonaws.com/demo/server:latest
databases:
  main:
    dialect: postgres
    host: 127.0.0.1
    name: demo
    user: demo
environments:
  dev:
    kubernetes:
      context: gke_demo-dev_europe-north1_common
      namespace: demo-dev
    databases:
      main:
        proxy:
          cloudSQL: {project: demo-dev, region: europe-north1, instance: common}
  test:
    kubernetes:
      context: office
      namespace: demo-test
`

const ecrToken = "ecr-password-0123456789"

// authRunner answers the checks of auth: only the ones in signedIn pass.
func authRunner(signedIn ...string) *processtest.Runner {
	runner := &processtest.Runner{}

	for _, check := range []string{
		"gcloud auth print-access-token",
		"gcloud auth application-default print-access-token",
		"kubectl config get-contexts",
		"aws sts get-caller-identity",
	} {
		if !slices.Contains(signedIn, check) {
			runner.On(strings.Fields(check)...).Fails(1, "not signed in")
		}
	}

	runner.On("aws", "ecr", "get-login-password").Returns(ecrToken + "\n")

	return runner
}

func TestAuthRunsTheStepsThatAreNotInOrder(t *testing.T) {
	runner := authRunner("gcloud auth print-access-token")
	out := invokeWith(t, runner, authConfig, "auth", "--env", "dev")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	want := []string{
		"gcloud auth print-access-token --quiet",
		"gcloud auth application-default print-access-token --quiet",
		"gcloud auth application-default login",
		"gcloud auth application-default set-quota-project demo-dev",
		"kubectl config get-contexts gke_demo-dev_europe-north1_common",
		"gcloud container clusters get-credentials common --project demo-dev --location europe-north1",
		"aws sts get-caller-identity",
		"aws sso login",
		"aws ecr get-login-password --region eu-north-1",
		"docker login --username AWS --password-stdin 123456789012.dkr.ecr.eu-north-1.amazonaws.com",
	}

	var got []string

	for _, call := range runner.Calls {
		got = append(got, strings.Join(call.Arguments, " "))
	}

	if !slices.Equal(got, want) {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// docker reads the password on stdin, and nothing prints it.
	if input := runner.Inputs[len(runner.Calls)-1]; input != ecrToken {
		t.Errorf("docker login read %q", input)
	}

	if strings.Contains(out.stdout+out.stderr, ecrToken) {
		t.Errorf("the output has the password:\n%s%s", out.stdout, out.stderr)
	}

	for _, line := range []string{
		"Google Cloud: in order",
		"Google Cloud application default credentials: done",
	} {
		if !strings.Contains(out.stdout, line) {
			t.Errorf("the output lacks %q:\n%s", line, out.stdout)
		}
	}
}

func TestAuthReset(t *testing.T) {
	runner := authRunner(
		"gcloud auth print-access-token",
		"gcloud auth application-default print-access-token",
		"kubectl config get-contexts",
		"aws sts get-caller-identity",
	)

	if out := invokeWith(t, runner, authConfig, "auth:dev", "--reset"); out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	text := runner.Text()

	for _, want := range []string{"gcloud auth login", "aws sso login", "get-credentials common"} {
		if !strings.Contains(text, want) {
			t.Errorf("--reset did not run %q:\n%s", want, text)
		}
	}

	if strings.Contains(text, "print-access-token") {
		t.Errorf("--reset checked a sign-in:\n%s", text)
	}
}

func TestAuthPlan(t *testing.T) {
	runner := authRunner()
	out := invokeWith(t, runner, authConfig, "auth", "--env", "dev", "--plan")

	if out.err != nil || len(runner.Calls) != 0 {
		t.Fatalf("%v, %d calls\n%s", out.err, len(runner.Calls), out.stderr)
	}

	for _, want := range []string{
		"gcloud auth login",
		"gcloud auth application-default set-quota-project demo-dev",
		"is skipped when gcloud auth print-access-token --quiet succeeds",
		"reads its password from the output of aws ecr get-login-password --region eu-north-1",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("the plan lacks %q:\n%s", want, out.stdout)
		}
	}
}

// A cluster whose context names no cloud is the person's to add.
func TestAuthReportsWhatItCannotDo(t *testing.T) {
	runner := authRunner("aws sts get-caller-identity")
	out := invokeWith(t, runner, authConfig, "auth", "--env", "test")

	if out.err == nil || !strings.Contains(out.err.Error(), "Kubernetes context office") {
		t.Fatalf("%v\n%s", out.err, out.stdout)
	}

	// The steps before it ran.
	if !strings.Contains(runner.Text(), "docker login") {
		t.Errorf("the registry step did not run:\n%s", runner.Text())
	}
}

func TestAuthRefusals(t *testing.T) {
	// Without an environment there is nothing to read the provider from.
	if out := invokeWith(t, authRunner(), authConfig, "auth"); out.err == nil ||
		!strings.Contains(out.err.Error(), "--env") {
		t.Errorf("without --env: %v", out.err)
	}

	// A registry that gives no password is not signed in to with an
	// empty one.
	runner := authRunner("aws sts get-caller-identity")
	runner.Responses = slices.DeleteFunc(
		runner.Responses,
		func(response *processtest.Response) bool {
			return slices.Equal(response.Prefix, []string{"aws", "ecr", "get-login-password"})
		},
	)

	if out := invokeWith(t, runner, authConfig, "auth", "--env", "test"); out.err == nil ||
		!strings.Contains(out.err.Error(), "printed no password") ||
		strings.Contains(runner.Text(), "docker login") {
		t.Errorf("an empty password: %v\n%s", out.err, runner.Text())
	}

	t.Setenv("taito_mode", "ci")

	runner = authRunner()

	if out := invokeWith(t, runner, authConfig, "auth", "--env", "dev"); out.err == nil ||
		!strings.Contains(out.err.Error(), "CI/CD") || len(runner.Calls) != 0 {
		t.Errorf("in CI/CD: %v, %d calls", out.err, len(runner.Calls))
	}
}

func TestDoctorReportsSignIns(t *testing.T) {
	runner := authRunner("gcloud auth print-access-token")
	out := invokeWith(t, runner, authConfig, "doctor", "--strict", "--env", "dev")

	for _, want := range []string{
		"Sign-in  Google Cloud\n",
		"Google Cloud application default credentials: not in order; run 'taito-go auth --env dev'",
	} {
		if !strings.Contains(strings.Join(strings.Fields(out.stdout), " "),
			strings.Join(strings.Fields(want), " ")) {
			t.Errorf("doctor lacks %q:\n%s", want, out.stdout)
		}
	}

	// Without --strict doctor runs no tool.
	runner = authRunner()

	if out := invokeWith(t, runner, authConfig, "doctor", "--env", "dev"); strings.Contains(
		out.stdout, "Sign-in",
	) || len(runner.Calls) != 0 {
		t.Errorf("doctor ran %d tools:\n%s", len(runner.Calls), out.stdout)
	}

	// A pipeline may run doctor before it signs in.
	t.Setenv("taito_mode", "ci")

	if out := invokeWith(
		t,
		authRunner(),
		authConfig,
		"doctor",
		"--strict",
		"--env",
		"dev",
	); strings.Contains(
		out.stdout,
		"Sign-in",
	) {
		t.Errorf("doctor checks sign-ins in CI/CD:\n%s", out.stdout)
	}
}

// In a terminal the plan is made to read: the settings under a heading,
// the directory once, the steps numbered and each note below its step.
func TestAuthPlanInATerminal(t *testing.T) {
	out := invokeInTerminal(t, authConfig, "auth", "--env", "dev", "--plan")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	text := stripStyles(out.stdout)

	for _, want := range []string{
		"Plan\n",
		" Directory ",
		" 1. gcloud auth login\n",
		" skipped when gcloud auth print-access-token --quiet succeeds; --reset runs it anyway\n 2. ",
		" 3. gcloud auth application-default set-quota-project demo-dev\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("the plan lacks %q:\n%s", want, text)
		}
	}

	for _, unwanted := range []string{"# ", "cd ", "gcloud auth login is skipped"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("the plan has %q:\n%s", unwanted, text)
		}
	}
}

// In a terminal an empty line sets the note of a short form apart from
// the plan; in a pipe, where the two are separate streams, there is none.
func TestShortFormNoteIsSetApartFromThePlan(t *testing.T) {
	terminal := invokeInTerminal(t, authConfig, "auth:dev", "--plan")

	if text := stripStyles(terminal.stderr); !strings.HasSuffix(text, "--plan\n\n") {
		t.Errorf("in a terminal: %q", text)
	}

	// The command that the form stands for is in the accent colour.
	var stderr bytes.Buffer

	writer := ui.Colours(&stderr)
	app := shortApp(t, authConfig)
	app.Stdout, app.Stderr, app.Runner = io.Discard, writer, authRunner()

	if err := run(context.Background(), app, []string{"auth:dev", "--plan"}); err != nil ||
		!strings.Contains(stderr.String(), "\x1b[36mtaito-go auth --env dev --plan\x1b[m") {
		t.Errorf("the note: %v, %q", err, stderr.String())
	}

	piped := invoke(t, authConfig, "auth:dev", "--plan")

	if !strings.HasSuffix(piped.stderr, "--plan\n") || strings.HasSuffix(piped.stderr, "\n\n") {
		t.Errorf("in a pipe: %q", piped.stderr)
	}
}
