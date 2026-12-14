package cli

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// registryComposeConfig adds compose.registry to the prod of
// remoteComposeConfig.
var registryComposeConfig = strings.Replace(
	remoteComposeConfig,
	"      secrets:\n        directory: /srv/acme/secrets\n",
	"      secrets:\n        directory: /srv/acme/secrets\n"+
		"      registry: {server: registry.example.com, username: deploy, passwordSecret: api-key}\n",
	1,
)

// invokeRegistryCompose runs taito in registryComposeConfig.
func invokeRegistryCompose(t *testing.T, runner *processtest.Runner, args ...string) result {
	t.Helper()

	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml": registryComposeConfig, "secrets/prod/api-key.secret": apiKeyValue,
		"secrets/prod/db-password.secret": dbPasswordValue, "compose.yaml": "services: {}\n", "compose.prod.yaml": "services: {}\n",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(directory, name)), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The Docker configuration of the user, whose credential store would
	// hide the credentials of the registry.
	user := t.TempDir()
	t.Setenv("DOCKER_CONFIG", user)

	if err := os.WriteFile(
		filepath.Join(user, "config.json"),
		[]byte(`{"credsStore": "desktop"}`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv("TAITO_CONTEXT", "")

	var stdout, stderr strings.Builder

	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(t.Context(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

// The docker calls that may pull on the server get a Docker configuration
// of their own with the credentials of compose.registry, which Taito
// removes afterwards. The password never reaches arguments, environment,
// output or plans.
func TestComposeRegistry(t *testing.T) {
	for _, args := range [][]string{
		{"deploy", "--env", "prod", "app"},
		{"compose", "start", "--env", "prod"},
		{"compose", "recreate", "web", "--env", "prod", "--yes"},
	} {
		var configs []string

		runner := &processtest.Runner{}
		runner.On("docker", "--host").Respond = func(command process.Command) string {
			for _, entry := range command.Environment {
				if directory, found := strings.CutPrefix(entry, "DOCKER_CONFIG="); found {
					data, err := os.ReadFile(filepath.Join(directory, "config.json"))

					if err != nil {
						t.Errorf("%q: %v", args, err)
					}

					configs = append(configs, directory+"\n"+string(data))
				}
			}

			return ""
		}

		out := invokeRegistryCompose(t, runner, args...)

		if out.err != nil || len(configs) == 0 || leaksSecret(out) {
			t.Fatalf("%q: %v, %d configurations\n%s", args, out.err, len(configs), runner.Text())
		}

		for _, config := range configs {
			directory, data, _ := strings.Cut(config, "\n")

			var parsed struct {
				Auths      map[string]struct{ Auth string } `json:"auths"`
				CredsStore string                           `json:"credsStore"`
			}

			if err := json.Unmarshal([]byte(data), &parsed); err != nil {
				t.Fatal(err)
			}

			if auth, _ := base64.StdEncoding.DecodeString(
				parsed.Auths["registry.example.com"].Auth,
			); string(auth) != "deploy:"+apiKeyValue ||
				parsed.CredsStore != "" {
				t.Errorf("%q: configuration %s", args, data)
			}

			if _, err := os.Stat(directory); !os.IsNotExist(err) {
				t.Errorf("%q: %s is left behind: %v", args, directory, err)
			}
		}

		// The checks and Taito's own ssh get none.
		for _, call := range runner.Calls {
			if call.Arguments[0] == "ssh" || call.Label == "docker compose config" {
				if slices.ContainsFunc(
					call.Environment,
					func(entry string) bool { return strings.HasPrefix(entry, "DOCKER_CONFIG=") },
				) {
					t.Errorf("%q: %s gets the registry", args, call.Label)
				}
			}
		}
	}

	// Commands that start nothing on the server do not read the secret.
	runner := &processtest.Runner{}

	if out := invokeRegistryCompose(
		t, runner, "compose", "status", "--env", "prod",
	); out.err != nil ||
		slices.ContainsFunc(runner.Calls, func(call process.Command) bool {
			return slices.ContainsFunc(
				call.Environment,
				func(entry string) bool { return strings.HasPrefix(entry, "DOCKER_CONFIG=") },
			)
		}) {
		t.Errorf("status: %v\n%s", out.err, runner.Text())
	}

	// The plan names the registry, its user and secret, never the value.
	out := invokeRegistryCompose(
		t,
		&processtest.Runner{},
		"deploy",
		"--env",
		"prod",
		"--plan",
		"app",
	)

	if out.err != nil || !strings.Contains(out.stdout, "# Registry") ||
		!strings.Contains(
			out.stdout,
			"registry.example.com as deploy, password from secret api-key (value not shown)",
		) || leaksSecret(out) {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}
}

func TestValidateWarnsAboutComposeWithoutHost(t *testing.T) {
	out := invoke(
		t,
		"version: 1\ncompose: {files: [compose.yaml]}\nenvironments:\n  dev:\n    compose: {files: [compose.dev.yaml]}\n",
		"config",
		"validate",
	)

	if out.err != nil ||
		!strings.Contains(
			out.stderr,
			"environments.dev.compose has no effect without compose.host",
		) {
		t.Errorf("validate: %v\n%s", out.err, out.stderr)
	}
}

// recreate on a server replaces the container from the image of the server,
// and says so; with --build it builds there.
func TestComposeRecreateOnAServer(t *testing.T) {
	out := invokeRemoteCompose(t, true, "n\n", "compose", "recreate", "--env", "prod", "web")

	if !strings.Contains(
		out.stderr,
		"Replace the container of web in prod on ssh://deploy@app1.example.com:2222?",
	) {
		t.Errorf("question: %s", out.stderr)
	}

	out = invokeRemoteCompose(
		t,
		true,
		"n\n",
		"compose",
		"recreate",
		"--env",
		"prod",
		"--build",
		"web",
	)

	if !strings.Contains(out.stderr, "Rebuild and replace the container of web in prod") {
		t.Errorf("question with --build: %s", out.stderr)
	}

	out = invokeRemoteCompose(t, false, "", "compose", "recreate", "--env", "prod", "--yes", "web")

	if lines := out.runner.Lines(); out.err != nil || len(lines) != 4 ||
		!strings.HasSuffix(lines[2], "up --force-recreate --no-build --no-start app") {
		t.Errorf("recreate: %v\n%s", out.err, out.runner.Text())
	}
}
