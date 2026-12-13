package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// remoteComposeConfig runs prod on a server and leaves dev without one.
const remoteComposeConfig = `version: 1
compose:
  files: [compose.yaml]
  targets:
    web: app
secrets:
  api-key:
    file: {path: secrets/prod/api-key.secret}
  db-password:
    file: {path: secrets/prod/db-password.secret}
deployments:
  workflows:
    app:
      - compose: up
    web:
      - compose: up
        services: [web, worker]
    remove:
      - compose: down
    info:
      - compose: status
  lifecycle:
    destroy: remove
    info: info
environments:
  dev: {}
  prod:
    compose:
      host: ssh://deploy@app1.example.com:2222
      files: [compose.yaml, compose.prod.yaml]
      projectName: acme-prod
      imageTagVariable: IMAGE_TAG
      secrets:
        directory: /srv/acme/secrets
`

// The values of the secret files of remoteComposeConfig.
const (
	apiKeyValue     = "api-key-value-not-to-print"
	dbPasswordValue = "db-password-value-not-to-print"
)

// invokeRemoteCompose runs taito in remoteComposeConfig with the secret
// files written and stdin a terminal unless it is not.
func invokeRemoteCompose(t *testing.T, terminal bool, stdin string, args ...string) result {
	t.Helper()

	return invokeRemoteComposeWith(t, &processtest.Runner{}, terminal, stdin, args...)
}

// invokeRemoteComposeWith is invokeRemoteCompose with runner.
func invokeRemoteComposeWith(t *testing.T, runner *processtest.Runner, terminal bool, stdin string, args ...string) result {
	t.Helper()

	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml":                        remoteComposeConfig,
		"secrets/prod/api-key.secret":       apiKeyValue,
		"secrets/prod/db-password.secret":   dbPasswordValue,
		"compose.yaml":                      "services: {}\n",
		"compose.prod.yaml":                 "services: {}\n",
		"secrets/prod/unrelated-file.taito": "",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(directory, name)), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return terminal }

	t.Cleanup(func() { stdinIsTerminal = previous })

	t.Setenv("TAITO_CONTEXT", "")
	t.Setenv("taito_mode", "")

	var stdout, stderr strings.Builder

	app := &App{Stdin: strings.NewReader(stdin), Stdout: &stdout, Stderr: &stderr, Runner: runner, Dir: directory}
	err := run(t.Context(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

// leaksSecret reports whether a secret value shows anywhere but on the
// stdin of a command: in arguments, environment, or output.
func leaksSecret(out result) bool {
	for _, value := range []string{apiKeyValue, dbPasswordValue} {
		if strings.Contains(out.stdout, value) || strings.Contains(out.stderr, value) ||
			out.err != nil && strings.Contains(out.err.Error(), value) {
			return true
		}

		for _, call := range out.runner.Calls {
			if strings.Contains(strings.Join(slices.Concat(call.Arguments, call.Environment, call.Inherited, call.Secrets), "\n"), value) {
				return true
			}
		}
	}

	return false
}

func TestComposeRunsOnTheHostOfTheEnvironment(t *testing.T) {
	// An inherited DOCKER_HOST and Docker context do not redirect it.
	t.Setenv("DOCKER_HOST", "tcp://elsewhere:2375")
	t.Setenv("DOCKER_CONTEXT", "other")
	// Nor do TLS settings, with which docker would fail before it connects.
	t.Setenv("DOCKER_TLS_VERIFY", "1")
	t.Setenv("DOCKER_CERT_PATH", "/missing")

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"status"}, "ps"},
		{[]string{"status", "web"}, "ps -- app"},
		// On a server the containers always run in the background.
		{[]string{"start"}, "up --detach"},
		{[]string{"restart"}, "stop"},
		{[]string{"stop", "web", "--yes"}, "stop app"},
		{[]string{"logs", "web"}, "logs --follow --tail 400 --index 1 -- app"},
		{[]string{"exec", "web", "env"}, "exec --index 1 -T -- app env"},
		{[]string{"run", "web", "env"}, "run --no-deps --rm -T --entrypoint env -- app"},
		{[]string{"shell", "web"}, "exec --index 1 -T -- app /bin/sh"},
		{[]string{"copy-to", "web", "a", "/b"}, "cp --index 1 -- "},
		{[]string{"copy-from", "web", "/a", "b"}, "cp --index 1 -- app:/a"},
	} {
		args := slices.Concat([]string{"compose", test.args[0], "--env", "prod"}, test.args[1:])
		out := invokeRemoteCompose(t, false, "", args...)

		if out.err != nil || len(out.runner.Calls) == 0 {
			t.Errorf("%q: error %v, calls %s", args, out.err, out.runner.Text())
			continue
		}

		call := out.runner.Calls[0]
		prefix := []string{"docker", "--host", "ssh://deploy@app1.example.com:2222", "compose", "--project-name", "acme-prod", "-f"}

		if !slices.Equal(call.Arguments[:len(prefix)], prefix) || !strings.Contains(call.String(), " "+test.want) {
			t.Errorf("%q: %s", args, call.String())
		}

		for _, name := range []string{"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"} {
			if !slices.Contains(call.Unset, name) {
				t.Errorf("%q: %s reaches docker", args, name)
			}
		}

		// The legacy variables are those of the environment, without a
		// legacy section none.
		if slices.Contains(call.Environment, "taito_env=local") {
			t.Errorf("%q: local variables: %q", args, call.Environment)
		}
	}

	// restart starts the containers in the background as well.
	out := invokeRemoteCompose(t, false, "", "compose", "restart", "--env", "prod")

	if len(out.runner.Calls) != 2 || !slices.Contains(out.runner.Calls[1].Arguments, "--detach") {
		t.Errorf("restart: %s", out.runner.Text())
	}

	// Local stays on the Docker engine of this computer, in the foreground,
	// with the settings of the shell.
	out = invokeRemoteCompose(t, false, "", "compose", "start")

	if out.err != nil || len(out.runner.Calls) != 1 || slices.Contains(out.runner.Calls[0].Arguments, "--host") ||
		slices.Contains(out.runner.Calls[0].Arguments, "--detach") || len(out.runner.Calls[0].Unset) != 0 {
		t.Errorf("local start: %v, %s", out.err, out.runner.Text())
	}
}

