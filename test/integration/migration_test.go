//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// migrationConfig is the taito-config.sh of a small project of Taito CLI
// (Bash): Docker Compose in local, and a domain that differs by
// environment.
const migrationConfig = `#!/usr/bin/env bash
: "${taito_target_env:?}"
set -a
taito_version=1
taito_plugins="docker-compose:local docker"
taito_project=%s
taito_environments="dev"
taito_containers="server"
taito_domain=$taito_project-$taito_target_env.example.com
taito_greeting=hello
case $taito_env in
  local) taito_domain=localhost ;;
esac
`

const migrationComposeFile = `services:
  %[1]s-server:
    container_name: ${taito_project}-server
    image: busybox:1.37
    command: [sleep, infinity]
    working_dir: /work
    environment:
      COMMON_ENV: ${taito_env}
      COMMON_DOMAIN: ${taito_domain}
      GREETING: ${taito_greeting} from ${taito_project}
    volumes:
      - ./server:/work
    network_mode: none
    stop_signal: SIGKILL
`

// TestMigratedProjectRunsWithoutLegacy migrates a project of Taito CLI
// (Bash) and runs it with real Docker Compose: the taito.yaml has no
// legacy section, the Compose file reads the new names, and the short
// forms that the project used start it and run its test suites.
func TestMigratedProjectRunsWithoutLegacy(t *testing.T) {
	t.Parallel()

	name := fmt.Sprintf("migrated%d", os.Getpid())
	p := newProject(t, "")

	if err := os.Remove(p.root + "/taito.yaml"); err != nil {
		t.Fatal(err)
	}

	p.write("taito-config.sh", fmt.Sprintf(migrationConfig, name))
	p.write("docker-compose.yaml", fmt.Sprintf(migrationComposeFile, name))
	p.write("server/test-suites", "unit\napi\n")
	p.write("server/test.sh", "#!/bin/sh\necho \"suite $1 in $COMMON_ENV at $COMMON_DOMAIN\"\n")

	if err := os.Chmod(p.root+"/server/test.sh", 0o755); err != nil {
		t.Fatal(err)
	}

	p.dockerClient()

	// The project is not in Git here, so the edits need --allow-dirty.
	if out := p.taito("", "config", "migrate", "--no-user-config", "--write"); out.code == 0 ||
		!strings.Contains(out.stderr, "is not in a Git work tree") {
		t.Fatalf("migrate outside Git: exit status %d\n%s", out.code, out.stderr)
	}

	out := p.taito("", "config", "migrate", "--no-user-config", "--write", "--allow-dirty")

	if out.code != 0 {
		t.Fatalf("migrate: exit status %d\n%s", out.code, out.stderr)
	}

	config := p.read("taito.yaml")

	if strings.Contains(config, "legacy:") || !strings.Contains(config, "  greeting: hello\n") ||
		!strings.Contains(config, "      domain: localhost\n") {
		t.Fatalf("taito.yaml:\n%s", config)
	}

	compose := p.read("docker-compose.yaml")

	if strings.Contains(compose, "taito_") ||
		!strings.Contains(compose, "GREETING: ${greeting} from ${TAITO_PROJECT}") {
		t.Fatalf("docker-compose.yaml:\n%s", compose)
	}

	if out := p.taito("", "config", "validate"); out.code != 0 {
		t.Fatalf("validate: exit status %d\n%s", out.code, out.stderr)
	}

	// The check finds the same values on both sides.
	check := p.taito("", "config", "migrate", "--no-user-config", "--check")

	if text := ansi.ReplaceAllString(check.stdout, ""); check.code != 0 ||
		!strings.Contains(text, "Differences   none") {
		t.Fatalf("check: exit status %d\n%s%s", check.code, check.stdout, check.stderr)
	}

	t.Cleanup(func() {
		_ = exec.Command("docker", "rm", "--force", "--volumes", name+"-server").Run()
	})

	// The short forms of the Bash version run the migrated project.
	if out := p.taito("", "start", "--detach"); out.code != 0 {
		t.Fatalf("start: exit status %d\n%s", out.code, out.stderr)
	}

	got := p.ok("", "exec:server", "sh", "-c", `echo "$COMMON_ENV|$COMMON_DOMAIN|$GREETING"`)

	if strings.TrimSpace(got) != "local|localhost|hello from "+name {
		t.Fatalf("environment of the container: %q", got)
	}

	// util test of the Bash version ran the suites of server/test-suites in
	// the running container; the task test-server does.
	suites := p.taito("", "test:server")

	if suites.code != 0 ||
		!strings.Contains(suites.stdout, "suite unit in local at localhost") ||
		!strings.Contains(suites.stdout, "suite api in local at localhost") {
		t.Fatalf("test:server: exit status %d\n%s%s", suites.code, suites.stdout, suites.stderr)
	}

	// One suite, by its name.
	if one := p.ok("", "test:server", "api"); strings.Contains(one, "suite unit") ||
		!strings.Contains(one, "suite api") {
		t.Fatalf("test:server api: %s", one)
	}

	if out := p.taito("", "down"); out.code != 0 {
		t.Fatalf("down: exit status %d\n%s", out.code, out.stderr)
	}

	// Without the configuration of the Bash version the project still runs,
	// and validate has nothing left to report.
	if err := os.Remove(p.root + "/taito-config.sh"); err != nil {
		t.Fatal(err)
	}

	if out := p.taito("", "config", "validate"); out.code != 0 ||
		strings.Contains(out.stderr, "Taito CLI (Bash)") {
		t.Fatalf("validate after the migration: exit status %d\n%s", out.code, out.stderr)
	}

	if plan := p.ok("", "start", "--plan"); !strings.Contains(plan, "docker compose") {
		t.Fatalf("start --plan after the migration: %s", plan)
	}
}
