package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// remoteFixture has a target for every command that reaches a remote
// environment, in the base settings, as in a project migrated from the
// Bash version, whose base is the configuration of dev.
const remoteFixture = `version: 1
kubernetes:
  context: remote-ctx
  namespace: demo
  targets:
    web: {selector: app=web, controller: deployment/web}
    postgres: {selector: app=postgres}
cloudRun:
  project: demo-dev
  region: europe-north1
  targets:
    server: demo-server
images:
  app:
    bakeFile: docker-bake.hcl
    bakeTarget: app
    promote: {from: registry.example.com/app:dev, to: registry.example.com/app:prod}
deployments:
  terraform:
    app: {directory: infra, state: state.tfstate}
  helm:
    app: {name: demo, chart: charts/app, install: true}
  workflows:
    app:
      - helm: app
  lifecycle:
    apply: app
    destroy: app
    init: app
    output: app
    info: app
databases:
  cloud:
    dialect: postgres
    host: 127.0.0.1
    port: 5001
    name: demo
    proxy: {cloudSQL: {project: demo-dev, region: europe-north1, instance: demo}}
  kube:
    dialect: postgres
    host: 127.0.0.1
    port: 5002
    name: demo
    proxy: {kubernetes: {target: postgres, port: 5432}}
  tunnel:
    dialect: postgres
    host: 127.0.0.1
    port: 5432
    name: demo
    proxy: {ssh: {server: deploy@app1.example.com, port: 6432}}
  local:
    dialect: postgres
    host: database
    port: 5432
    name: demo
    proxy: {local: {port: 6000}}
  remote-password:
    dialect: postgres
    host: 127.0.0.1
    port: 5003
    name: demo
    passwordSecret: google-token
secrets:
  google-token: {google: {project: demo-dev, name: token}}
  kube-token: {kubernetes: {name: demo, key: TOKEN}}
  file-token: {file: {path: secrets/local/demo-local-token.secret}}
tasks:
  remote: {command: [printenv, TOKEN], secretRefs: {TOKEN: google-token}}
  local: {command: [printenv, TOKEN], secretRefs: {TOKEN: file-token}}
environments:
  dev:
    kubernetes:
      namespace: demo-dev
`

