package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// composeServicesConfig has a database and two file secrets that
// compose.services gives to the services of the Compose file.
const composeServicesConfig = `version: 1
name: shop
databases:
  app:
    dialect: postgres
    host: database
    name: shop
    user: shop_app
    passwordSecret: db-password
    proxy:
      local:
        port: 6000
secrets:
  db-password:
    file: {path: secrets/local/db-password}
  api-key:
    file: {path: secrets/local/api-key}
compose:
  services:
    database:
      database: app
    server:
      secretFiles:
        DATABASE_PASSWORD: db-password
      secretRefs:
        API_KEY: api-key
tasks:
  seed:
    compose: {service: server}
    command: [node, seed.js]
  shell:
    compose: {service: server, exec: true}
    command: [sh]
`

func composeServicesFiles(config, compose string) map[string]string {
	return map[string]string{
		"taito.yaml":                config,
		"docker-compose.yaml":       compose,
		"secrets/local/db-password": "pw",
		"secrets/local/api-key":     "key-value",
	}
}

const composeServicesFile = "services:\n  database:\n    image: postgres\n  server:\n    image: app\n"

// generatedArguments are the -f options of a docker compose call, as
// file names.
func generatedArguments(command process.Command) []string {
	var files []string

	for index, argument := range command.Arguments {
		if argument == "-f" && index+1 < len(command.Arguments) {
			files = append(files, filepath.Base(command.Arguments[index+1]))
		}
	}

	return files
}

func TestComposeServicesPlan(t *testing.T) {
	got := invokeFiles(
		t,
		composeServicesFiles(composeServicesConfig, composeServicesFile),
		"compose", "start", "--detach", "--plan",
	)

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	for _, want := range []string{
		"compose-local.yaml ← compose.services of taito.yaml",
		"# Compose service  database: port 127.0.0.1:6000 → 5432; variables POSTGRES_DB, " +
			"POSTGRES_PASSWORD_FILE, POSTGRES_USER; secret file /run/secrets/db-password ← db-password",
		"# Compose service  server: secret file /run/secrets/DATABASE_PASSWORD ← db-password; " +
			"secret ref API_KEY → api-key",
		"TAITO_SECRET_API_KEY=***",
		"docker-compose.yaml -f ",
		"compose-local.yaml up --detach",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("no %q in plan:\n%s", want, got.stdout)
		}
	}

	if strings.Contains(got.stdout, "key-value") {
		t.Errorf("the plan shows a secret value:\n%s", got.stdout)
	}

	if len(got.runner.Calls) != 0 {
		t.Errorf("a plan ran %q", got.runner.Lines())
	}
}

func TestComposeServicesRun(t *testing.T) {
	got := invokeFiles(
		t,
		composeServicesFiles(composeServicesConfig, composeServicesFile),
		"compose", "start", "--detach",
	)

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	var up, check *process.Command

	for index, call := range got.runner.Calls {
		switch {
		case slices.Contains(call.Arguments, "up"):
			up = &got.runner.Calls[index]
		case slices.Contains(call.Arguments, "config"):
			check = &got.runner.Calls[index]
		}
	}

	if up == nil || check == nil {
		t.Fatalf("calls %q", got.runner.Lines())
	}

	want := []string{"docker-compose.yaml", "compose-local.yaml"}

	for _, call := range []*process.Command{up, check} {
		if files := generatedArguments(*call); !slices.Equal(files, want) {
			t.Errorf("files %q of %q, want %q", files, call.Arguments, want)
		}
	}

	// The command that creates containers gets the secret; the check
	// that only reads the files does not.
	if !slices.Contains(up.Secrets, "TAITO_SECRET_API_KEY=key-value") {
		t.Errorf("up got the secrets %d, want the API key", len(up.Secrets))
	}

	if len(check.Secrets) != 0 {
		t.Errorf("the check got %d secrets", len(check.Secrets))
	}

	// The generated file is gone after the command.
	generated := up.Arguments[slices.Index(up.Arguments, "up")-1]

	if _, err := os.Stat(generated); !os.IsNotExist(err) {
		t.Errorf("%s is left: %v", generated, err)
	}
}

func TestComposeServicesReadOnlyCommandReadsNoSecret(t *testing.T) {
	got := invokeFiles(
		t,
		composeServicesFiles(composeServicesConfig, composeServicesFile),
		"compose", "status",
	)

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	for _, call := range got.runner.Calls {
		if len(call.Secrets) != 0 || len(call.SecretRefs) != 0 {
			t.Errorf("%q got secrets", call.Arguments)
		}

		if slices.Contains(call.Arguments, "ps") &&
			!slices.Contains(generatedArguments(call), "compose-local.yaml") {
			t.Errorf("ps without the generated file: %q", call.Arguments)
		}
	}
}