func TestComposePlanShowsTheHost(t *testing.T) {
	out := invokeRemoteCompose(t, false, "", "compose", "status", "--env", "prod", "--plan")

	if out.err != nil || len(out.runner.Calls) != 0 || !strings.Contains(out.stdout, "# Docker host") ||
		!strings.Contains(out.stdout, "ssh://deploy@app1.example.com:2222") {
		t.Fatalf("plan: %v\n%s", out.err, out.stdout)
	}

	out = invokeRemoteCompose(t, false, "", "compose", "status", "--env", "prod", "--plan", "--output", "json")

	var plan processPlan

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || plan.DockerHost != "ssh://deploy@app1.example.com:2222" {
		t.Fatalf("JSON plan: %v %+v\n%s", err, plan, out.stdout)
	}
}

func TestComposeOnAServerConfirmsDestructiveCommands(t *testing.T) {
	for _, args := range [][]string{
		{"down"}, {"down", "--volumes"}, {"recreate", "web"}, {"start", "--clean"}, {"restart", "--clean"},
		{"stop"}, {"stop", "web"},
	} {
		command := slices.Concat([]string{"compose", args[0], "--env", "prod"}, args[1:])

		// Without a terminal it needs --yes.
		out := invokeRemoteCompose(t, false, "", command...)

		if code, message := exitStatus(out.err); code != 2 || !strings.Contains(message, "pass --yes to confirm when stdin is not a terminal") ||
			len(out.runner.Calls) != 0 {
			t.Errorf("%q without a terminal: %v, calls %s", command, out.err, out.runner.Text())
		}

		// A declined prompt runs nothing.
		out = invokeRemoteCompose(t, true, "n\n", command...)

		if code, _ := exitStatus(out.err); code != 130 || len(out.runner.Calls) != 0 || !strings.Contains(out.stderr, "app1.example.com") {
			t.Errorf("%q declined: %v, stderr %q, calls %s", command, out.err, out.stderr, out.runner.Text())
		}

		// An accepted prompt and --yes run it.
		if out = invokeRemoteCompose(t, true, "y\n", command...); out.err != nil || len(out.runner.Calls) == 0 {
			t.Errorf("%q accepted: %v", command, out.err)
		}

		if out = invokeRemoteCompose(t, false, "", append(command, "--yes")...); out.err != nil || len(out.runner.Calls) == 0 {
			t.Errorf("%q --yes: %v", command, out.err)
		}

		// A plan asks nothing.
		if out = invokeRemoteCompose(t, false, "", append(command, "--plan")...); out.err != nil || len(out.runner.Calls) != 0 {
			t.Errorf("%q --plan: %v", command, out.err)
		}
	}

	// The question of stop names the server, and the service when one is
	// given.
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"compose", "stop", "--env", "prod"}, "Stop the containers of prod on ssh://deploy@app1.example.com:2222?"},
		{[]string{"compose", "stop", "--env", "prod", "web"}, "Stop the containers of web in prod on ssh://deploy@app1.example.com:2222?"},
	} {
		if out := invokeRemoteCompose(t, true, "n\n", test.args...); !strings.Contains(out.stderr+out.stdout, test.want) {
			t.Errorf("%q: question lacks %q:\n%s%s", test.args, test.want, out.stdout, out.stderr)
		}
	}

	// restart without --clean starts the containers again, so it does not
	// ask, as kubernetes restart and cloud-run restart do not.
	if out := invokeRemoteCompose(t, false, "", "compose", "restart", "--env", "prod"); out.err != nil || len(out.runner.Calls) != 2 {
		t.Errorf("restart: %v\n%s", out.err, out.runner.Text())
	}

	// Local commands never ask.
	for _, args := range [][]string{{"compose", "down"}, {"compose", "stop"}, {"compose", "stop", "web"}} {
		if out := invokeRemoteCompose(t, false, "", args...); out.err != nil || len(out.runner.Calls) != 1 {
			t.Errorf("local %q: %v", args, out.err)
		}
	}
}

