package compose

import (
	"context"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestPlan(t *testing.T) {
	project := Project{
		Directory: "/app",
		Name:      "demo",
		Files:     []string{"compose.yaml", "/abs/extra.yaml"},
	}
	base := "docker compose --project-name demo -f /app/compose.yaml -f /abs/extra.yaml "

	for _, test := range []struct {
		request  Request
		terminal bool
		want     string
	}{
		{Request{Action: "start", Detach: true}, false, base + "up --detach"},
		{Request{Action: "start", Clean: true}, false, base + "up --force-recreate --build --remove-orphans --renew-anon-volumes"},
		{Request{Action: "status", Service: "api"}, false, base + "ps -- api"},
		{Request{Action: "down", RemoveVolumes: true}, false, base + "down --volumes"},
		{Request{Action: "exec", Service: "api", Index: 1, Command: []string{"sh"}}, false, base + "exec --index 2 -T -- api sh"},
		{Request{Action: "exec", Service: "api", Command: []string{"sh"}}, true, base + "exec --index 1 -- api sh"},
		{Request{Action: "run", Service: "api", Command: []string{"npm run", "x"}}, true, base + "run --no-deps --rm --entrypoint ''\\''npm run'\\''' -- api x"},
		{Request{Action: "logs", Service: "api"}, false, base + "logs --follow --tail 400 --index 1 -- api"},
		{Request{Action: "restart"}, false, base + "stop\n" + base + "up"},
		// --build builds every image first; without it Compose builds the
		// missing ones on this computer.
		{Request{Action: "start", Build: true}, false, base + "up --build"},
		{Request{Action: "start", Clean: true, Build: true}, false, base + "up --force-recreate --build --remove-orphans --renew-anon-volumes"},
		{Request{Action: "clean", Service: "api"}, false,
			base + "stop api\n" + base + "rm --force api\n" + base + "up --force-recreate --build --no-start api\n" + base + "start api"},
	} {
		test.request.Project = project
		commands, err := test.request.Plan(test.terminal)

		if err != nil {
			t.Fatalf("%+v: %v", test.request, err)
		}

		lines := make([]string, len(commands))

		for i, command := range commands {
			lines[i] = process.QuoteArgs(command.Arguments)
		}

		if got := strings.Join(lines, "\n"); got != test.want {
			t.Errorf("%s:\n got  %s\n want %s", test.request.Action, got, test.want)
		}
	}
}

func TestPlanRejectsInvalidRequests(t *testing.T) {
	for _, request := range []Request{
		{Action: "exec", Service: "api"},
		{Action: "logs"},
		{Action: "logs", Service: "api", Command: []string{"x"}},
		{Action: "start", Service: "-rm"},
		{Action: "start", Service: "api", Detach: true},
		{Action: "unknown"},
	} {
		if _, err := request.Plan(false); err == nil {
			t.Errorf("%+v accepted", request)
		}
	}
}

func TestRunStopsAfterFailedStep(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("docker", "compose", "stop").Fails(1, "")
	err := Request{Action: "restart", Runner: runner}.Run(context.Background())

	if err == nil || len(runner.Calls) != 1 {
		t.Fatalf("error = %v after %d commands", err, len(runner.Calls))
	}
}

func TestPlanLabelsSteps(t *testing.T) {
	plan, err := Request{
		Action:  "restart",
		Project: Project{Name: "app", Files: []string{"a.yaml"}},
	}.Plan(
		false,
	)

	if err != nil {
		t.Fatal(err)
	}

	if got := process.Summary(plan[1]); got != "docker compose up" {
		t.Fatalf("summary %q", got)
	}
}

// TestPlanEnvironment checks that a clean start gets only the Dockerfile:
// docker compose v2 ignores the COMPOSE_HTTP_TIMEOUT of Compose v1.
func TestPlanEnvironment(t *testing.T) {
	plan, err := Request{Action: "start", Clean: true, Dockerfile: "Dockerfile.build"}.Plan(false)

	if err != nil {
		t.Fatal(err)
	}

	if got := plan[0].Environment; len(got) != 1 || got[0] != "dockerfile=Dockerfile.build" {
		t.Errorf("environment = %q; want only the dockerfile", got)
	}
}

// Every command of a plan gets the variables; plans print Variables and
// leave Inherited out.
func TestPlanVariables(t *testing.T) {
	variables := []string{"taito_env=local"}
	request := Request{
		Action:     "clean",
		Service:    "api",
		Dockerfile: "Dockerfile",
		Variables:  variables,
		Inherited:  []string{"taito_default_password=x"},
	}
	plan, err := request.Plan(false)

	if err != nil || len(plan) != 4 {
		t.Fatalf("plan %v, error %v", plan, err)
	}

	for _, command := range plan {
		got := strings.Join(command.Environment, " ")

		if got != "taito_env=local dockerfile=Dockerfile" ||
			len(command.Inherited) != 1 ||
			strings.Contains(command.String(), "taito_default_password") {
			t.Errorf("command %s, inherited %q", command, command.Inherited)
		}
	}

	if len(variables) != 1 || cap(variables) != 1 {
		t.Errorf("plan changed the variables of the request: %q", variables)
	}
}

func TestCheck(t *testing.T) {
	project := Project{Directory: "/app", Name: "demo", Files: []string{"compose.yaml"}}

	for _, test := range []struct {
		request Request
		checked bool
	}{
		{Request{Action: "start"}, true},
		{Request{Action: "start", Service: "api"}, false},
		{Request{Action: "restart"}, true},
		{Request{Action: "restart", Service: "api"}, false},
		{Request{Action: "clean", Service: "api"}, true},
		{Request{Action: "run", Service: "api", Command: []string{"sh"}}, true},
		{Request{Action: "deploy", Services: []string{"api"}}, true},
		{Request{Action: "status"}, false},
		{Request{Action: "down"}, false},
		{Request{Action: "exec", Service: "api", Command: []string{"sh"}}, false},
	} {
		test.request.Project = project
		test.request.Variables = []string{"taito_env=local"}
		test.request.Inherited = []string{"db_password=x"}
		check, ok := test.request.Check()

		if ok != test.checked {
			t.Errorf("%+v: checked %v", test.request, ok)
			continue
		}

		if !ok {
			continue
		}

		// The check sees the files and variables of the commands.
		got := process.QuoteArgs(check.Arguments)

		if got != "docker compose --project-name demo -f /app/compose.yaml config --quiet" ||
			strings.Join(check.Environment, " ") != "taito_env=local" ||
			len(check.Inherited) != 1 {
			t.Errorf("%s: %s %q", test.request.Action, got, check.Environment)
		}
	}
}

func TestUnsetVariables(t *testing.T) {
	stderr := `time="2026-12-13T11:29:34+02:00" level=warning msg="The \"UNSET_ONE\" variable is not set. Defaulting to a blank string."
WARN[0000] The "B_TWO" variable is not set. Defaulting to a blank string.
WARN[0000] The "B_TWO" variable is not set. Defaulting to a blank string.
something else
`

	if got := UnsetVariables([]byte(stderr)); strings.Join(got, ",") != "B_TWO,UNSET_ONE" {
		t.Errorf("unset %q", got)
	}

	if got := UnsetVariables(nil); got != nil {
		t.Errorf("none: %q", got)
	}
}

// Compose writes a secret from a variable into a container when it starts
// it, so start needs the values as up and run do, and the commands that
// use the containers as they are get none.
func TestPlanGivesSecretsToTheCommandsThatNeedThem(t *testing.T) {
	project := Project{Directory: "/work", SecretRefs: []string{"TAITO_SECRET_TOKEN=token"}}

	for action, want := range map[string]map[string]bool{
		"clean":  {"stop": false, "rm": false, "up": true, "start": true},
		"start":  {"start": true},
		"stop":   {"stop": false},
		"status": {"ps": false},
	} {
		plan, err := Request{Project: project, Action: action, Service: "api"}.Plan(false)

		if err != nil {
			t.Fatal(err)
		}

		for _, command := range plan {
			subcommand := strings.TrimPrefix(command.Label, "docker compose ")

			if got := len(command.SecretRefs) > 0; got != want[subcommand] {
				t.Errorf(
					"%s: %s has secrets: %v, want %v",
					action,
					subcommand,
					got,
					want[subcommand],
				)
			}
		}
	}
}