func TestComposeServicesFindsTheDefaultFiles(t *testing.T) {
	files := composeServicesFiles(composeServicesConfig, composeServicesFile)
	files["compose.yaml"] = files["docker-compose.yaml"]
	files["compose.override.yaml"] = "services:\n  server:\n    environment: {DEBUG: '1'}\n"

	got := invokeFiles(t, files, "compose", "status", "--plan")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	// Docker Compose looks for no file once it gets one by name, so Taito
	// names the ones that it would have found.
	for _, want := range []string{"/compose.yaml -f ", "/compose.override.yaml -f ", "compose-local.yaml ps"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("no %q in plan:\n%s", want, got.stdout)
		}
	}

	if strings.Contains(got.stdout, "docker-compose.yaml") {
		t.Errorf("the plan names a file that Compose would not read:\n%s", got.stdout)
	}
}

func TestComposeServicesOverlapIsAnError(t *testing.T) {
	compose := "services:\n  database:\n    image: postgres\n    ports: ['6000:5432']\n" +
		"  server:\n    image: app\n    secrets: [DATABASE_PASSWORD]\n" +
		"secrets:\n  DATABASE_PASSWORD:\n    file: ./secrets/local/db-password\n"

	for _, args := range [][]string{
		{"config", "validate"}, {"compose", "status"}, {"compose", "start", "--plan"},
		{"task", "run", "seed"},
	} {
		got := invokeFiles(t, composeServicesFiles(composeServicesConfig, compose), args...)

		if got.err == nil {
			t.Fatalf("%q succeeded", args)
		}

		for _, want := range []string{
			"compose.services of taito.yaml and the Compose files do not fit together",
			"docker-compose.yaml: the service database publishes the port 5432, which compose.services.database publishes too",
			"docker-compose.yaml: the service server has the secret file /run/secrets/DATABASE_PASSWORD",
		} {
			if !strings.Contains(got.err.Error(), want) {
				t.Errorf("%q: no %q in %v", args, want, got.err)
			}
		}

		if len(got.runner.Calls) != 0 && args[0] != "config" {
			t.Errorf("%q ran %q", args, got.runner.Lines())
		}
	}
}

func TestComposeServicesMissingService(t *testing.T) {
	got := invokeFiles(
		t,
		composeServicesFiles(
			composeServicesConfig,
			"services:\n  database:\n    image: postgres\n",
		),
		"config",
		"validate",
	)

	if got.err == nil || !strings.Contains(
		got.err.Error(),
		"compose.services.server names the service server, which the Compose files do not define: docker-compose.yaml",
	) {
		t.Errorf("error %v", got.err)
	}
}

func TestComposeServicesAreOptional(t *testing.T) {
	config, _, _ := strings.Cut(composeServicesConfig, "  services:")
	config = strings.Replace(config, "compose:\n", "compose: {}\n", 1)

	got := invokeFiles(
		t,
		composeServicesFiles(config, composeServicesFile),
		"compose", "start", "--detach", "--plan",
	)

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	// Without compose.services Docker Compose finds its files itself,
	// and gets no file of Taito.
	if strings.Contains(got.stdout, " -f ") || strings.Contains(got.stdout, "Compose service") {
		t.Errorf("plan:\n%s", got.stdout)
	}
}

func TestComposeServicesAreNotUsedOnAServer(t *testing.T) {
	config := composeServicesConfig + "environments:\n  prod:\n    compose:\n" +
		"      host: ssh://deploy@server.example.com\n      files: [compose.prod.yaml]\n" +
		"    databases:\n      app:\n        host: db.example.com\n        proxy: null\n"
	files := composeServicesFiles(config, composeServicesFile)
	files["compose.prod.yaml"] = "services:\n  server:\n    image: app\n"

	got := invokeFiles(t, files, "compose", "status", "--env", "prod", "--plan")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	if strings.Contains(got.stdout, "compose-prod.yaml") ||
		strings.Contains(got.stdout, "Compose service") {
		t.Errorf("plan:\n%s", got.stdout)
	}

	got = invokeFiles(t, files, "config", "validate")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	if want := "compose.services is not used in prod"; !strings.Contains(got.stderr, want) {
		t.Errorf("no %q in:\n%s", want, got.stderr)
	}
}

