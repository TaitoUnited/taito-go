package bridge

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSSHDatabaseProxyClosesTheTunnel(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(home, ".ssh", "config.taito"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"ssh_db_proxy":  "-L 0.0.0.0:${database_port}:db:5432 bastion",
		"database_port": "6000",
		"database_name": "app",
	}
	step, output, runner := testStep(t, env)
	step.streams.Stdin = strings.NewReader("\n")

	if err := step.sshDatabaseProxy(); err != nil {
		t.Fatal(err)
	}

	config := "-F" + filepath.Join(home, ".ssh", "config.taito")
	start, stop := runner.Calls[0].Arguments, runner.Calls[1].Arguments

	if !slices.Equal(start[:2], []string{"ssh", config}) ||
		!slices.Contains(start, "0.0.0.0:6000:db:5432") ||
		start[len(start)-1] != "bastion" ||
		!slices.Contains(stop, "exit") ||
		stop[len(stop)-1] != "bastion" {
		t.Fatalf("ran %q", runner.Lines())
	}

	if !strings.Contains(output.String(), "- port: 6000\n- database: app\n") {
		t.Fatalf("output %q", output.String())
	}
}

func TestSSHForwardProxiesStartOncePerChain(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("ssh_forward_for_db", "-L 5432:db:5432 bastion")
	t.Setenv("ssh_forward_for_redis", "-L 6379:redis:6379 bastion")
	t.Setenv("ssh_proxy_running", "false")

	env := func(name string) string {
		switch name {
		case "ssh_db_proxy_enabled", "taito_command_requires_db_proxy":
			return "true"
		case "taito_commands_only_chain":
			return "/plugins/postgres-db/db-connect-50"
		}

		return os.Getenv(name)
	}
	step, _, runner := testStep(t, nil)
	step.getenv = env

	if err := step.sshForwardProxies(); err != nil {
		t.Fatal(err)
	}

	if len(runner.Calls) != 1 ||
		runner.Lines()[0] != "ssh -4 -f -o ExitOnForwardFailure=yes -L 5432:db:5432 bastion sleep 5000" {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestSSHShellOpensTheHostDirectory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	step, _, runner := testStep(
		t,
		map[string]string{"taito_host": "app.example", "taito_host_dir": "/srv/app"},
	)

	if err := step.sshShell(); err != nil ||
		!slices.Equal(
			runner.Calls[0].Arguments,
			[]string{"ssh", "-t", "app.example", "cd /srv/app; bash"},
		) {
		t.Fatalf("shell: %v, %q", err, runner.Lines())
	}
}

func TestRemoteHostCommandRunsDockerCommandsOnTheHost(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	values := map[string]string{
		"taito_host":     "app.example",
		"taito_host_dir": "/srv/my app",
		"taito_env":      "dev",
		"taito_command":  "start",
	}
	getenv := env(values)

	command, ok, err := RemoteHostCommand(getenv, []string{"docker", "compose", "up", "-d"})
	want := []string{
		"ssh",
		"-t",
		"app.example",
		`bash -c 'cd '\''/srv/my app'\'' && if [ -f taito-config.sh ]; then . ./taito-config.sh; fi && docker compose up -d'`,
	}

	if !ok || err != nil || !slices.Equal(command.Arguments, want) {
		t.Fatalf("%v, %v: %q", ok, err, command.Arguments)
	}

	for name, value := range map[string]string{"taito_env": "local", "taito_command": "test", "taito_host": ""} {
		saved := values[name]
		values[name] = value

		if _, ok, _ := RemoteHostCommand(getenv, []string{"docker", "ps"}); ok {
			t.Errorf("%s=%s ran on the host", name, value)
		}

		values[name] = saved
	}

	if _, ok, _ := RemoteHostCommand(getenv, []string{"open", "https://example.com"}); ok {
		t.Error("ran a command without docker on the host")
	}

	values["taito_host_dir"] = ""

	if _, ok, err := RemoteHostCommand(getenv, []string{"docker", "ps"}); !ok || err == nil {
		t.Errorf("without a host directory: %v, %v", ok, err)
	}
}