func TestComposeHostValidation(t *testing.T) {
	for _, test := range []struct {
		config, want string
	}{
		{"compose:\n  host: ssh://deploy@app1\n", "set compose.host under environments.ENV.compose, not in the base settings"},
		{"environments:\n  local:\n    compose:\n      host: ssh://deploy@app1\n", "compose.host cannot be set for local"},
		{"environments:\n  prod:\n    compose:\n      host: tcp://app1:2375\n", "compose.host must be an SSH URL, ssh://[USER@]HOST[:PORT]; Taito reaches the Docker engine of a server over SSH only, not over tcp:// or unix://"},
		{"environments:\n  prod:\n    compose:\n      host: unix:///var/run/docker.sock\n", "not over tcp:// or unix://"},
		{"environments:\n  prod:\n    compose:\n      host: ssh://deploy:pw@app1\n", "must not hold a password"},
		{"environments:\n  prod:\n    compose:\n      host: ssh://-oProxyCommand=x\n", "invalid host name"},
		{"environments:\n  prod:\n    compose:\n      host: ssh://app1:99999\n", "invalid port"},
		{"environments:\n  prod:\n    compose:\n      host: ssh://app1/path\n", "without a path"},
		{"environments:\n  prod:\n    compose:\n      secrets: {directory: /srv/secrets}\n", "compose.secrets needs compose.host"},
		{"environments:\n  prod:\n    compose:\n      host: ssh://app1\n      secrets: {directory: srv/secrets}\n", "must be an absolute path on the server"},
		{"environments:\n  prod:\n    compose:\n      host: ssh://app1\n      secrets: {directory: /srv/secrets, names: [nope]}\n", `compose.secrets.names refers to unknown secret "nope"`},
	} {
		out := invoke(t, "version: 1\n"+test.config, "config", "validate")

		if out.err == nil || !strings.Contains(out.err.Error(), test.want) {
			t.Errorf("%s: %v", test.config, out.err)
		}
	}

	out := invoke(t, "version: 1\nenvironments:\n  prod:\n    compose:\n      host: ssh://[::1]:22\n", "config", "validate")

	if out.err != nil {
		t.Errorf("IPv6 host: %v", out.err)
	}
}

