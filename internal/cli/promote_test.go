package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

const promoteConfig = `version: 1
links:
  app:
    url: http://localhost:8080
environments:
  dev:
    branch: dev
  prod:
    branch: main
    links:
      app:
        url: https://shop.example.com
    promote:
      from: dev
      link: app
      checks:
        - name: Database
          paths: [server/db/]
          confirm: Have you reviewed the migrations?
          instructions: Take a backup with the db dump command, then promote again.
        - name: Infrastructure
          paths: ["terraform/**", taito.yaml]
`

const promoteGateConfig = `version: 1
environments:
  dev:
    branch: dev
  prod:
    branch: main
    promote:
      from: dev
      requires:
        githubActions:
          workflow: pipeline.yaml
          job: Release
          idle: true
`

// promoteRepository is a clone of a remote with a main branch and a dev
// branch that is two commits ahead of it.
type promoteRepository struct {
	t              *testing.T
	work, upstream string
}

func (repository promoteRepository) git(directory string, args ...string) string {
	repository.t.Helper()

	command := process.New(directory, append([]string{"git"}, args...)...)
	out, err := process.Default().Output(context.Background(), command, nil)

	if err != nil {
		repository.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}

	return strings.TrimSpace(string(out))
}

func (repository promoteRepository) commit(file, message string) {
	repository.t.Helper()

	path := filepath.Join(repository.work, file)

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		repository.t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(message+"\n"), 0o600); err != nil {
		repository.t.Fatal(err)
	}

	repository.git(repository.work, "add", "--all")
	repository.git(repository.work, "commit", "--quiet", "--message", message)
}

func (repository promoteRepository) remote(branch string) string {
	return repository.git(repository.upstream, "rev-parse", "refs/heads/"+branch)
}

func newPromoteRepository(t *testing.T) promoteRepository {
	t.Helper()

	// Git reads nothing of the developer, and commits have an author.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("GIT_AUTHOR_NAME", "Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")

	repository := promoteRepository{t: t, work: t.TempDir(), upstream: t.TempDir()}
	repository.git(repository.upstream, "init", "--quiet", "--bare", "--initial-branch=main")
	repository.git(repository.work, "init", "--quiet", "--initial-branch=main")
	repository.git(repository.work, "remote", "add", "origin", repository.upstream)
	repository.commit("README.md", "Start the project")

	if err := os.WriteFile(
		filepath.Join(repository.work, "taito.yaml"),
		[]byte(promoteConfig),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	repository.git(repository.work, "add", "--all")
	repository.git(repository.work, "commit", "--quiet", "--message", "Add the configuration")
	repository.git(repository.work, "push", "--quiet", "origin", "main")
	repository.git(repository.work, "switch", "--quiet", "--create", "dev")
	repository.commit("server/db/001.sql", "Add a table")
	repository.commit("client/app.js", "Show the table")
	repository.git(repository.work, "push", "--quiet", "origin", "dev")

	return repository
}

// promoteIn runs taito with real git in the repository. answers is what
// the person types; with it stdin counts as a terminal.
func promoteIn(t *testing.T, repository promoteRepository, answers string, args ...string) result {
	t.Helper()

	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return true }

	t.Cleanup(func() { stdinIsTerminal = previous })

	var stdout, stderr bytes.Buffer

	app := &App{
		Stdin: strings.NewReader(answers), Stdout: &stdout, Stderr: &stderr,
		Runner: process.Default(), Dir: repository.work,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, nil}
}

