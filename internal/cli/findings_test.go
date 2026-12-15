package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

const findingsConfig = `version: 1
compose:
  projectName: demo
  files: [compose.yaml]
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    name: demo
    user: demo
    migrate:
      deploy: db-deploy
tasks:
  db-deploy:
    command: [./deploy.sh]
`

// db and env are the first words of short forms; alone, or with --help,
// they show the actions of their group.
func TestGroupWordsOfShortFormsShowHelp(t *testing.T) {
	for args, want := range map[string]string{
		"db --help": "Usage: taito-go database ACTION",
		"db":        "Usage: taito-go database ACTION",
		"env -h":    "Usage: taito-go environment ACTION",
	} {
		if out := invoke(t, findingsConfig, strings.Fields(args)...); out.err != nil ||
			!strings.Contains(out.stdout, want) {
			t.Errorf("%s: %v\n%s", args, out.err, out.stdout)
		}
	}

	if out := invoke(t, findingsConfig, "db", "bogus"); out.err == nil {
		t.Error("db bogus is not a command")
	}
}

// The options after -- go to the dump program, before the file.
func TestDatabaseDumpPassesOptions(t *testing.T) {
	out := invoke(t, findingsConfig,
		"database", "dump", "--plan", "app", "out.sql", "--", "--schema-only", "--no-owner")

	if out.err != nil || !strings.Contains(out.stdout, "-U demo --schema-only --no-owner -f ") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	if out := invoke(t, findingsConfig,
		"database", "dump", "--plan", "app", "out.sql", "extra"); out.err == nil {
		t.Error("an argument before -- is not an option of the dump program")
	}
}

// A task that the database names under migrate is what db deploy runs, so
// the short form does not hide it.
func TestMigrateTaskIsNotShadowed(t *testing.T) {
	if out := invoke(t, findingsConfig, "config", "validate"); out.err != nil ||
		strings.Contains(out.stderr, "db-deploy has the name of the short form") {
		t.Errorf("validate: %v\n%s", out.err, out.stderr)
	}

	other := strings.Replace(
		findingsConfig,
		"      deploy: db-deploy\n",
		"      deploy: other\n",
		1,
	) +
		"  other:\n    command: [./deploy.sh]\n"

	if out := invoke(t, other, "config", "validate"); out.err != nil ||
		!strings.Contains(out.stderr, "db-deploy has the name of the short form") {
		t.Errorf("a task that migrate does not name: %v\n%s", out.err, out.stderr)
	}
}

// start -b of the Bash version runs in the background.
func TestStartAcceptsTheBackgroundOption(t *testing.T) {
	out := invoke(t, findingsConfig, "start", "-b", "--plan")

	if out.err != nil || !strings.Contains(out.stdout, " up --detach") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}
}

// A build that is no release names the newest release of the release
// notes, whose image exists.
func TestToolsImageVersionOfADevelopmentBuild(t *testing.T) {
	if got := toolsImageVersion(); !releaseVersionPattern.MatchString(got) || got == "1.0.0" {
		t.Errorf("version %q", got)
	}
}

// A pull request environment with a database of its own and the users of
// dev drops the database and keeps the users.
func TestEnvironmentDestroyKeepsTheUsersOfAnotherEnvironment(t *testing.T) {
	const config = `version: 1
databases:
  main:
    dialect: postgres
    host: db.example.com
    name: shop_dev
    create: true
    roles:
      manager: {user: shop_dev, passwordEnv: MANAGER_PASSWORD}
      app: {user: shop_dev_app, passwordEnv: APP_PASSWORD}
tasks:
  noop: {command: ["true"]}
deployments:
  workflows:
    teardown:
      - task: noop
  lifecycle:
    destroy: teardown
environments:
  dev: {}
  stage:
    databases:
      main:
        name: shop_stage
        roles:
          manager: {user: shop_stage}
          app: {user: shop_stage_app}
  "pr-*":
    databases:
      main: {name: 'shop_pr_${env.suffix}'}
`

	args := []string{"environment", "destroy", "--databases", "--database-users", "--plan", "--env"}
	out := invoke(t, config, append(args, "pr-43")...)

	if out.err != nil || !strings.Contains(out.stdout, `DROP DATABASE IF EXISTS "shop_pr_43"`) ||
		strings.Contains(out.stdout, "DROP ROLE") ||
		!strings.Contains(flat(out.stderr), `Kept the users of database "shop_pr_43": dev, `) {
		t.Errorf("pr-43: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	out = invoke(t, config, append(args, "stage")...)

	if out.err != nil || !strings.Contains(out.stdout, `DROP DATABASE IF EXISTS "shop_stage"`) ||
		!strings.Contains(out.stdout, `DROP ROLE IF EXISTS "shop_stage_app"`) {
		t.Errorf("stage: %v\n%s%s", out.err, out.stdout, out.stderr)
	}
}

// A task gets its secrets under taito, which removes them from what the
// task writes to stderr: those of secretEnv, which the caller set, like
// the ones that taito reads.
func TestTaskSecretsStayOutOfDiagnostics(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "taito.yaml"), []byte(`version: 1
tasks:
  show:
    command: [sh, -c, 'echo "error $EXTERNAL_TOKEN" >&2']
    secretEnv: [EXTERNAL_TOKEN]
`), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("EXTERNAL_TOKEN", "external-dummy-value")

	replaced := false
	previous := execProcess
	execProcess = func(string, []string, []string) error {
		replaced = true

		return nil
	}

	defer func() { execProcess = previous }()

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
		Runner: process.Exec{}, Dir: directory,
	}

	if err := run(context.Background(), app, []string{"task", "run", "show"}); err != nil {
		t.Fatal(err, stderr.String())
	}

	if replaced || strings.Contains(stderr.String(), "external-dummy-value") ||
		!strings.Contains(stderr.String(), "error [secret]") {
		t.Errorf("replaced %t, stderr %q", replaced, stderr.String())
	}
}
