package cli

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const taskServiceConfig = `version: 1
name: shop
compose:
  projectName: shop
  files: [compose.yaml]
secrets:
  token: {file: {path: secrets/token}}
  key: {file: {path: secrets/key}}
databases:
  database:
    dialect: postgres
    host: shop-database
    port: 5432
    name: shop_local
    user: shop
    passwordSecret: token
    migrate: {deploy: db-migrate, status: db-status, add: db-add}
tasks:
  test-server:
    description: Run the server tests
    compose:
      service: server-test
      files: [compose.test.yaml]
    command: [npm, run, test]
    secretRefs: {API_TOKEN: token}
    secretFiles: {token.txt: token, key.pem: key}
  shell:
    compose: {service: server, exec: true}
    command: [sh, -c]
  suite:
    compose: {service: suite}
  report:
    command: [./report]
    secretFiles: {token.txt: token}
  boxed:
    image: alpine:3
    command: [cat]
    secretFiles: {token.txt: token}
  db-migrate:
    compose: {service: server, exec: true}
    command: [npm, run, "db:migrate"]
  db-status:
    command: [./status]
  db-add:
    command: [./add]
environments:
  local:
    databases:
      database:
        proxy: {local: {port: 6000}}
  dev:
    databases:
      database:
        host: 127.0.0.1
        port: 5001
        name: shop_dev
        proxy: {cloudSQL: {project: acme, region: europe-north1, instance: db}}
`

func taskServiceProject(t *testing.T) string {
	t.Helper()
	t.Setenv("taito_mode", "")

	directory := t.TempDir()

	// The paths of the commands are those of the directory itself, not of a
	// link to it, such as /var on macOS.
	if resolved, err := filepath.EvalSymlinks(directory); err == nil {
		directory = resolved
	}

	writeFile(t, filepath.Join(directory, "taito.yaml"), taskServiceConfig)
	writeFile(t, filepath.Join(directory, "secrets", "token"), "t0ken")
	writeFile(t, filepath.Join(directory, "secrets", "key"), "k3y\n")

	return directory
}

// environmentOf returns the value of name in the environment of command,
// from the entries that are printed and those that are not.
func environmentOf(command process.Command, name string) (string, bool) {
	for _, entries := range [][]string{command.Secrets, command.Environment, command.Inherited} {
		for _, entry := range entries {
			if key, value, _ := strings.Cut(entry, "="); key == name {
				return value, true
			}
		}
	}

	return "", false
}

func TestTaskRunsInAComposeService(t *testing.T) {
	directory := taskServiceProject(t)

	// seen is what the task found in the directory of its secret files.
	seen := map[string]string{}

	var secretDirectory string

	out := runIn(t, directory, "", func(runner *processtest.Runner) {
		runner.On("docker", "compose").Respond = func(command process.Command) string {
			secretDirectory, _ = environmentOf(command, "TAITO_SECRET_FILES")
			info, _ := os.Stat(secretDirectory)

			if info != nil {
				seen["mode"] = info.Mode().Perm().String()
			}

			for _, name := range []string{"token.txt", "key.pem"} {
				data, _ := os.ReadFile(filepath.Join(secretDirectory, name))
				file, _ := os.Stat(filepath.Join(secretDirectory, name))
				seen[name] = string(data)

				if file != nil {
					seen[name+" mode"] = file.Mode().Perm().String()
				}
			}

			return ""
		}
	}, "task", "run", "test-server", "--", "--watch")

	if out.err != nil {
		t.Fatal(out.err)
	}

	if len(out.runner.Calls) != 1 {
		t.Fatalf("%d calls", len(out.runner.Calls))
	}

	call := out.runner.Calls[0]
	want := []string{
		"docker", "compose", "-f", filepath.Join(directory, "compose.test.yaml"),
		"run", "--rm", "-T", "-e", "TAITO_ENV", "-e", "TAITO_PROJECT", "-e", "API_TOKEN",
		"--", "server-test", "npm", "run", "test", "--", "--watch",
	}

	if !slices.Equal(call.Arguments, want) {
		t.Errorf("arguments:\n%q\nwant\n%q", call.Arguments, want)
	}

	// The task names its own files, so the project name of the environment
	// does not apply; the secret is in the environment, never an argument.
	if token, _ := environmentOf(call, "API_TOKEN"); token != "t0ken" ||
		strings.Contains(call.String(), "t0ken") {
		t.Errorf("secret: %q in %s", token, call.String())
	}

	if seen["token.txt"] != "t0ken" || seen["key.pem"] != "k3y\n" ||
		seen["mode"] != "-rwx------" || seen["token.txt mode"] != "-rw-------" {
		t.Errorf("secret files during the task: %v", seen)
	}

	// The files are gone once the task has ended.
	if _, err := os.Stat(
		secretDirectory,
	); secretDirectory == "" ||
		!errors.Is(err, os.ErrNotExist) {
		t.Errorf("secret directory %q after the task: %v", secretDirectory, err)
	}
}