func TestCommandsWithoutEnvNeverReachARemoteProvider(t *testing.T) {
	// Each command is run with --plan, without --env, with --env local and
	// with --env dev. remote is the start of the error without --env, or
	// empty for a command that works in local.
	for _, test := range []struct {
		args   []string
		remote string
	}{
		{[]string{"deploy", "app"}, "deploy needs an environment; pass --env, as in taito-go deploy --env dev app"},
		{[]string{"environment", "apply"}, "environment apply needs an environment; pass --env, as in taito-go environment apply --env dev"},
		{[]string{"environment", "destroy"}, "environment destroy needs an environment"},
		{[]string{"environment", "down"}, "environment down needs an environment"},
		{[]string{"environment", "init"}, "environment init needs an environment"},
		{[]string{"environment", "output"}, "environment output needs an environment"},
		{[]string{"environment", "info"}, "environment info needs an environment"},
		{[]string{"terraform", "module", "plan", "app"}, "terraform module plan needs an environment"},
		{[]string{"terraform", "module", "apply", "app"}, "terraform module apply needs an environment"},
		{[]string{"helm", "upgrade", "app"}, "helm upgrade needs an environment"},
		{[]string{"helm", "history", "app"}, "helm history needs an environment"},
		{[]string{"helm", "rollback", "app", "3"}, "helm rollback needs an environment; pass --env, as in taito-go helm rollback --env dev app 3"},
		{[]string{"cloud-run", "status"}, "cloud-run status needs an environment"},
		{[]string{"cloud-run", "restart", "server"}, "cloud-run restart needs an environment"},
		{[]string{"cloud-run", "logs", "server"}, "cloud-run logs needs an environment"},
		{[]string{"cloud-run", "shell", "server"}, "cloud-run shell needs an environment"},
		{[]string{"kubernetes", "status"}, "kubernetes status needs an environment"},
		{[]string{"kubernetes", "logs", "web"}, "kubernetes logs needs an environment"},
		{[]string{"kubernetes", "shell", "web"}, "kubernetes shell needs an environment"},
		{[]string{"kubernetes", "exec", "web", "ls"}, "kubernetes exec needs an environment; pass --env, as in taito-go kubernetes exec --env dev web ls"},
		{[]string{"kubernetes", "restart", "web"}, "kubernetes restart needs an environment"},
		{[]string{"kubernetes", "scale", "web", "3"}, "kubernetes scale needs an environment"},
		{[]string{"image", "promote", "app"}, "image promote needs an environment"},
		{[]string{"image", "bake", "app"}, ""},
		{[]string{"secret", "read", "google-token"}, `secret "google-token" is stored in Google Secret Manager; pass --env to read it, as in taito-go secret read --env dev google-token`},
		{[]string{"secret", "read", "kube-token"}, `secret "kube-token" is stored in a Kubernetes secret; pass --env to read it`},
		{[]string{"secret", "write", "google-token"}, `secret "google-token" is stored in Google Secret Manager; pass --env to write it`},
		{[]string{"secret", "generate", "kube-token"}, `secret "kube-token" is stored in a Kubernetes secret; pass --env to write it`},
		{[]string{"secret", "read", "file-token"}, ""},
		{[]string{"secret", "write", "file-token"}, ""},
		{[]string{"database", "connect", "cloud"}, `database "cloud" is reached through a Cloud SQL proxy; pass --env to reach it, as in taito-go database connect --env dev cloud`},
		{[]string{"database", "dump", "kube", "out.sql"}, `database "kube" is reached through a Kubernetes proxy; pass --env to reach it`},
		{[]string{"database", "create", "cloud"}, `database "cloud" is reached through a Cloud SQL proxy`},
		{[]string{"database", "proxy", "cloud"}, `database "cloud" is reached through a Cloud SQL proxy`},
		{[]string{"database", "proxy", "kube"}, `database "kube" is reached through a Kubernetes proxy`},
		{[]string{"database", "connect", "tunnel"}, `database "tunnel" is reached through an SSH tunnel; pass --env to reach it, as in taito-go database connect --env dev tunnel`},
		{[]string{"database", "proxy", "tunnel"}, `database "tunnel" is reached through an SSH tunnel`},
		{[]string{"database", "connect", "remote-password"}, `secret "google-token" is stored in Google Secret Manager; pass --env to read it`},
		{[]string{"database", "connect", "local"}, ""},
		{[]string{"database", "proxy", "local"}, ""},
		{[]string{"task", "run", "remote"}, `resolve TOKEN for task "remote": secret "google-token" is stored in Google Secret Manager; pass --env to read it, as in taito-go task run --env dev remote`},
		{[]string{"task", "run", "local"}, ""},
	} {
		name := strings.Join(test.args, " ")
		plan := append([]string{test.args[0]}, test.args[1:]...)

		// --plan goes before the arguments that a command passes on.
		insert := func(options ...string) []string {
			words := map[string]int{"deploy": 1, "terraform": 3}[plan[0]]

			if words == 0 {
				words = 2
			}

			return append(append(append([]string{}, plan[:words]...), options...), plan[words:]...)
		}

		t.Run(name, func(t *testing.T) {
			out := invokeRemote(t, insert("--plan")...)
			code, message := 0, ""

			if out.err != nil {
				code, message = exitStatus(out.err)
			}

			if test.remote != "" &&
				(code != 2 || !strings.HasPrefix(message, test.remote) || len(out.runner.Calls) != 0) {
				t.Errorf("without --env: exit %d, %q, ran %q", code, message, out.runner.Text())
			}

			if test.remote == "" && strings.Contains(errorText(out.err), "pass --env") {
				t.Errorf("without --env: %q", message)
			}

			for _, env := range []string{"local", "dev"} {
				out := invokeRemote(t, insert("--env", env, "--plan")...)
				message := errorText(out.err)

				// Local refuses what it inherits from the base, which dev
				// shares: the secret in Google Secret Manager, and the
				// databases that dev reaches the same way.
				if env == "local" && inheritedByLocal[name] {
					if !strings.Contains(
						message,
						"which local inherits from the base settings like dev does",
					) ||
						len(out.runner.Calls) != 0 {
						t.Errorf("--env local: %q", message)
					}

					continue
				}

				if strings.Contains(message, "pass --env") {
					t.Errorf("--env %s: %q", env, message)
				}
			}
		})
	}
}