func TestPromoteMovesTheBranchAfterTheReview(t *testing.T) {
	repository := newPromoteRepository(t)
	dev, before := repository.remote("dev"), repository.remote("main")
	out := promoteIn(t, repository, "y\ny\n", "promote", "--env", "prod")

	if out.err != nil {
		t.Fatalf("promote: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}

	if got := repository.remote("main"); got != dev {
		t.Fatalf("main is at %s, want the commit of dev %s", got, dev)
	}

	for _, want := range []string{
		"Promote dev to prod",
		"dev (dev) at " + dev,
		"prod (main) at " + before,
		"2 commits, 2 files",
		"not checked: promote.requires names no CI/CD service",
		"Database", "changed",
		"Infrastructure", "no changes",
		"Add a table", "Show the table",
		"https://shop.example.com",
		"Check the deployment",
		"Link  https://shop.example.com",
		"Promoted dev to prod: main is at " + dev[:12],
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, out.stdout)
		}
	}

	// The check whose files changed asks its question, the other does not.
	if !strings.Contains(out.stderr, "Have you reviewed the migrations?") ||
		strings.Contains(out.stderr, "Infrastructure changed") {
		t.Errorf("questions:\n%s", out.stderr)
	}

	// The working directory is left alone.
	if branch := repository.git(repository.work, "branch", "--show-current"); branch != "dev" {
		t.Errorf("the checkout moved to %s", branch)
	}

	// A second run finds nothing to do.
	again := promoteIn(t, repository, "", "promote", "--env", "prod")

	if again.err != nil || !strings.Contains(again.stdout, "Nothing to promote") {
		t.Errorf("second run: %v\n%s", again.err, again.stdout)
	}
}

func TestPromoteChangesNothingWithoutAYes(t *testing.T) {
	for name, test := range map[string]struct {
		answers string
		args    []string
		want    string
	}{
		"the check is declined": {
			"n\n", []string{"promote", "--env", "prod"},
			"Cancelled: main was not changed\n\nDatabase\nTake a backup with the db dump command",
		},
		"the promotion is declined": {"y\nn\n", []string{"promote", "--env", "prod"}, "Cancelled"},
		"check only":                {"", []string{"promote", "--env", "prod", "--check"}, "Checked only"},
		"the alias, check only":     {"", []string{"promote:prod", "--check"}, "Checked only"},
	} {
		t.Run(name, func(t *testing.T) {
			repository := newPromoteRepository(t)
			before := repository.remote("main")
			out := promoteIn(t, repository, test.answers, test.args...)

			if !strings.Contains(out.stdout+out.stderr, test.want) {
				t.Errorf("output lacks %q: %v\n%s\n%s", test.want, out.err, out.stdout, out.stderr)
			}

			if got := repository.remote("main"); got != before {
				t.Errorf("main moved to %s", got)
			}
		})
	}
}