func TestComposeServicesTask(t *testing.T) {
	files := composeServicesFiles(composeServicesConfig, composeServicesFile)

	got := invokeFiles(t, files, "task", "run", "seed")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	if len(got.runner.Calls) != 1 {
		t.Fatalf("calls %q", got.runner.Lines())
	}

	run := got.runner.Calls[0]

	if files := generatedArguments(run); !slices.Equal(
		files, []string{"docker-compose.yaml", "compose-local.yaml"},
	) {
		t.Errorf("files %q", files)
	}

	// A new container gets the secrets of the service.
	if !slices.Contains(run.Secrets, "TAITO_SECRET_API_KEY=key-value") {
		t.Errorf("run got %d secrets, want the API key", len(run.Secrets))
	}

	got = invokeFiles(t, files, "task", "run", "shell")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	// The container that runs has them already.
	if exec := got.runner.Calls[0]; len(exec.Secrets) != 0 ||
		!slices.Contains(generatedArguments(exec), "compose-local.yaml") {
		t.Errorf("exec %q with %d secrets", exec.Arguments, len(exec.Secrets))
	}
}

func TestComposeServicesValidation(t *testing.T) {
	tests := map[string]struct{ old, new, want string }{
		"an unknown secret": {
			"DATABASE_PASSWORD: db-password",
			"DATABASE_PASSWORD: missing",
			`compose.services.server refers to unknown secret "missing" for the file DATABASE_PASSWORD`,
		},
		"an unknown secret of a variable": {
			"API_KEY: api-key", "API_KEY: missing",
			`compose.services.server refers to unknown secret "missing" for API_KEY`,
		},
		"a variable name": {
			"API_KEY: api-key",
			"API-KEY: api-key",
			`compose.services.server.secretRefs entry "API-KEY" must be an environment variable name`,
		},
		"an unknown database": {
			"database: app", "database: other",
			`compose.services.database.database refers to unknown database "other"`,
		},
		"two services of one database": {
			"    server:\n", "    server:\n      database: app\n",
			`compose.services.server.database names "app", which the service database runs already`,
		},
		"variables without a database": {
			"    server:\n", "    server:\n      databaseVariables: false\n",
			"compose.services.server.databaseVariables needs database",
		},
		"a database on another computer": {
			"host: database",
			"host: db.example.com",
			`compose.services.database.database names "app", which is not on this computer in local`,
		},
		"a file name": {
			"DATABASE_PASSWORD: db-password",
			"dir/password: db-password",
			"compose.services.server needs a plain file name and a secret name in secretFiles entry",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			config := strings.Replace(composeServicesConfig, test.old, test.new, 1)

			if name == "a database on another computer" {
				config = strings.Replace(
					config,
					"    proxy:\n      local:\n        port: 6000\n",
					"",
					1,
				)
			}

			got := invokeFiles(
				t,
				composeServicesFiles(config, composeServicesFile),
				"config",
				"validate",
			)

			if got.err == nil || !strings.Contains(got.err.Error(), test.want) {
				t.Errorf("error %v, want %q", got.err, test.want)
			}
		})
	}
}

func TestComposeConfigCommand(t *testing.T) {
	got := invokeFiles(
		t,
		composeServicesFiles(composeServicesConfig, composeServicesFile),
		"compose", "config",
	)

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	if len(got.runner.Calls) != 1 {
		t.Fatalf("calls %q", got.runner.Lines())
	}

	call := got.runner.Calls[0]

	if call.Arguments[len(call.Arguments)-1] != "config" || len(call.Secrets) != 0 ||
		!slices.Contains(generatedArguments(call), "compose-local.yaml") {
		t.Errorf("call %q with %d secrets", call.Arguments, len(call.Secrets))
	}
}

func TestComposeSuggest(t *testing.T) {
	config, _, _ := strings.Cut(composeServicesConfig, "  services:")
	config = strings.Replace(config, "compose:\n", "compose: {}\n", 1)
	compose := `services:
  database:
    image: postgres
    ports:
      - "127.0.0.1:6000:5432"
      - "9000:9000"
    environment:
      POSTGRES_DB: shop
  server:
    image: app
    secrets:
      - DATABASE_PASSWORD
      - source: API_KEY
        target: api.key
      - OTHER
secrets:
  DATABASE_PASSWORD:
    file: ./secrets/${TAITO_ENV}/db-password
  API_KEY:
    file: secrets/local/api-key
  OTHER:
    file: ./other
`

	got := invokeFiles(t, composeServicesFiles(config, compose), "compose", "suggest")

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	want := `Add to taito.yaml
compose:
  services:
    database:
      database: app
      databaseVariables: false
    server:
      secretFiles:
        DATABASE_PASSWORD: db-password
        api.key: api-key

Remove from the Compose files
docker-compose.yaml:5  the port 6000 of the service database
docker-compose.yaml:12  the secret DATABASE_PASSWORD of the service server
docker-compose.yaml:13-14  the secret API_KEY of the service server
docker-compose.yaml:17-18  the secret DATABASE_PASSWORD under secrets
docker-compose.yaml:19-20  the secret API_KEY under secrets
`

	if !strings.HasPrefix(got.stdout, want) {
		t.Errorf("output:\n%s\nwant:\n%s", got.stdout, want)
	}

	if len(got.runner.Calls) != 0 {
		t.Errorf("suggest ran %q", got.runner.Lines())
	}

	got = invokeFiles(
		t,
		composeServicesFiles(config, "services:\n  web:\n    image: app\n"),
		"compose", "suggest",
	)

	if got.err != nil || !strings.HasPrefix(got.stdout, "Nothing to move") {
		t.Errorf("output %q, error %v", got.stdout, got.err)
	}
}

