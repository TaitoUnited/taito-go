package cli

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// bashProject copies a project of Taito CLI (Bash) from the fixtures of
// internal/migration to a new Git repository with one commit, and returns
// its directory and a function that runs taito-go in it with real Bash
// and Git.
func bashProject(t *testing.T, name string) (string, func(args ...string) result) {
	t.Helper()

	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}

	directory, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	source := filepath.Join("..", "migration", "testdata", name)

	if err := os.CopyFS(directory, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}

	for _, rename := range [][2]string{{"gitignore", ".gitignore"}, {"github", ".github"}} {
		if err := os.Rename(
			filepath.Join(directory, rename[0]), filepath.Join(directory, rename[1]),
		); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}

	if err := os.RemoveAll(filepath.Join(directory, "golden")); err != nil {
		t.Fatal(err)
	}

	home := t.TempDir()
	t.Setenv("TAITO_HOME", home)
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")

	git := func(args ...string) {
		t.Helper()

		words := append(
			[]string{"git", "-c", "user.name=Test", "-c", "user.email=test@example.com"},
			args...,
		)
		command := process.New(directory, words...)

		if output, err := (process.Exec{}).Output(t.Context(), command, nil); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}

	git("init", "--quiet")
	git("add", "--all")
	git("commit", "--quiet", "--message", "base")

	return directory, func(args ...string) result {
		var stdout, stderr bytes.Buffer

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: process.Exec{},
			Dir:    directory,
		}
		err := run(t.Context(), app, args)

		return result{stdout.String(), stderr.String(), err, nil}
	}
}