func TestComposeDeployStep(t *testing.T) {
	out := invokeRemoteCompose(t, false, "", "deploy", "--env", "prod", "--image-tag", "1.4.2", "app")

	if out.err != nil {
		t.Fatalf("deploy: %v\n%s", out.err, out.stderr)
	}

	lines := out.runner.Lines()

	// Two secrets, the pruning of old ones, pull and up.
	if len(lines) != 5 {
		t.Fatalf("calls:\n%s", out.runner.Text())
	}

	for index, name := range []string{"api-key", "db-password"} {
		call := out.runner.Calls[index]

		// ssh never asks: a deployment without a terminal fails instead of
		// waiting for a passphrase or a host key.
		if call.Arguments[0] != "ssh" || len(call.Arguments) != 11 ||
			!slices.Equal(call.Arguments[1:10], []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=15", "-p", "2222", "--", "deploy@app1.example.com"}) ||
			!strings.HasSuffix(call.Arguments[10], " sh '/srv/acme/secrets' '"+name+"'") ||
			!strings.Contains(call.Arguments[10], "umask 077") || !strings.Contains(call.Arguments[10], "chmod 600") {
			t.Errorf("secret %s: %q", name, call.Arguments)
		}
	}

	if out.runner.Inputs[0] != apiKeyValue || out.runner.Inputs[1] != dbPasswordValue {
		t.Errorf("secret values on stdin: %v", len(out.runner.Inputs))
	}

	if prune := out.runner.Calls[2].Arguments[10]; !strings.Contains(prune, ".taito-secrets") || !strings.HasSuffix(prune, ` sh '/srv/acme/secrets' 'api-key' 'db-password'`) {
		t.Errorf("prune: %q", prune)
	}

	pull, up := out.runner.Calls[3], out.runner.Calls[4]

	if !strings.HasSuffix(pull.String(), " pull") || !strings.HasSuffix(up.String(), " up --detach --remove-orphans --no-build") ||
		!slices.Contains(up.Environment, "IMAGE_TAG=1.4.2") || !slices.Contains(up.Arguments, "ssh://deploy@app1.example.com:2222") {
		t.Errorf("pull and up:\n%s\n%s %q", pull.String(), up.String(), up.Environment)
	}

	if leaksSecret(out) {
		t.Error("a secret value leaked")
	}

	// With --verbose the trace shows the commands, not the values.
	out = invokeRemoteCompose(t, false, "", "--verbose", "deploy", "--env", "prod", "app")

	if out.err != nil || !strings.Contains(out.stderr, "ssh") || leaksSecret(out) {
		t.Errorf("verbose: %v\n%s", out.err, out.stderr)
	}

	// Services select the services of up, by target name.
	out = invokeRemoteCompose(t, false, "", "deploy", "--env", "prod", "web")

	if lines := out.runner.Lines(); out.err != nil || len(lines) != 5 || !strings.HasSuffix(lines[3], "pull -- app worker") ||
		!strings.HasSuffix(lines[4], "up --detach --remove-orphans --no-build -- app worker") {
		t.Errorf("services: %v\n%s", out.err, out.runner.Text())
	}
}

func TestComposeDeployPlanListsSecretsWithoutValues(t *testing.T) {
	out := invokeRemoteCompose(t, false, "", "deploy", "--env", "prod", "--plan", "app")

	if out.err != nil || len(out.runner.Calls) != 0 || leaksSecret(out) {
		t.Fatalf("plan: %v\n%s", out.err, out.stdout)
	}

	for _, want := range []string{
		"# Docker host", "ssh://deploy@app1.example.com:2222",
		"api-key → /srv/acme/secrets/api-key (step 1, value not shown)",
		"db-password → /srv/acme/secrets/db-password (step 2, value not shown)",
		"docker --host ssh://deploy@app1.example.com:2222 compose --project-name acme-prod",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	out = invokeRemoteCompose(t, false, "", "deploy", "--env", "prod", "--plan", "--output", "json", "app")

	var plan processPlan

	if err := json.Unmarshal([]byte(out.stdout), &plan); err != nil || len(plan.Secrets) != 2 || plan.Secrets[1].Path != "/srv/acme/secrets/db-password" ||
		leaksSecret(out) {
		t.Fatalf("JSON plan: %v %+v", err, plan)
	}

	// The commands of copy-secrets alone.
	out = invokeRemoteCompose(t, false, "", "compose", "copy-secrets", "--env", "prod", "--plan")

	if out.err != nil || !strings.Contains(out.stdout, "api-key → /srv/acme/secrets/api-key") || strings.Contains(out.stdout, "compose --project-name") {
		t.Fatalf("copy-secrets plan: %v\n%s", out.err, out.stdout)
	}
}

func TestComposeCopySecrets(t *testing.T) {
	out := invokeRemoteCompose(t, false, "", "compose", "copy-secrets", "--env", "prod")

	if out.err != nil || len(out.runner.Calls) != 3 || out.runner.Inputs[0] != apiKeyValue || leaksSecret(out) {
		t.Fatalf("copy-secrets: %v\n%s", out.err, out.runner.Text())
	}

	// It needs --env, and an environment with compose.secrets.
	out = invokeRemoteCompose(t, false, "", "compose", "copy-secrets")

	if code, message := exitStatus(out.err); code != 2 || !strings.Contains(message, "needs an environment") {
		t.Errorf("without --env: %v", out.err)
	}

	// A secret that cannot be read stops the copy before the files that
	// follow it.
	directory := t.TempDir()
	config := strings.Replace(remoteComposeConfig, "secrets/prod/db-password.secret", "secrets/prod/missing.secret", 1)

	if err := os.WriteFile(filepath.Join(directory, "taito.yaml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(directory, "secrets", "prod"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(directory, "secrets", "prod", "api-key.secret"), []byte(apiKeyValue), 0o600); err != nil {
		t.Fatal(err)
	}

	runner := &processtest.Runner{}
	app := &App{Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard, Runner: runner, Dir: directory}

	err := run(t.Context(), app, []string{"compose", "copy-secrets", "--env", "prod"})

	if err == nil || !strings.Contains(err.Error(), `read secret "db-password" for /srv/acme/secrets/db-password`) || len(runner.Calls) != 1 {
		t.Errorf("missing secret: %v, calls %s", err, runner.Text())
	}
}

func TestComposeWorkflowSteps(t *testing.T) {
	// down asks for confirmation like any teardown step.
	out := invokeRemoteCompose(t, false, "", "environment", "destroy", "--env", "prod")

	if code, message := exitStatus(out.err); code != 2 || !strings.Contains(message, "pass --yes") || len(out.runner.Calls) != 0 {
		t.Errorf("destroy: %v", out.err)
	}

	out = invokeRemoteCompose(t, false, "", "environment", "destroy", "--env", "prod", "--yes")

	if out.err != nil || len(out.runner.Calls) != 1 || !strings.HasSuffix(out.runner.Calls[0].String(), "compose.prod.yaml down") {
		t.Errorf("destroy --yes: %v\n%s", out.err, out.runner.Text())
	}

	out = invokeRemoteCompose(t, false, "", "environment", "info", "--env", "prod")

	if out.err != nil || len(out.runner.Calls) != 1 || !strings.HasSuffix(out.runner.Calls[0].String(), " ps") {
		t.Errorf("info: %v\n%s", out.err, out.runner.Text())
	}

	// A dry run skips up: Compose has no preview of it.
	out = invokeRemoteCompose(t, false, "", "deploy", "--env", "prod", "--dry-run", "app")

	if out.err != nil || len(out.runner.Calls) != 0 || !strings.Contains(out.stderr, "Skipping step 1, compose up") {
		t.Errorf("dry run: %v\n%s", out.err, out.stderr)
	}

	// An environment without compose.host refuses the step.
	out = invokeRemoteCompose(t, false, "", "deploy", "--env", "dev", "app")

	if out.err == nil || !strings.Contains(out.err.Error(), `workflow "app" step 1: compose steps run in local, or in an environment with compose.host; `+
		"set environments.dev.compose.host to run Docker Compose on a server") || len(out.runner.Calls) != 0 {
		t.Errorf("dev: %v", out.err)
	}
}

func TestComposeStepValidation(t *testing.T) {
	for _, test := range []struct {
		step, want string
	}{
		{"{compose: restart}", `invalid Compose action "restart"`},
		{"{compose: up, action: apply}", "sets action for a Compose step"},
		{"{compose: down, services: [web]}", "lists services, which only a compose: up step takes"},
		{"{compose: up, helm: app}", "must select one Terraform module, Helm release, Compose action or task"},
		{"{compose: up, services: [web, web]}", "needs unique service names"},
	} {
		config := "version: 1\ndeployments:\n  workflows:\n    app:\n      - " + test.step + "\n"

		if out := invoke(t, config, "config", "validate"); out.err == nil || !strings.Contains(out.err.Error(), test.want) {
			t.Errorf("%s: %v", test.step, out.err)
		}
	}
}

func TestShortCommandsUseComposeOnAServer(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"status:prod"}, "ps"},
		{[]string{"restart:web:prod"}, "restart app"},
		{[]string{"logs:web:prod"}, "logs --follow"},
	} {
		out := invokeRemoteCompose(t, false, "", test.args...)

		if out.err != nil || len(out.runner.Calls) == 0 || !slices.Contains(out.runner.Calls[0].Arguments, "--host") ||
			!strings.Contains(out.runner.Calls[0].String(), test.want) {
			t.Errorf("%q: %v\n%s", test.args, out.err, out.runner.Text())
		}
	}

	// dev has no compose.host, kubernetes or cloudRun: nothing runs, on a
	// server or here.
	for _, args := range [][]string{{"status:dev"}, {"start:dev"}, {"down:dev"}, {"logs:web:dev"}, {"--env", "dev", "status"}} {
		if out := invokeRemoteCompose(t, false, "", args...); out.err == nil || len(out.runner.Calls) != 0 {
			t.Errorf("%q: %v\n%s", args, out.err, out.runner.Text())
		}
	}

	// down:prod and stop:prod change the containers on the server, so they
	// ask, and run with --yes.
	for _, args := range [][]string{{"down:prod"}, {"stop:prod"}, {"stop:web:prod"}} {
		if out := invokeRemoteCompose(t, false, "", args...); !strings.Contains(fmt.Sprint(out.err), "pass --yes") || len(out.runner.Calls) != 0 {
			t.Errorf("%q: %v\n%s", args, out.err, out.runner.Text())
		}

		if out := invokeRemoteCompose(t, false, "", append(args, "--yes")...); out.err != nil || len(out.runner.Calls) != 1 {
			t.Errorf("%q --yes: %v\n%s", args, out.err, out.runner.Text())
		}
	}

	if out := invokeRemoteCompose(t, false, "", "stop:web:prod", "--yes"); len(out.runner.Calls) != 1 ||
		!strings.Contains(out.runner.Calls[0].String(), " stop app") {
		t.Errorf("stop:web:prod: %s", out.runner.Text())
	}
}