// suggestWrite runs compose suggest --write in a project with the files,
// and returns the result and the files as they are afterwards.
func suggestWrite(t *testing.T, files map[string]string) (result, map[string]string) {
	t.Helper()

	directory := t.TempDir()

	for name, content := range files {
		path := filepath.Join(directory, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr strings.Builder

	runner := &processtest.Runner{}
	app := &App{
		Stdin: strings.NewReader(
			"",
		),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(t.Context(), app, []string{"compose", "suggest", "--write"})
	after := map[string]string{}

	for name := range files {
		data, readErr := os.ReadFile(filepath.Join(directory, name))

		if readErr != nil {
			t.Fatal(readErr)
		}

		after[name] = string(data)

		if info, _ := os.Stat(filepath.Join(directory, name)); info.Mode().Perm() != 0o640 {
			t.Errorf("%s has the mode %v", name, info.Mode().Perm())
		}
	}

	return result{stdout.String(), stderr.String(), err, runner}, after
}

const suggestWriteCompose = `services:
  database:
    image: postgres
    ports:
      - "127.0.0.1:6000:5432"
  server:
    image: app
    secrets:
      - DATABASE_PASSWORD

secrets:
  DATABASE_PASSWORD:
    file: ./secrets/${TAITO_ENV}/db-password
`

func TestComposeSuggestWrite(t *testing.T) {
	config, _, _ := strings.Cut(composeServicesConfig, "  services:")
	config = strings.Replace(config, "compose:\n", "compose: {}\n", 1)

	got, files := suggestWrite(t, composeServicesFiles(config, suggestWriteCompose))

	if got.err != nil {
		t.Fatal(got.err, got.stderr)
	}

	if want := "Changed\ntaito.yaml  added compose.services\ndocker-compose.yaml  removed 7 lines\n"; !strings.HasPrefix(
		got.stdout,
		want,
	) {
		t.Errorf("output:\n%s", got.stdout)
	}

	if want := "compose:\n  services:\n    database:\n      database: app\n" +
		"    server:\n      secretFiles:\n        DATABASE_PASSWORD: db-password\n"; !strings.HasSuffix(
		files["taito.yaml"], want,
	) {
		t.Errorf("taito.yaml:\n%s", files["taito.yaml"])
	}

	if want := "services:\n  database:\n    image: postgres\n  server:\n    image: app\n"; files["docker-compose.yaml"] != want {
		t.Errorf("docker-compose.yaml:\n%s", files["docker-compose.yaml"])
	}

	// Nothing is left to move, and nothing to write.
	again := composeServicesFiles(files["taito.yaml"], files["docker-compose.yaml"])

	if got, files := suggestWrite(t, again); got.err != nil ||
		!strings.HasPrefix(
			got.stdout,
			"Nothing to move",
		) || files["taito.yaml"] != again["taito.yaml"] {
		t.Errorf("second run: %q, error %v", got.stdout, got.err)
	}
}

func TestComposeSuggestWritePutsTheFilesBack(t *testing.T) {
	// The server has a variable in both files, which the suggestion does
	// not resolve: the configuration would not be valid.
	config, _, _ := strings.Cut(composeServicesConfig, "    database:\n      database: app\n")
	config += "    server:\n      secretRefs:\n        API_KEY: api-key\n"
	compose := strings.Replace(suggestWriteCompose, "    image: app\n",
		"    image: app\n    environment:\n      API_KEY: other\n", 1)
	before := composeServicesFiles(config, compose)

	got, files := suggestWrite(t, before)

	if got.err == nil ||
		!strings.Contains(
			got.err.Error(),
			"changed nothing: the configuration would not be valid",
		) ||
		!strings.Contains(got.err.Error(), "the service server sets the variable API_KEY") {
		t.Fatalf("error %v", got.err)
	}

	for name, content := range before {
		if files[name] != content {
			t.Errorf("%s changed:\n%s", name, files[name])
		}
	}
}