func TestTaskSecretFilesAreRemovedWhenTheTaskFails(t *testing.T) {
	directory := taskServiceProject(t)

	var secretDirectory string

	out := runIn(t, directory, "", func(runner *processtest.Runner) {
		response := runner.On("./report")
		response.ExitCode = 7
		response.Respond = func(command process.Command) string {
			secretDirectory, _ = environmentOf(command, "TAITO_SECRET_FILES")

			return ""
		}
	}, "task", "run", "report")

	// The exit status is that of the task.
	var status interface{ ExitCode() int }

	if !errors.As(out.err, &status) || status.ExitCode() != 7 {
		t.Errorf("exit status: %v", out.err)
	}

	if _, err := os.Stat(
		secretDirectory,
	); secretDirectory == "" ||
		!errors.Is(err, os.ErrNotExist) {
		t.Errorf("secret directory %q after the failed task: %v", secretDirectory, err)
	}

	// A secret without a value fails the task before it starts, and leaves
	// no directory.
	if err := os.Remove(filepath.Join(directory, "secrets", "token")); err != nil {
		t.Fatal(err)
	}

	before, _ := filepath.Glob(filepath.Join(os.TempDir(), "taito-secrets-*"))
	out = runIn(t, directory, "", nil, "task", "run", "report")
	after, _ := filepath.Glob(filepath.Join(os.TempDir(), "taito-secrets-*"))

	if out.err == nil || len(out.runner.Calls) != 0 || len(after) > len(before) {
		t.Errorf(
			"missing secret: %v, %d calls, %d directories left",
			out.err,
			len(out.runner.Calls),
			len(after)-len(before),
		)
	}
}

