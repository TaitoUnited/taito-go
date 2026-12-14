package bridge

import (
	"bytes"
	"context"
	"encoding/base64"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// composeStep is a step of the acme-chat project in the local environment,
// where Go queues nothing for the host, so the steps run host scripts.
func composeStep(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner) {
	t.Helper()

	values := map[string]string{
		"taito_project": "acme-chat", "taito_env": "local", "taito_target_env": "local",
		"taito_containers": "server", "taito_targets": "admin client server",
	}

	maps.Copy(values, env)

	step, output, runner := testStep(t, values, args...)
	step.state = newChainState()

	return step, output, runner
}

// composeScripts are the scripts that the step ran on the host.
func composeScripts(runner *processtest.Runner) []string {
	var scripts []string

	for _, call := range runner.Calls {
		if len(call.Arguments) == 5 &&
			strings.Contains(call.Arguments[2], "taito::execute_on_host") {
			scripts = append(scripts, call.Arguments[4])
		}
	}

	return scripts
}

// assertScript checks that the step ran one host script with these lines.
func assertScript(t *testing.T, runner *processtest.Runner, lines ...string) {
	t.Helper()

	scripts := composeScripts(runner)

	if len(scripts) != 1 || len(runner.Calls) != 1 {
		t.Fatalf("ran %q", runner.Lines())
	}

	for _, line := range lines {
		if !strings.Contains(scripts[0], "\n  "+line+"\n") {
			t.Errorf("missing %q in %q", line, scripts[0])
		}
	}
}

const pod = `pod=$(docker container ls --format "table {{.Names}}" | grep -F -e acme-chat-server | grep -F -e - | head -n1)`

func TestComposeHostScriptsMatchTheBashHandlers(t *testing.T) {
	server := map[string]string{"taito_target": "server"}

	for _, test := range []struct {
		name  string
		env   map[string]string
		args  []string
		run   nativeHandler
		lines []string
	}{
		{"clean", nil, nil, (nativeStep).composeClean,
			[]string{"docker compose -f docker-compose.yaml down --rmi local --volumes --remove-orphans"}},
		{"clean:server", server, nil, (nativeStep).composeClean, []string{
			"docker compose -f docker-compose.yaml stop acme-chat-server",
			"docker compose -f docker-compose.yaml rm --force acme-chat-server",
			"docker compose -f docker-compose.yaml up --force-recreate --build --no-start acme-chat-server",
			"docker compose -f docker-compose.yaml start acme-chat-server",
		}},
		{"copy from:server", server, []string{"SOURCE PATH", "DESTPATH"}, composeCopy("copy-from"),
			[]string{pod, `docker cp "${pod:?container of the target is not running}":'SOURCE PATH' DESTPATH`}},
		{"copy to:server", server, []string{"1", "SOURCEPATH", "DEST*"}, composeCopy("copy-to"),
			[]string{strings.Replace(pod, "-e -", "-e -1", 1), `docker cp SOURCEPATH "${pod:?container of the target is not running}":'DEST*'`}},
		{"exec:server", server, []string{"echo", "it's"}, (nativeStep).composeExec,
			[]string{pod, `docker exec ${exec_opts} "${pod:?container of the target is not running}" echo 'it'\''s'`}},
		{"kill:server", server, nil, (nativeStep).composeKill, []string{pod, "docker kill \"${pod:?container of the target is not running}\""}},
		{"logs:server", server, nil, (nativeStep).composeLogs, []string{pod, "docker logs -f --tail 400 \"${pod:?container of the target is not running}\""}},
		{"restart", nil, nil, (nativeStep).composeRestart,
			[]string{"docker compose -f docker-compose.yaml stop", "dockerfile=Dockerfile docker compose -f docker-compose.yaml up"}},
		{"restart:server", server, nil, (nativeStep).composeRestart,
			[]string{"docker compose -f docker-compose.yaml restart acme-chat-server"}},
		{"run:server", server, []string{"command", "a b"}, (nativeStep).composeRun,
			[]string{"docker compose -f docker-compose.yaml run --no-deps --entrypoint command acme-chat-server 'a b'"}},
		{"shell:server", server, nil, (nativeStep).composeShell, []string{pod, "docker exec ${exec_opts} \"${pod:?container of the target is not running}\" /bin/sh"}},
		{"shell:server with docker_run", map[string]string{"taito_target": "server", "docker_run": "true"}, nil, (nativeStep).composeShell,
			[]string{"docker compose -f docker-compose.yaml run --no-deps --entrypoint /bin/sh acme-chat-server"}},
		{"start", nil, nil, (nativeStep).composeStart, []string{"dockerfile=Dockerfile docker compose -f docker-compose.yaml up"}},
		{"start --prod", nil, []string{"--prod"}, (nativeStep).composeStart,
			[]string{"dockerfile=Dockerfile.build docker compose -f docker-compose.yaml up"}},
		{"start -b", nil, []string{"-b"}, (nativeStep).composeStart,
			[]string{"dockerfile=Dockerfile docker compose -f docker-compose.yaml up --detach"}},
		{"start --background", nil, []string{"--background"}, (nativeStep).composeStart,
			[]string{"dockerfile=Dockerfile docker compose -f docker-compose.yaml up --detach"}},
		// Other options that contain -b do not detach.
		{"start --build", nil, []string{"--build"}, (nativeStep).composeStart,
			[]string{"dockerfile=Dockerfile docker compose -f docker-compose.yaml up"}},
		{"start --clean", nil, []string{"--clean"}, (nativeStep).composeStart, []string{
			"dockerfile=Dockerfile docker compose -f docker-compose.yaml up --force-recreate --build --remove-orphans --renew-anon-volumes"}},
		{"start:server", server, nil, (nativeStep).composeStart,
			[]string{"dockerfile=Dockerfile docker compose -f docker-compose.yaml start acme-chat-server"}},
		{"start:dev", map[string]string{"taito_env": "dev", "taito_target_env": "dev"}, nil, (nativeStep).composeStart,
			[]string{"dockerfile=Dockerfile docker compose -f docker-compose.yaml up --detach"}},
		{"status", nil, nil, (nativeStep).composeStatus, []string{"docker compose -f docker-compose.yaml ps"}},
		{"stop", nil, nil, (nativeStep).composeStop, []string{"docker compose -f docker-compose.yaml stop"}},
		{"stop:server", server, nil, (nativeStep).composeStop, []string{"docker compose -f docker-compose.yaml stop acme-chat-server"}},
		{"down", nil, nil, (nativeStep).composeDown, []string{"docker compose -f docker-compose.yaml down -v"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			step, _, runner := composeStep(t, test.env, test.args...)

			if err := test.run(step); err != nil {
				t.Fatal(err)
			}

			assertScript(t, runner, test.lines...)
		})
	}
}

func TestComposeStepsApplyToContainerTargets(t *testing.T) {
	for target, want := range map[string]bool{"": true, "server": true, "npm": false, "database": false} {
		step, _, _ := composeStep(
			t,
			map[string]string{"taito_target": target, "taito_targets": "server database npm"},
		)

		if composeCleanApplies(step) != want || noTargetOrOfType("container")(step) != want {
			t.Errorf("clean or restart of %q applies = %v", target, !want)
		}
	}

	step, _, _ := composeStep(
		t,
		map[string]string{"taito_target": "server", "taito_targets": "admin"},
	)

	if composeCleanApplies(step) {
		t.Error("clean applies to a target outside taito_targets")
	}

	step, _, _ = composeStep(t, nil)

	if ofType("container")(step) {
		t.Error("exec applies without a target")
	}
}

func TestComposeStartWithInitRunsInitOnTheHost(t *testing.T) {
	step, _, runner := composeStep(t, map[string]string{
		"taito_containers":           "server database",
		"taito_options":              "-v",
		"taito_command_root_context": "start",
	}, "--init", "-b")

	if err := step.composeStart(); err != nil {
		t.Fatal(err)
	}

	assertScript(
		t,
		runner,
		"init &",
		"dockerfile=Dockerfile docker compose -f docker-compose.yaml up --detach",
	)

	for _, want := range []string{"--filter name=acme-chat-database", "export taito_command_root_context=start", "taito -q -v init | cat"} {
		if !strings.Contains(composeScripts(runner)[0], want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestComposeRunsInCIWithTheGoClient(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		args []string
		run  nativeHandler
		want []string
	}{
		{nil, nil, (nativeStep).composeRestart,
			[]string{"docker compose -f docker-compose.yaml stop", "docker compose -f docker-compose.yaml up"}},
		{nil, []string{"--prod", "-b"}, (nativeStep).composeStart, []string{"docker compose -f docker-compose.yaml up --detach"}},
		{map[string]string{"taito_target": "server"}, []string{"1", "printf", "a *"}, (nativeStep).composeExec,
			[]string{"docker compose -f docker-compose.yaml exec --index 2 -T -- acme-chat-server printf 'a *'"}},
		{map[string]string{"taito_target": "server"}, []string{"command", "x"}, (nativeStep).composeRun,
			[]string{"docker compose -f docker-compose.yaml run --no-deps -T --entrypoint command -- acme-chat-server x"}},
		{map[string]string{"taito_target": "server"}, nil, (nativeStep).composeStatus,
			[]string{"docker compose -f docker-compose.yaml ps -- acme-chat-server"}},
		{nil, nil, (nativeStep).composeDown, []string{"docker compose -f docker-compose.yaml down --volumes"}},
		{map[string]string{"taito_databases": "database"}, nil, (nativeStep).recreateDatabases, []string{
			"docker compose -f docker-compose.yaml stop acme-chat-database",
			"docker compose -f docker-compose.yaml rm --force acme-chat-database",
			"docker compose -f docker-compose.yaml up --force-recreate --build --no-start acme-chat-database",
			"docker compose -f docker-compose.yaml start acme-chat-database",
		}},
	} {
		env := map[string]string{"taito_mode": "ci"}

		for name, value := range test.env {
			env[name] = value
		}

		step, _, runner := composeStep(t, env, test.args...)

		if err := test.run(step); err != nil {
			t.Fatal(err)
		}

		if got := runner.Lines(); !slices.Equal(got, test.want) {
			t.Errorf("ran %q, want %q", got, test.want)
		}
	}

	// Options that the Go client does not support run the host script.
	step, _, runner := composeStep(t, map[string]string{"taito_mode": "ci"}, "--init")

	if err := step.composeStart(); err != nil {
		t.Fatal(err)
	}

	if len(composeScripts(runner)) != 1 {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestComposeQueuesTheGoClientForTheHost(t *testing.T) {
	queue := filepath.Join(t.TempDir(), "queue")

	if err := os.WriteFile(queue, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	step, _, runner := composeStep(t, map[string]string{
		"taito_target":             "server",
		"taito_go_host_executable": "/usr/bin/taito-go",
		"taito_run_fg":             queue,
	}, "SOURCE", "DEST")

	if err := composeCopy("copy-to")(step); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(queue)

	if err != nil || len(runner.Calls) != 0 {
		t.Fatalf("ran %q, %v", runner.Lines(), err)
	}

	fields := strings.Fields(string(data))
	payload, err := base64.StdEncoding.DecodeString(strings.Trim(fields[len(fields)-1], "'"))

	if err != nil || fields[1] != "__taito_go_host" ||
		string(
			payload,
		) != `{"kind":"compose","action":"copy-to","service":"acme-chat-server","command":["SOURCE","DEST"]}` {
		t.Fatalf("queued %q (%s), %v", data, payload, err)
	}
}

func TestComposeStopRejectsDown(t *testing.T) {
	step, output, runner := composeStep(t, nil, "--down")

	if err := step.composeStop(); err == nil || len(runner.Calls) != 0 ||
		!strings.Contains(output.String(), "Run 'taito-go down' instead") {
		t.Fatalf("err %v, output %q, ran %q", err, output, runner.Lines())
	}
}

func TestComposeKillSkipsRemoteEnvironments(t *testing.T) {
	step, output, runner := composeStep(
		t,
		map[string]string{"taito_target": "server", "taito_env": "dev"},
	)

	if err := step.composeKill(); err != nil || len(runner.Calls) != 0 ||
		output.String() != "Please use restart instead of kill\n" {
		t.Fatalf("err %v, output %q, ran %q", err, output, runner.Lines())
	}
}

func TestComposeFileServesLocalServicesFromTheHost(t *testing.T) {
	t.Chdir(t.TempDir())

	write := func(name, content string) {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(
		"docker-compose.yaml",
		"services:\n  acme-chat-server:\n    image: server\n\n  acme-chat-client:\n    image: client\n"+
			"\n  acme-chat-ingress:\n    volumes:\n      - ./docker-nginx.conf:/etc/nginx/nginx.conf\n",
	)
	write(
		"docker-nginx.conf",
		"proxy_pass http://acme-chat-server:8080;\nproxy_pass http://acme-chat-client:8080;\n",
	)

	step, _, runner := composeStep(
		t,
		map[string]string{"docker_compose_local_services": "acme-chat-server:9000"},
	)

	if err := step.composeStatus(); err != nil {
		t.Fatal(err)
	}

	assertScript(t, runner, "docker compose -f docker-compose.yaml.tmp ps")

	yaml, _ := os.ReadFile("docker-compose.yaml.tmp")
	nginx, _ := os.ReadFile("docker-nginx.conf.tmp")

	if string(
		yaml,
	) != "services:\n  acme-chat-client:\n    image: client\n\n  acme-chat-ingress:\n    volumes:\n      - ./docker-nginx.conf.tmp:/etc/nginx/nginx.conf\n" ||
		string(
			nginx,
		) != "proxy_pass http://host.docker.internal:9000;\nproxy_pass http://acme-chat-client:8080;\n" {
		t.Fatalf("prepared %q and %q", yaml, nginx)
	}

	// Steps other than restart and run keep an existing copy.
	write("docker-compose.yaml.tmp", "kept")

	if file, err := step.composeFile(false); err != nil || file != "docker-compose.yaml.tmp" {
		t.Fatal(file, err)
	}

	if yaml, _ := os.ReadFile("docker-compose.yaml.tmp"); string(yaml) != "kept" {
		t.Fatalf("replaced the copy: %q", yaml)
	}
}

func TestComposeRecreatesTheLocalDatabases(t *testing.T) {
	step, output, runner := composeStep(t, map[string]string{"taito_env": "dev"})

	if err := step.recreateDatabases(); err != nil || len(runner.Calls) != 0 ||
		output.String() != "Skipping database create for remote environment\n" {
		t.Fatalf("err %v, output %q, ran %q", err, output, runner.Lines())
	}

	step, _, runner = composeStep(t, map[string]string{"taito_databases": "database report"})

	if err := step.recreateDatabases(); err != nil {
		t.Fatal(err)
	}

	if scripts := composeScripts(
		runner,
	); len(scripts) != 2 ||
		!strings.Contains(scripts[1], "start acme-chat-report\n") {
		t.Fatalf("ran %q", scripts)
	}
}

func TestComposeInitCleansOrWaitsForTheDatabases(t *testing.T) {
	var slept []time.Duration

	sleepFor = func(_ context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}

	t.Cleanup(func() { sleepFor = sleepContext })

	database := map[string]string{
		"taito_databases":            "database",
		"db_database_name":           "chat",
		"db_database_host":           "acme-chat-database",
		"taito_command_root_context": "init",
	}
	step, output, runner := composeStep(t, database, "--clean")

	if err := step.prepareDatabases(); err != nil {
		t.Fatal(err)
	}

	if len(runner.Calls) != 1 ||
		!strings.Contains(runner.Calls[0].Arguments[2], `taito::execute_on_host "$1"`) ||
		!strings.Contains(runner.Calls[0].Arguments[4], "rm --force acme-chat-database") ||
		!slices.Equal(slept, []time.Duration{15 * time.Second, 25 * time.Second}) ||
		output.String() != "Cleaning database container(s)\nWaiting for databases to start...\nDone waiting\n" {
		t.Fatalf("output %q, slept %v, ran %q", output, slept, runner.Lines())
	}

	step, output, runner = composeStep(t, database)

	if err := step.prepareDatabases(); err != nil || len(runner.Calls) != 0 ||
		output.String() != "Not cleaning database containers\n" {
		t.Fatalf("err %v, output %q, ran %q", err, output, runner.Lines())
	}

	database["taito_command_root_context"] = "start"
	slept = nil
	step, output, _ = composeStep(t, database)

	if err := step.prepareDatabases(); err != nil ||
		!slices.Equal(slept, []time.Duration{0, 15 * time.Second}) ||
		output.String() != "Waiting for databases to start...\nDone waiting\n" {
		t.Fatalf("err %v, output %q, slept %v", err, output, slept)
	}

	database["taito_env"] = "dev"
	step, output, _ = composeStep(t, database)

	if err := step.prepareDatabases(); err != nil || output.Len() != 0 {
		t.Fatalf("err %v, output %q", err, output)
	}
}

func TestComposeRestartTipsAndDatabaseEndpoint(t *testing.T) {
	step, output, _ := composeStep(t, nil)

	if err := step.printEnvRestartTip(); err != nil ||
		output.String() != "Restart not required for local environment\n" {
		t.Fatalf("err %v, output %q", err, output)
	}

	step, output, _ = composeStep(t, map[string]string{"taito_env": "dev"})

	if err := step.printEnvRestartTip(); err != nil ||
		!strings.Contains(output.String(), "$ taito-go restart:server\n") {
		t.Fatalf("err %v, output %q", err, output)
	}

	step, output, _ = composeStep(
		t,
		map[string]string{
			"database_port":          "5432",
			"database_external_port": "15432",
			"database_name":          "demo",
		},
	)

	if err := step.printComposeDatabase(); err != nil ||
		!strings.Contains(output.String(), "- port: 15432\n- database: demo") {
		t.Fatalf("err %v, output %q", err, output)
	}
}