func TestComposeSecretValuesStayOutOfErrors(t *testing.T) {
	// A failing ssh stops the copy with its own stderr; the value only
	// reached its stdin.
	runner := &processtest.Runner{}
	runner.On("ssh").Fails(1, "Permission denied (publickey).")

	out := invokeRemoteComposeWith(t, runner, false, "", "deploy", "--env", "prod", "app")

	var failure *process.Error

	if !errors.As(out.err, &failure) || len(runner.Calls) != 1 || leaksSecret(out) {
		t.Errorf("failing ssh: %v, calls %s", out.err, runner.Text())
	}

	// The same with --verbose, whose trace prints every command, for the
	// deployment and for copy-secrets, and for a failure after the first
	// value went out. Each value reaches only the stdin of its own ssh.
	for _, args := range [][]string{
		{"--verbose", "deploy", "--env", "prod", "app"},
		{"--verbose", "compose", "copy-secrets", "--env", "prod"},
		{"--verbose", "--plan", "deploy", "--env", "prod", "app"},
	} {
		for _, fails := range []int{0, 1, 2} {
			runner := &processtest.Runner{}

			// fails is the ssh call that fails, from 1; 0 fails none.
			if fails == 2 {
				runner.On("ssh").Once()
			}

			if fails > 0 {
				runner.On("ssh").Fails(255, "deploy@app1.example.com: Permission denied (publickey).")
			}

			out := invokeRemoteComposeWith(t, runner, false, "", args...)

			if leaksSecret(out) || fails > 0 && args[1] != "--plan" && out.err == nil {
				t.Errorf("%q, failing ssh %d: %v\n%s", args, fails, out.err, out.stderr)
			}

			for index, input := range runner.Inputs {
				if want := []string{apiKeyValue, dbPasswordValue, ""}; index < len(want) && input != want[index] {
					t.Errorf("%q: stdin %d is not the value of its secret", args, index)
				}
			}
		}
	}
}

func TestExplainShowsTheComposeHost(t *testing.T) {
	out := invokeRemoteCompose(t, false, "", "config", "explain", "--env", "prod")

	for _, want := range []string{
		"ssh://deploy@app1.example.com:2222", "api-key → /srv/acme/secrets/api-key", "db-password → /srv/acme/secrets/db-password",
		"  Compose       up web worker",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("explain lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	out = invokeRemoteCompose(t, false, "", "config", "explain", "--env", "dev")

	if out.err != nil || !strings.Contains(out.stdout, "not used in dev: set compose.host to run Compose on a server") {
		t.Errorf("dev: %v\n%s", out.err, out.stdout)
	}
}