func TestTaskComposeForms(t *testing.T) {
	directory := taskServiceProject(t)

	// exec runs in the running container of the Compose project of the
	// environment.
	out := runIn(t, directory, "", nil, "task", "run", "shell", "ls")
	want := []string{
		"docker",
		"compose",
		"--project-name",
		"shop",
		"-f",
		filepath.Join(directory, "compose.yaml"),
		"exec",
		"-T",
		"-e",
		"TAITO_ENV",
		"-e",
		"TAITO_PROJECT",
		"--",
		"server",
		"sh",
		"-c",
		"ls",
	}

	if out.err != nil || !slices.Equal(out.runner.Calls[0].Arguments, want) {
		t.Errorf("exec: %v\n%q", out.err, out.runner.Calls)
	}

	// Without a command, run starts the command of the service.
	out = runIn(t, directory, "", nil, "task", "run", "suite")

	if out.err != nil || !slices.Equal(out.runner.Calls[0].Arguments[6:], []string{
		"run", "--rm", "-T", "-e", "TAITO_ENV", "-e", "TAITO_PROJECT", "--", "suite",
	}) {
		t.Errorf("run without a command: %v\n%q", out.err, out.runner.Calls)
	}

	// Arguments replace the command of the service, each as it is: an image
	// with an entrypoint takes them.
	out = runIn(t, directory, "", nil, "task", "run", "suite", "--grep", "a b;date")

	if out.err != nil || !slices.Equal(out.runner.Calls[0].Arguments[6:], []string{
		"run", "--rm", "-T", "-e", "TAITO_ENV", "-e", "TAITO_PROJECT", "--", "suite",
		"--grep", "a b;date",
	}) {
		t.Errorf("run with arguments only: %v\n%q", out.err, out.runner.Calls)
	}

	// A container task gets the files on a read-only mount.
	out = runIn(t, directory, "", nil, "task", "run", "boxed", "/run/secrets/taito/token.txt")

	if out.err != nil {
		t.Fatal(out.err)
	}

	line := strings.Join(out.runner.Calls[0].Arguments, " ")

	if !strings.Contains(line, "target=/run/secrets/taito,readonly") ||
		!strings.Contains(line, "--env TAITO_SECRET_FILES=/run/secrets/taito") {
		t.Errorf("container task: %s", line)
	}

	// The plan creates no directory and reads no secret.
	out = runIn(t, directory, "", nil, "task", "run", "--plan", "test-server")

	for _, want := range []string{
		"# Compose service", "server-test", "$TAITO_SECRET_FILES/token.txt ← token",
		"TAITO_SECRET_FILES=***", "docker compose",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	if strings.Contains(out.stdout, "t0ken") || len(out.runner.Calls) != 0 {
		t.Errorf("the plan read a secret or ran a command:\n%s", out.stdout)
	}
}

func TestTaskComposeValidation(t *testing.T) {
	for name, config := range map[string]string{
		"image and compose":    "tasks: {x: {image: alpine, compose: {service: a}, command: [a]}}",
		"exec needs a command": "tasks: {x: {compose: {service: a, exec: true}}}",
		"no service":           "tasks: {x: {compose: {files: [a.yaml]}, command: [a]}}",
		"host needs a command": "tasks: {x: {description: a}}",
		"unknown secret":       "tasks: {x: {command: [a], secretFiles: {f: missing}}}",
		"file with a path":     "secrets: {s: {file: {path: s}}}\ntasks: {x: {command: [a], secretFiles: {a/b: s}}}",
		"unknown migrate task": "databases: {d: {dialect: postgres, host: h, name: n, migrate: {deploy: nope}}}",
		"unknown migrate command": "tasks: {t: {command: [a]}}\n" +
			"databases: {d: {dialect: postgres, host: h, name: n, migrate: {up: t}}}",
	} {
		if out := invoke(t, "version: 1\n"+config+"\n", "config", "validate"); out.err == nil {
			t.Errorf("%s: valid", name)
		}
	}
}

func TestDatabaseMigrateRunsTheTaskOfTheProject(t *testing.T) {
	directory := taskServiceProject(t)

	// In local the task runs in the service, which reaches the database at
	// its address inside the Compose network.
	out := runIn(t, directory, "", nil, "database", "migrate", "deploy", "database", "--verbose")

	if out.err != nil {
		t.Fatal(out.err)
	}

	call := out.runner.Calls[0]
	line := strings.Join(call.Arguments, " ")

	if !strings.HasSuffix(line, "-- server npm run db:migrate --verbose") ||
		!strings.Contains(line, "-e TAITO_DATABASE_HOST -e TAITO_DATABASE_PORT") ||
		!strings.Contains(line, "-e TAITO_DATABASE_PASSWORD -e TAITO_DATABASE_URL") {
		t.Errorf("arguments: %s", line)
	}

	for name, want := range map[string]string{
		"TAITO_DATABASE_DIALECT":  "postgres",
		"TAITO_DATABASE_HOST":     "shop-database",
		"TAITO_DATABASE_PORT":     "5432",
		"TAITO_DATABASE_NAME":     "shop_local",
		"TAITO_DATABASE_USER":     "shop",
		"TAITO_DATABASE_PASSWORD": "t0ken",
		"TAITO_DATABASE_URL":      "postgres://shop:t0ken@shop-database:5432/shop_local",
		"TAITO_ENV":               "local",
	} {
		if got, _ := environmentOf(call, name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}

	if strings.Contains(call.String(), "t0ken") {
		t.Errorf("the trace shows the password: %s", call.String())
	}

	// A host task connects to the published port.
	out = runIn(t, directory, "", nil, "database", "migrate", "status", "database")

	if port, _ := environmentOf(out.runner.Calls[0], "TAITO_DATABASE_PORT"); out.err != nil ||
		port != "6000" {
		t.Errorf("host task: %v, port %q", out.err, port)
	}

	// Add connects to nothing, and a command without a task or a Sqitch
	// directory tells what to configure.
	out = runIn(t, directory, "", nil, "database", "migrate", "add", "database", "users")

	if _, set := environmentOf(out.runner.Calls[0], "TAITO_DATABASE_HOST"); out.err != nil || set ||
		!slices.Equal(out.runner.Calls[0].Arguments, []string{"./add", "users"}) {
		t.Errorf("add: %v %q", out.err, out.runner.Calls)
	}

	out = runIn(t, directory, "", nil, "database", "migrate", "revert", "database")

	if out.err == nil || !strings.Contains(out.err.Error(), "migrate.revert") {
		t.Errorf("no task: %v", out.err)
	}

	// The plan of a remote database names the proxy and the variables, and
	// reads no password.
	out = runIn(
		t,
		directory,
		"",
		nil,
		"database",
		"migrate",
		"status",
		"--env",
		"dev",
		"--plan",
		"database",
	)

	for _, want := range []string{
		"# Proxy", "TAITO_DATABASE_HOST=127.0.0.1", "TAITO_DATABASE_PORT=5001",
		"TAITO_DATABASE_NAME=shop_dev", "TAITO_DATABASE_PASSWORD, TAITO_DATABASE_URL", "./status",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}

	if strings.Contains(out.stdout, "t0ken") {
		t.Errorf("the plan shows the password:\n%s", out.stdout)
	}
}
