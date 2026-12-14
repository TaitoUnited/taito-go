package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

var gcpBuildEnv = map[string]string{
	"taito_zone":          "acme",
	"taito_vc_repository": "repo",
	"taito_branch":        "dev",
}

func TestCancelCloudBuildsKeepsTheCurrentBuild(t *testing.T) {
	step, output, runner := testStep(t, gcpBuildEnv, "current")
	runner.On("gcloud", "-q", "--project", "acme", "builds", "list").
		Returns("old-1\ncurrent\nold-2\n")

	if err := step.cancelCloudBuilds(); err != nil {
		t.Fatal(err)
	}

	filter := "--filter=substitutions._REPO_NAME='repo' AND substitutions.BRANCH_NAME='dev'"

	if len(runner.Calls) != 2 || !slices.Contains(runner.Calls[0].Arguments, filter) ||
		runner.Lines()[1] != "gcloud --project acme builds cancel old-1 old-2" {
		t.Fatalf("ran %q", runner.Lines())
	}

	if output.String() != "Canceling all previous ongoing builds targeting branch dev\n\nCANCELLED\n" {
		t.Fatalf("output %q", output.String())
	}

	step, _, runner = testStep(t, gcpBuildEnv)

	if err := step.cancelCloudBuilds(); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("without builds: %v, %q", err, runner.Lines())
	}
}

func TestSelectBuiltImageUsesTheLatestSuccessfulBuild(t *testing.T) {
	t.Setenv("taito_target_image", "")
	step, _, runner := testStep(t, gcpBuildEnv)
	runner.On("gcloud", "-q", "--project", "acme", "builds", "list").Returns("abc123\nolder\n")

	if err := step.selectBuiltImage(); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("taito_target_image") != "abc123" {
		t.Fatalf("image = %q", os.Getenv("taito_target_image"))
	}

	step, _, runner = testStep(t, gcpBuildEnv, "given")

	if err := step.selectBuiltImage(); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("with a tag: %v, %q", err, runner.Lines())
	}

	step, _, runner = testStep(t, gcpBuildEnv)
	runner.On("/bin/bash").Fails(130, "")

	if err := step.selectBuiltImage(); err == nil {
		t.Fatalf("declined: %v", err)
	}
}

func TestMountBucketUsesTheTargetBucket(t *testing.T) {
	t.Chdir(t.TempDir())
	step, _, runner := testStep(
		t,
		map[string]string{"taito_target": "files", "taito_storages": "a b"},
	)

	if err := step.mountBucket(); err != nil {
		t.Fatal(err)
	}

	mount := filepath.Join("mounts", "files")

	if got := runner.Lines(); got[0] != "gcsfuse --dir-mode 777 --file-mode 777 files "+mount ||
		!fileExists(mount) {
		t.Fatalf("ran %q", got)
	}

	step, _, runner = testStep(t, map[string]string{"taito_storages": "files"}, "mine")

	if err := step.mountBucket(); err != nil ||
		runner.Lines()[0] != "gcsfuse --dir-mode 777 --file-mode 777 files mine" {
		t.Fatalf("custom path: %v, %q", err, runner.Lines())
	}

	step, _, _ = testStep(t, map[string]string{"taito_host_os": "macos"})

	if err := step.mountBucket(); !errors.Is(err, ExitStatus(1)) {
		t.Fatalf("macOS: %v", err)
	}
}

func TestMonitoringChannelsOnlyForMonitoringInfo(t *testing.T) {
	step, _, runner := testStep(t, map[string]string{"taito_zone": "acme"}, "database")

	if err := step.listMonitoringChannels(); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("other info: %v, %q", err, runner.Lines())
	}

	step, _, runner = testStep(t, map[string]string{"taito_zone": "acme"})

	if err := step.listMonitoringChannels(); err != nil ||
		runner.Lines()[0] != "gcloud -q --project acme beta monitoring channels list" {
		t.Fatalf("ran %q", runner.Lines())
	}
}
