package cli

import (
	"strings"
	"testing"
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