// inheritedByLocal are the commands of TestCommandsWithoutEnvNeverReachARemoteProvider
// that local refuses with --env: their secret or database is the same in
// dev. The Kubernetes ones differ, as dev has a namespace of its own.
var inheritedByLocal = map[string]bool{
	"secret read google-token": true, "secret write google-token": true,
	"database connect cloud": true, "database create cloud": true, "database proxy cloud": true,
	"database connect tunnel": true, "database proxy tunnel": true,
	"database connect remote-password": true, "task run remote": true,
}

// invokeRemote runs args in a copy of remoteFixture with the files that the
// plans need.
func invokeRemote(t *testing.T, args ...string) result {
	t.Helper()

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), remoteFixture)
	writeFile(t, filepath.Join(directory, "docker-bake.hcl"), "")

	if err := os.MkdirAll(filepath.Join(directory, "infra"), 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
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

// TestMigratedLocalNeverReachesTheBaseCluster adds Kubernetes and a
// deployment workflow to the base of a migrated taito.yaml, whose local
// sets them to null: --env local fails to plan, --env dev plans.
func TestMigratedLocalNeverReachesTheBaseCluster(t *testing.T) {
	const config = `version: 1
kubernetes:
  context: made-up-context
  namespace: demo-dev
deployments:
  helm:
    app: {name: demo, chart: charts/app, install: true}
  workflows:
    app:
      - helm: app
environments:
  dev: {}
  local:
    cloudRun: null # local does not use the base cloudRun; replace null with local settings to run it locally
    deployments: null # local does not use the base deployments; replace null with local settings to run it locally
    kubernetes: null # local does not use the base kubernetes; replace null with local settings to run it locally
`

	if out := invoke(t, config, "config", "validate"); out.err != nil {
		t.Fatalf("validate: %v", out.err)
	}

	out := invoke(t, config, "deploy", "--env", "local", "--plan", "app")

	if _, message := exitStatus(
		out.err,
	); !strings.HasPrefix(message, `configure deployment workflow "app" in `) ||
		len(out.runner.Calls) != 0 {
		t.Errorf("--env local: %q, ran %q", message, out.runner.Text())
	}

	out = invoke(t, config, "kubernetes", "status", "--env", "local", "--plan")

	if _, message := exitStatus(
		out.err,
	); !strings.HasPrefix(
		message,
		"configure kubernetes.context and kubernetes.namespace in ",
	) {
		t.Errorf("kubernetes --env local: %q", message)
	}

	out = invoke(t, config, "deploy", "--env", "dev", "--plan", "app")

	if out.err != nil || !strings.Contains(out.stdout, "--kube-context made-up-context") {
		t.Errorf("--env dev: %v\n%s", out.err, out.stdout)
	}
}

func TestEnvironmentErrorsComeAfterUnknownActions(t *testing.T) {
	out := invoke(t, remoteFixture, "kubernetes", "nope")

	if _, message := exitStatus(
		out.err,
	); !strings.Contains(
		message,
		`unknown kubernetes action "nope"`,
	) {
		t.Errorf("unknown action: %q", message)
	}

	// An undefined target fails with --env as it did; without it, the
	// environment is missing first.
	out = invoke(t, remoteFixture, "deploy", "--plan", "nope")

	if _, message := exitStatus(
		out.err,
	); !strings.Contains(
		message,
		"deploy needs an environment",
	) {
		t.Errorf("missing workflow: %q", message)
	}

	// A misplaced option of a command that passes its arguments on is
	// reported first.
	out = invoke(t, remoteFixture, "kubernetes", "exec", "web", "--env", "dev", "ls")

	if _, message := exitStatus(
		out.err,
	); !strings.Contains(
		message,
		"--env is passed on to the command",
	) {
		t.Errorf("misplaced --env: %q", message)
	}

	// The example names an environment of the project, dev or else the
	// first other than local.
	config := strings.Replace(remoteFixture, "  dev:\n", "  staging:\n", 1)
	out = invoke(t, config, "kubernetes", "status")

	if _, message := exitStatus(
		out.err,
	); !strings.Contains(
		message,
		"taito-go kubernetes status --env staging",
	) {
		t.Errorf("example: %q", message)
	}
}

func TestRemoteCommandHelpNamesEnv(t *testing.T) {
	for _, args := range [][]string{{"deploy", "--help"}, {"kubernetes", "status", "--help"}, {"helm", "upgrade", "--help"}} {
		out := invoke(t, "", args...)

		if out.err != nil || !strings.Contains(out.stdout, "It needs --env") {
			t.Errorf("%q: %v\n%s", args, out.err, out.stdout)
		}
	}
}

// errorText is the message of err, or empty without one.
func errorText(err error) string {
	if err == nil {
		return ""
	}

	return err.Error()
}

func TestSecretFileStoreWorksWithoutEnv(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), remoteFixture)

	call := func(stdin string, args ...string) result {
		var stdout, stderr bytes.Buffer

		runner := &processtest.Runner{}
		app := &App{
			Stdin:  strings.NewReader(stdin),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}
		err := run(context.Background(), app, args)

		return result{stdout.String(), stderr.String(), err, runner}
	}

	if out := call(
		"", "secret", "read", "file-token",
	); out.err == nil ||
		!strings.Contains(out.err.Error(), "taito-go secret write --create file-token") {
		t.Fatalf("missing: %v", out.err)
	}

	if out := call("s3cret", "secret", "write", "--create", "file-token"); out.err != nil {
		t.Fatal(out.err)
	}

	if out := call("", "secret", "read", "file-token"); out.err != nil || out.stdout != "s3cret" {
		t.Fatalf("read %q: %v", out.stdout, out.err)
	}

	// A task reads it as a secret ref; the plan names the file only.
	out := call("", "secret", "read", "--plan", "file-token")
	file := filepath.Join(directory, "secrets", "local", "demo-local-token.secret")

	if out.err != nil || !strings.Contains(out.stdout, file) ||
		strings.Contains(out.stdout, "s3cret") {
		t.Errorf("plan %q: %v", out.stdout, out.err)
	}

	out = call("", "secret", "generate", "--plan", "--output", "json", "file-token")

	if out.err != nil || !strings.Contains(out.stdout, `"operation":"generate"`) ||
		!strings.Contains(out.stdout, `"file":`) ||
		!strings.Contains(out.stdout, `"method":"string of 40 characters"`) {
		t.Errorf("json plan %q: %v", out.stdout, out.err)
	}

	if out := call(
		"", "secret", "generate", "file-token",
	); out.err == nil || !strings.Contains(out.err.Error(), "--replace") {
		t.Errorf("generate over a value: %v", out.err)
	}

	if out := call(
		"", "secret", "generate", "--replace", "--type", "string", "--verbose", "file-token",
	); out.err != nil || !strings.Contains(out.stderr, file) {
		t.Errorf("generate --replace: %q: %v", out.stderr, out.err)
	}
}