func TestPromoteWithYesAsksNothing(t *testing.T) {
	repository := newPromoteRepository(t)
	out := promoteIn(t, repository, "", "promote", "--env", "prod", "--yes")

	if out.err != nil || repository.remote("main") != repository.remote("dev") {
		t.Fatalf("promote --yes: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}

	if strings.Contains(out.stderr, "?") {
		t.Errorf("a question was asked:\n%s", out.stderr)
	}
}

// A branch that has commits of its own cannot move forward: promote never
// forces it.
func TestPromoteRefusesBranchesThatDiverged(t *testing.T) {
	repository := newPromoteRepository(t)
	repository.git(repository.work, "switch", "--quiet", "main")
	repository.commit("hotfix.txt", "Fix production")
	repository.git(repository.work, "push", "--quiet", "origin", "main")

	before := repository.remote("main")
	out := promoteIn(t, repository, "y\ny\n", "promote", "--env", "prod")

	if out.err == nil || !strings.Contains(out.err.Error(), "main cannot move forward to dev") {
		t.Fatalf("error: %v", out.err)
	}

	if got := repository.remote("main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

// A push that the remote rejects is reported as one that changed nothing.
func TestPromoteReportsARejectedPush(t *testing.T) {
	repository := newPromoteRepository(t)
	hook := filepath.Join(repository.upstream, "hooks", "pre-receive")

	if err := os.WriteFile(
		hook,
		[]byte("#!/bin/sh\necho protected >&2\nexit 1\n"),
		0o700,
	); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}

	before := repository.remote("main")
	out := promoteIn(t, repository, "", "promote", "--env", "prod", "--yes")

	if out.err == nil || !strings.Contains(out.err.Error(), "the push to main was rejected") ||
		!strings.Contains(out.err.Error(), "Nothing was promoted") {
		t.Fatalf("error: %v", out.err)
	}

	if got := repository.remote("main"); got != before {
		t.Errorf("main moved to %s", got)
	}
}

const (
	promoteCommit   = "1111111111111111111111111111111111111111"
	promotePrevious = "2222222222222222222222222222222222222222"
)

// promoteRunner answers the git commands of a promotion of promoteCommit.
func promoteRunner() *processtest.Runner {
	runner := &processtest.Runner{}
	runner.On("git", "rev-parse", "--is-shallow-repository").Returns("false\n")
	runner.On("git", "rev-parse", "--verify", "refs/remotes/origin/dev").
		Returns(promoteCommit + "\n")
	runner.On("git", "rev-parse", "--verify", "refs/remotes/origin/main").
		Returns(promotePrevious + "\n")
	runner.On("git", "rev-list").Returns("1\n")
	runner.On("git", "diff").Returns("client/app.js\x00")
	runner.On("git", "log").Returns(promoteCommit + "\tShow the table\n")
	runner.On("git", "config", "--get", "remote.origin.url").
		Returns("https://user:secret@github.com/example/shop.git\n")
	runner.On("git", "ls-remote").Returns(
		promoteCommit + "\trefs/heads/dev\n" + promotePrevious + "\trefs/heads/main\n",
	)

	return runner
}

const (
	runsOfDev = "repos/{owner}/{repo}/actions/workflows/pipeline.yaml/runs?head_sha=" + promoteCommit +
		"&event=push&branch=dev&per_page=100"
	runsOfMain = "repos/{owner}/{repo}/actions/workflows/pipeline.yaml/runs?event=push&branch=main&per_page=100"
	runsOfPush = "repos/{owner}/{repo}/actions/workflows/pipeline.yaml/runs?head_sha=" + promoteCommit +
		"&event=push&branch=main&per_page=100"
	jobsOfRun = "repos/{owner}/{repo}/actions/runs/7/jobs?filter=latest&per_page=100"
	goodRun   = `{"workflow_runs":[{"id":7,"run_attempt":1,"status":"completed","conclusion":"success",` +
		`"html_url":"https://github.com/example/shop/actions/runs/7"}]}`
	goodJobs = `{"jobs":[{"name":"Build","conclusion":"success"},{"name":"Release","conclusion":"success"}]}`
)

func TestPromoteAsksGitHubActionsFirst(t *testing.T) {
	runner := promoteRunner()
	runner.On("gh", "api", runsOfDev).Returns(goodRun)
	runner.On("gh", "api", jobsOfRun).Returns(goodJobs)
	runner.On("gh", "api", runsOfMain).Returns(`{"workflow_runs":[]}`)

	out := invokeWith(t, runner, promoteGateConfig, "promote", "--env", "prod", "--yes")

	if out.err != nil {
		t.Fatalf("promote: %v\n%s", out.err, out.stderr)
	}

	push := "git push --porcelain --force-with-lease=refs/heads/main:" + promotePrevious +
		" origin " + promoteCommit + ":refs/heads/main"

	if !strings.Contains(runner.Text(), push) {
		t.Errorf("commands lack %q:\n%s", push, runner.Text())
	}

	for _, want := range []string{
		"pipeline.yaml succeeded for this commit",
		"https://github.com/example/shop/compare/" + promotePrevious[:12] + "..." + promoteCommit[:12],
		"https://github.com/example/shop/actions/runs/7",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, out.stdout)
		}
	}

	// The address of the remote may carry credentials.
	if strings.Contains(out.stdout+out.stderr, "secret") {
		t.Errorf("the output shows the address of the remote:\n%s", out.stdout)
	}
}

func TestPromoteStopsWhenThePipelineIsNotInOrder(t *testing.T) {
	failed := strings.Replace(goodRun, `"success"`, `"failure"`, 1)
	running := strings.Replace(goodRun, `"completed"`, `"in_progress"`, 1)

	for name, test := range map[string]struct {
		dev, jobs, main string
		want            string
	}{
		"no run":        {`{"workflow_runs":[]}`, goodJobs, `{"workflow_runs":[]}`, "has not run for"},
		"still running": {running, goodJobs, `{"workflow_runs":[]}`, "has not finished for"},
		"failed":        {failed, goodJobs, `{"workflow_runs":[]}`, "did not succeed for"},
		"the job failed": {
			goodRun, strings.Replace(goodJobs, `"Release","conclusion":"success"`, `"Release","conclusion":"skipped"`, 1),
			`{"workflow_runs":[]}`, "the job Release did not succeed",
		},
		"no such job": {goodRun, `{"jobs":[]}`, `{"workflow_runs":[]}`, "has no job Release"},
		"the target is busy": {
			goodRun, goodJobs,
			`{"workflow_runs":[{"id":9,"status":"queued","html_url":"https://github.com/example/shop/actions/runs/9"}]}`,
			"pipeline.yaml is running on main",
		},
	} {
		t.Run(name, func(t *testing.T) {
			runner := promoteRunner()
			runner.On("gh", "api", runsOfDev).Returns(test.dev)
			runner.On("gh", "api", jobsOfRun).Returns(test.jobs)
			runner.On("gh", "api", runsOfMain).Returns(test.main)

			out := invokeWith(t, runner, promoteGateConfig, "promote", "--env", "prod", "--yes")

			if out.err == nil || !strings.Contains(out.err.Error(), test.want) {
				t.Errorf("error %v, want %q", out.err, test.want)
			}

			if strings.Contains(runner.Text(), "git push") {
				t.Errorf("pushed:\n%s", runner.Text())
			}
		})
	}
}

// A branch that moved between the review and the push stops the promotion.
func TestPromoteStopsWhenABranchMoved(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("git", "ls-remote").Returns(
		promoteCommit + "\trefs/heads/dev\n" + promoteCommit[:39] + "3\trefs/heads/main\n",
	)
	runner.Responses = append(runner.Responses, promoteRunner().Responses...)

	out := invokeWith(t, runner, promoteConfig, "promote", "--env", "prod", "--yes")

	if out.err == nil || !strings.Contains(out.err.Error(), "changed since the review") ||
		strings.Contains(runner.Text(), "git push") {
		t.Errorf("error %v\n%s", out.err, runner.Text())
	}
}

// A push that fails without a rejection is looked up: it may have arrived.
func TestPromoteLooksUpAPushThatFailed(t *testing.T) {
	arrived := promoteCommit + "\trefs/heads/dev\n" + promoteCommit + "\trefs/heads/main\n"

	for name, test := range map[string]struct {
		after string
		fails bool
		want  string
	}{
		"it arrived":      {arrived, false, ""},
		"it did not":      {"", true, "the branch did not move"},
		"nobody can tell": {"unreachable", true, "the result of the push is not known"},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &processtest.Runner{}
			runner.On("git", "push").Fails(1, "connection reset")

			before := promoteCommit + "\trefs/heads/dev\n" + promotePrevious + "\trefs/heads/main\n"
			runner.On("git", "ls-remote").Returns(before).Once()

			switch test.after {
			case "":
				runner.On("git", "ls-remote").Returns(before)
			case "unreachable":
				runner.On("git", "ls-remote").Fails(128, "no route")
			default:
				runner.On("git", "ls-remote").Returns(test.after)
			}

			runner.Responses = append(runner.Responses, promoteRunner().Responses...)
			out := invokeWith(t, runner, promoteConfig, "promote", "--env", "prod", "--yes")

			if test.fails != (out.err != nil) ||
				(test.fails && !strings.Contains(out.err.Error(), test.want)) {
				t.Errorf("error %v, want %q", out.err, test.want)
			}
		})
	}
}