// TestMigrateCleanProject follows the migration as the guide tells it: a
// dry run that changes nothing, a write that needs a clean work tree, the
// check, and a second run that keeps the taito.yaml and has nothing left
// to edit.
func TestMigrateCleanProject(t *testing.T) {
	directory, taito := bashProject(t, "pr-environments")
	target := filepath.Join(directory, project.ConfigName)
	list := filepath.Join(directory, filepath.FromSlash(project.ChecklistName))

	out := taito("config", "migrate", "--no-user-config")

	if report := flat(out.stderr); out.err != nil ||
		!strings.HasPrefix(out.stdout, "version: 1\nname: billing\n") ||
		strings.Contains(out.stdout, "legacy:") ||
		!strings.Contains(
			report,
			"taito.yaml not written: printed to stdout; pass --write to write it",
		) ||
		!strings.Contains(report, "File edits that --write makes (41)") ||
		!strings.Contains(
			report,
			"docker-compose-cicd.yaml:14 - file: ${DOCKER_HOST_PATH:-.}/tmp/secrets/"+
				"${taito_env}/${db_database_mgr_secret} + file: ${TAITO_SECRET_FILES}/db-mgr.password",
		) ||
		!strings.Contains(report, "Checklist (18)") {
		t.Fatalf("dry run: %v\n%s", out.err, out.stderr)
	}

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("the dry run wrote taito.yaml: %v", err)
	}

	// A change that is not committed stops the write.
	note := filepath.Join(directory, "NOTE")

	if err := os.WriteFile(note, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if out := taito("config", "migrate", "--no-user-config", "--write"); out.err == nil ||
		!strings.Contains(out.err.Error(), "the work tree has changes that are not committed") ||
		!strings.Contains(out.err.Error(), "--allow-dirty") {
		t.Fatalf("dirty work tree: %v", out.err)
	}

	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}

	// A checklist destination that is another file stops the write before
	// anything is written: neither taito.yaml nor an edit is left behind.
	if out := taito("config", "migrate", "--no-user-config", "--write",
		"--checklist", filepath.Join(directory, "docker-compose.yaml")); out.err == nil ||
		!strings.Contains(out.err.Error(), "not a checklist") {
		t.Fatalf("checklist over a project file: %v", out.err)
	}

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("the refused write left taito.yaml: %v", err)
	}

	unchanged := process.New(directory, "git", "status", "--porcelain")

	if output, err := (process.Exec{}).Output(t.Context(), unchanged, nil); err != nil ||
		len(output) != 0 {
		t.Fatalf("the refused write changed the work tree: %v\n%s", err, output)
	}

	out = taito("config", "migrate", "--no-user-config", "--write")

	if report := flat(out.stderr); out.err != nil || out.stdout != "" ||
		!strings.Contains(report, "File edits 41 lines in 8 files; review them with git diff") ||
		!strings.Contains(
			report,
			"Compare with the Bash version: taito-go config migrate --check",
		) {
		t.Fatalf("write: %v\n%s", out.err, out.stderr)
	}

	compose, err := os.ReadFile(filepath.Join(directory, "docker-compose.yaml"))

	if err != nil ||
		!strings.Contains(string(compose), "POSTGRES_DB: ${TAITO_DATABASE_DATABASE_NAME}") ||
		strings.Contains(string(compose), "taito_") {
		t.Fatalf("docker-compose.yaml: %v\n%s", err, compose)
	}

	checklist, err := os.ReadFile(list)

	if err != nil || !strings.Contains(string(checklist), "18 of 18 items are open") ||
		!strings.Contains(string(checklist), "git rm -r scripts/taito") {
		t.Fatalf("checklist: %v\n%s", err, checklist)
	}

	// The checklist is not committed: .gitignore has /.taito/tmp/.
	status := process.New(directory, "git", "status", "--porcelain")

	if output, err := (process.Exec{}).Output(t.Context(), status, nil); err != nil ||
		strings.Contains(string(output), ".taito") {
		t.Fatalf("git status: %v\n%s", err, output)
	}

	if out := taito("config", "validate"); out.err != nil ||
		!strings.Contains(
			out.stderr,
			"taito-config.sh, the configuration of Taito CLI (Bash), is still here",
		) {
		t.Fatalf("validate: %v\n%s", out.err, out.stderr)
	}

	out = taito("config", "migrate", "--no-user-config", "--check")

	if report := flat(out.stdout); out.err != nil ||
		!strings.Contains(report, "Environments dev, local, prod, pr-1") ||
		!strings.Contains(report, "Differences none") ||
		!strings.Contains(report, "No differences. 18 checklist items are open.") {
		t.Fatalf("check: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	// A value that taito.yaml changes is a difference, until it is accepted.
	data, err := os.ReadFile(target)

	if err != nil {
		t.Fatal(err)
	}

	changed := strings.Replace(
		string(data),
		"default_password: secret1234",
		"default_password: other",
		1,
	)
	changed = strings.Replace(
		changed,
		"domain: billing.example.com",
		"domain: billing.example.org",
		1,
	)

	if err := os.WriteFile(target, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}

	out = taito("config", "migrate", "--no-user-config", "--check")

	var status1 process.ExitStatus

	if report := flat(out.stdout); !errors.As(out.err, &status1) || status1 != 1 ||
		!strings.Contains(report, "prod/compose:docker-compose-cicd.yaml/domain") ||
		!strings.Contains(report, "billing.example.com") ||
		!strings.Contains(
			report,
			"prod/terraform:gcp/values.settings.services.server.env.COMMON_URL",
		) ||
		!strings.Contains(report, "local/compose:docker-compose.yaml/default_password") ||
		strings.Contains(report, "secret1234") {
		t.Fatalf("check with differences: %v\n%s", out.err, out.stdout)
	}

	if out := taito(
		"config", "migrate", "--no-user-config", "--check",
		"--accept", "*/default_password", "--accept", "prod/*",
	); out.err != nil || !strings.Contains(flat(out.stdout), "Differences none, and") {
		t.Fatalf("check with --accept: %v\n%s", out.err, out.stdout)
	}

	// A taito.yaml that lost its environments and its database differs: the
	// check compares what taito-config.sh had, not only what is left.
	if err := os.WriteFile(target, []byte("version: 1\nname: other\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	out = taito("config", "migrate", "--no-user-config", "--check")

	if report := flat(out.stdout); !errors.As(out.err, &status1) || status1 != 1 ||
		!strings.Contains(report, "prod/environments/prod") ||
		!strings.Contains(report, "dev/environments/dev") ||
		!strings.Contains(report, "local/databases/db_database_name") ||
		!strings.Contains(report, "local/project/name") {
		t.Fatalf("check of an emptied taito.yaml: %v\n%s", out.err, out.stdout)
	}

	if err := os.WriteFile(target, []byte(changed), 0o600); err != nil {
		t.Fatal(err)
	}

	// Marking a decision as done takes it off the list; an item about a
	// file stays until the file is fixed.
	marked := strings.Replace(
		string(checklist),
		"- [ ] `test-tasks` Run the test tasks",
		"- [x] `test-tasks` Run the test tasks",
		1,
	)
	marked = strings.Replace(
		marked,
		"- [ ] `call:.github/workflows/pipeline.yaml:deployment-verify`",
		"- [x] `call:.github/workflows/pipeline.yaml:deployment-verify`",
		1,
	)

	if err := os.WriteFile(list, []byte(marked), 0o600); err != nil {
		t.Fatal(err)
	}

	// The second write keeps the taito.yaml that was changed by hand.
	out = taito("config", "migrate", "--no-user-config", "--write", "--allow-dirty")

	if report := flat(out.stderr); out.err != nil ||
		!strings.Contains(report, "kept as it is; --force writes it again") ||
		!strings.Contains(report, "File edits none") ||
		!strings.Contains(report, "Checklist 17 items for you") {
		t.Fatalf("second write: %v\n%s", out.err, out.stderr)
	}

	if kept, err := os.ReadFile(target); err != nil || string(kept) != changed {
		t.Fatalf("the second write changed taito.yaml: %v", err)
	}

	if again, err := os.ReadFile(list); err != nil ||
		!strings.Contains(string(again), "- [x] ") ||
		!strings.Contains(string(again), "17 of 18 items are open") {
		t.Fatalf("checklist after marks: %v\n%s", err, again)
	}

	// Deleting the Bash configuration ends the migration.
	for _, name := range []string{"taito-config.sh", "scripts/taito"} {
		if err := os.RemoveAll(filepath.Join(directory, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}

	if out := taito("config", "validate"); out.err != nil ||
		strings.Contains(out.stderr, "Taito CLI (Bash)") {
		t.Fatalf("validate after the migration: %v\n%s", out.err, out.stderr)
	}

	if out := taito("config", "migrate", "--check"); out.err == nil ||
		!strings.Contains(out.err.Error(), "taito-config.sh") {
		t.Fatalf("check without taito-config.sh: %v", out.err)
	}
}

// TestMigrateOutsideGit refuses to edit project files where Git cannot
// undo the edits.
func TestMigrateOutsideGit(t *testing.T) {
	directory, taito := bashProject(t, "fullstack")

	if err := os.RemoveAll(filepath.Join(directory, ".git")); err != nil {
		t.Fatal(err)
	}

	if out := taito("config", "migrate", "--no-user-config", "--write"); out.err == nil ||
		!strings.Contains(out.err.Error(), "is not in a Git work tree") {
		t.Fatalf("outside Git: %v", out.err)
	}

	if _, err := os.Stat(filepath.Join(directory, project.ConfigName)); !os.IsNotExist(err) {
		t.Fatalf("taito.yaml was written: %v", err)
	}

	out := taito("config", "migrate", "--no-user-config", "--write", "--allow-dirty",
		"--checklist", filepath.Join(directory, "TODO.md"))

	if out.err != nil {
		t.Fatalf("--allow-dirty: %v\n%s", out.err, out.stderr)
	}

	if data, err := os.ReadFile(filepath.Join(directory, "TODO.md")); err != nil ||
		!strings.Contains(string(data), "Check the values of the Helm release with a plan") {
		t.Fatalf("--checklist: %v\n%s", err, data)
	}
}

// TestDeployShortFormSkipsLifecycleWorkflows runs the one workflow that
// is not the apply, down or destroy of the environment, as the deploy of
// the Bash version did.
func TestDeployShortFormSkipsLifecycleWorkflows(t *testing.T) {
	config := "version: 1\nname: orders\nkubernetes: {context: kube, namespace: orders}\n" +
		"deployments:\n  helm:\n    app: {chart: chart, name: orders, imageTagValue: tag}\n" +
		"  lifecycle: {down: down}\n  workflows:\n    deploy:\n      - helm: app\n" +
		"    down:\n      - helm: app\n        action: uninstall\nenvironments:\n  dev: {}\n"

	if out := invoke(t, config, "deployment-deploy:dev", "abc", "--plan"); out.err != nil ||
		!strings.Contains(out.stderr, "deploy --env dev --image-tag abc deploy --plan") {
		t.Fatalf("deploy: %v\n%s", out.err, out.stderr)
	}
}

// The check compares what taito-config.sh had: a section that taito.yaml
// lost, each pattern beside an environment with one of its names, and a
// taito-config.sh that was read in full only.
func TestMigrationCheckFindsWhatTaitoYAMLLost(t *testing.T) {
	directory, taito := bashProject(t, "pr-environments")
	target := filepath.Join(directory, "taito.yaml")

	if out := taito("config", "migrate", "--no-user-config", "--write"); out.err != nil {
		t.Fatalf("write: %v\n%s", out.err, out.stderr)
	}

	data, err := os.ReadFile(target)

	if err != nil {
		t.Fatal(err)
	}

	check := func(yaml string) (result, string) {
		t.Helper()

		if err := os.WriteFile(target, []byte(yaml), 0o600); err != nil {
			t.Fatal(err)
		}

		out := taito("config", "migrate", "--no-user-config", "--check")

		return out, flat(out.stdout)
	}

	var status process.ExitStatus

	// The links are gone from every environment.
	without := string(data)

	for _, links := range []string{
		"\nlinks:\n  app:\n    description: Application\n" +
			"    url: https://billing-dev.dev.example.com\n",
		"    links:\n      app:\n        url: https://billing-local.dev.example.com\n",
	} {
		if !strings.Contains(without, links) {
			t.Fatalf("the fixture has no %q", links)
		}

		without = strings.Replace(without, links, "", 1)
	}

	if strings.Contains(without, "links:") {
		without = regexp.MustCompile(`(?m)^    links:\n(      .*\n)+`).ReplaceAllString(without, "")
	}

	if out, report := check(without); !errors.As(out.err, &status) || status != 1 ||
		!strings.Contains(report, "link_urls") {
		t.Errorf("check without links: %v\n%s", out.err, out.stdout)
	}

	// An environment named pr-1 does not stand for the pattern pr-*: the
	// pattern is compared by another of its names.
	named := strings.Replace(string(data), "\n  dev: {}\n", "\n  dev: {}\n\n  pr-1: {}\n", 1)

	if _, report := check(named); !strings.Contains(report, "pr-2") {
		t.Errorf("check with a named pr-1 left the pattern out:\n%s", report)
	}

	// A taito-config.sh that stops early was not read in full.
	config := filepath.Join(directory, "taito-config.sh")
	script, err := os.ReadFile(config)

	if err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(config, append(script, "\nreturn 1\n"...), 0o600); err != nil {
		t.Fatal(err)
	}

	if out, report := check(string(data)); out.err == nil ||
		strings.Contains(report, "No differences") ||
		!strings.Contains(out.err.Error()+report, "ended with status 1") {
		t.Errorf("check of a taito-config.sh that fails: %v\n%s", out.err, out.stdout)
	}
}