func TestValidateWarnsAboutSecretFilesThatGitDoesNotIgnore(t *testing.T) {
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), remoteFixture)

	for _, test := range []struct {
		status int
		warn   bool
	}{{0, false}, {1, true}, {128, false}} {
		var stdout, stderr bytes.Buffer

		runner := &processtest.Runner{}

		if test.status != 0 {
			runner.On("git", "check-ignore").Fails(test.status, "")
		}

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}

		if err := run(context.Background(), app, []string{"config", "validate"}); err != nil {
			t.Fatal(err)
		}

		warned := strings.Contains(
			stderr.String(),
			"Git does not ignore secrets/local/demo-local-token.secret",
		)

		if warned != test.warn ||
			runner.Text() != "git check-ignore --quiet -- secrets/local/demo-local-token.secret" {
			t.Errorf("exit %d: stderr %q, ran %q", test.status, stderr.String(), runner.Text())
		}

		if strings.Contains(stderr.String(), "commit it") {
			t.Errorf("suggests committing: %q", stderr.String())
		}
	}
}

func TestConfigExplainShowsTheSecretFile(t *testing.T) {
	out := invoke(t, remoteFixture, "config", "explain")

	if out.err != nil ||
		!strings.Contains(out.stdout, "file-token (file secrets/local/demo-local-token.secret)") {
		t.Errorf("explain %q: %v", out.stdout, out.err)
	}
}