func TestPromoteWatchesThePipeline(t *testing.T) {
	previous := promoteWatchInterval
	promoteWatchInterval = time.Millisecond

	t.Cleanup(func() { promoteWatchInterval = previous })

	for name, conclusion := range map[string]string{"succeeds": "success", "fails": "failure"} {
		t.Run(name, func(t *testing.T) {
			runner := promoteRunner()
			runner.On("gh", "api", runsOfDev).Returns(goodRun)
			runner.On("gh", "api", jobsOfRun).Returns(goodJobs)
			runner.On("gh", "api", runsOfMain).Returns(`{"workflow_runs":[]}`)
			runner.On("gh", "api", runsOfPush).Returns(`{"workflow_runs":[]}`).Once()
			runner.On("gh", "api", runsOfPush).
				Returns(strings.Replace(goodRun, `"completed"`, `"in_progress"`, 1)).Once()
			runner.On("gh", "api", runsOfPush).
				Returns(strings.Replace(goodRun, `"success"`, `"`+conclusion+`"`, 1))

			out := invokeWith(
				t,
				runner,
				promoteGateConfig,
				"promote",
				"--env",
				"prod",
				"--yes",
				"--watch",
			)

			if (conclusion == "success") != (out.err == nil) {
				t.Fatalf("error: %v\n%s", out.err, out.stdout)
			}

			if conclusion == "success" &&
				!strings.Contains(out.stdout, "The pipeline of main succeeded") {
				t.Errorf("output:\n%s", out.stdout)
			}
		})
	}
}

func TestPromotePlan(t *testing.T) {
	out := invokeWith(
		t,
		&processtest.Runner{},
		promoteGateConfig,
		"promote",
		"--env",
		"prod",
		"--plan",
		"--watch",
	)

	if out.err != nil {
		t.Fatal(out.err)
	}

	for _, want := range []string{
		"git fetch origin +refs/heads/dev:refs/remotes/origin/dev +refs/heads/main:refs/remotes/origin/main",
		"git merge-base --is-ancestor refs/remotes/origin/main refs/remotes/origin/dev",
		"head_sha=COMMIT&event=push&branch=dev",
		"git push --porcelain --force-with-lease=refs/heads/main:PREVIOUS origin COMMIT:refs/heads/main",
		"head_sha=COMMIT&event=push&branch=main",
		"Promotes dev (dev) to prod (main).",
	} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q:\n%s", want, out.stdout)
		}
	}

	if len(out.runner.Calls) != 0 {
		t.Errorf("the plan ran commands:\n%s", out.runner.Text())
	}
}

func TestPromoteRefusals(t *testing.T) {
	for name, test := range map[string]struct {
		config string
		args   []string
		want   string
	}{
		"no environment": {promoteConfig, []string{"promote"}, "--env"},
		"no branch": {
			"version: 1\nenvironments:\n  dev:\n    branch: dev\n  prod: {}\n",
			[]string{"promote", "--env", "prod"}, "the prod environment has no branch",
		},
		"nothing to promote from": {
			"version: 1\nenvironments:\n  prod:\n    branch: main\n",
			[]string{"promote", "--env", "prod"}, "name the environment to promote from",
		},
		"the source has no branch": {
			"version: 1\nenvironments:\n  test: {}\n  prod:\n    branch: main\n",
			[]string{"promote", "--env", "prod", "--from", "test"}, "the test environment has no branch",
		},
		"itself": {promoteConfig, []string{"promote", "--env", "prod", "--from", "prod"}, "itself"},
		"watch without a workflow": {
			promoteConfig, []string{"promote", "--env", "prod", "--watch"}, "--watch needs",
		},
	} {
		t.Run(name, func(t *testing.T) {
			out := invokeWith(t, &processtest.Runner{}, test.config, test.args...)

			if out.err == nil || !strings.Contains(out.err.Error(), test.want) {
				t.Errorf("error %v, want %q", out.err, test.want)
			}

			if len(out.runner.Calls) != 0 {
				t.Errorf("commands ran:\n%s", out.runner.Text())
			}
		})
	}

	t.Setenv("taito_mode", "ci")

	out := invokeWith(t, &processtest.Runner{}, promoteConfig, "promote", "--env", "prod", "--yes")

	if out.err == nil || !strings.Contains(out.err.Error(), "promote is run by a person") {
		t.Errorf("CI/CD: %v", out.err)
	}
}

func TestCompareLink(t *testing.T) {
	for address, want := range map[string]string{
		"https://github.com/acme/shop.git":          "https://github.com/acme/shop/compare/old...new",
		"https://user:secret@github.com/acme/shop":  "https://github.com/acme/shop/compare/old...new",
		"git@github.com:acme/shop.git":              "https://github.com/acme/shop/compare/old...new",
		"ssh://git@github.com/acme/shop.git":        "https://github.com/acme/shop/compare/old...new",
		"git@gitlab.com:acme/team/shop.git":         "https://gitlab.com/acme/team/shop/-/compare/old...new",
		"https://gitlab.com/acme/shop.git":          "https://gitlab.com/acme/shop/-/compare/old...new",
		"git@bitbucket.org:acme/shop.git":           "https://bitbucket.org/acme/shop/branches/compare/new%0Dold",
		"https://git.example.com/acme/shop.git":     "",
		"/srv/git/shop.git":                         "",
		"https://github.com.example.com/a/shop.git": "",
	} {
		if got := compareLink(address, "old", "new"); got != want {
			t.Errorf("%s: %q, want %q", address, got, want)
		}
	}
}

// More commits than the summary lists are counted, with where to see them.
func TestPromoteCountsTheCommitsThatItDoesNotList(t *testing.T) {
	for name, test := range map[string]struct{ address, want string }{
		"with a comparison":    {"git@github.com:example/shop.git", "and 4 more, in the comparison below"},
		"without a comparison": {"/srv/git/shop.git", "and 4 more: git log 222222222222..111111111111"},
	} {
		t.Run(name, func(t *testing.T) {
			runner := &processtest.Runner{}
			runner.On("git", "rev-list").Returns("12\n")
			runner.On("git", "config", "--get", "remote.origin.url").Returns(test.address + "\n")
			runner.Responses = append(runner.Responses, promoteRunner().Responses...)

			out := invokeWith(t, runner, promoteConfig, "promote", "--env", "prod", "--check")

			if out.err != nil || !strings.Contains(out.stdout, test.want) {
				t.Errorf("error %v, output lacks %q:\n%s", out.err, test.want, out.stdout)
			}
		})
	}
}

func TestPipelinesLink(t *testing.T) {
	workflow := &project.PromoteGitHubActions{Workflow: "pipeline.yaml"}

	for name, test := range map[string]struct {
		address, branch string
		actions         *project.PromoteGitHubActions
		want            string
	}{
		"GitHub": {
			"git@github.com:acme/shop.git", "main", nil,
			"https://github.com/acme/shop/actions?query=branch%3Amain",
		},
		"GitHub with a workflow": {
			"https://github.com/acme/shop.git", "release/1", workflow,
			"https://github.com/acme/shop/actions/workflows/pipeline.yaml?query=branch%3Arelease%2F1",
		},
		"GitLab": {
			"git@gitlab.com:acme/team/shop.git", "main", workflow,
			"https://gitlab.com/acme/team/shop/-/pipelines?ref=main",
		},
		"Bitbucket": {
			"git@bitbucket.org:acme/shop.git", "main", nil,
			"https://bitbucket.org/acme/shop/pipelines/results/branch/main/page/1",
		},
		"another service": {"https://git.example.com/acme/shop.git", "main", workflow, ""},
	} {
		if got := pipelinesLink(test.address, test.branch, test.actions); got != test.want {
			t.Errorf("%s: %q, want %q", name, got, test.want)
		}
	}
}
