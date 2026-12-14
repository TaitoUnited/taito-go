package bridge

import (
	"cmp"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// gcloudOutput returns the stdout of gcloud. Its errors go to stderr.
func (step nativeStep) gcloudOutput(args ...string) (string, error) {
	return step.output(process.New("", "gcloud").With(args...), step.stderr())
}

// buildFilter selects the Cloud Build builds of the project branch.
func (step nativeStep) buildFilter(condition string) string {
	return condition + "substitutions._REPO_NAME='" + step.getenv("taito_vc_repository") +
		"' AND substitutions.BRANCH_NAME='" + step.getenv("taito_branch") + "'"
}

// cancelCloudBuilds cancels the ongoing builds of the branch, except the
// build given as the first argument.
func (step nativeStep) cancelCloudBuilds() error {
	if err := step.require("taito_zone", "taito_vc_repository", "taito_branch"); err != nil {
		return err
	}

	zone := step.getenv("taito_zone")
	step.println(
		"Canceling all previous ongoing builds targeting branch "+step.getenv("taito_branch"),
		"",
	)
	output, err := step.gcloudOutput("-q", "--project", zone, "builds", "list",
		"--format=table[no-heading](id)", "--ongoing", "--filter="+step.buildFilter(""))

	if err != nil {
		return err
	}

	var builds []string

	for _, build := range strings.Fields(output) {
		if ignore := step.first(); ignore == "" || !strings.Contains(build, ignore) {
			builds = append(builds, build)
		}
	}

	if len(builds) > 0 {
		// Builds that have finished meanwhile cannot be cancelled.
		_, _ = step.output(
			process.New("", "gcloud", "--project", zone, "builds", "cancel").With(builds...),
			io.Discard,
		)
	}

	step.println("CANCELLED")

	return nil
}

// selectBuiltImage deploys the commit of the latest successful build when no
// image tag is given. Later steps see it as taito_target_image.
func (step nativeStep) selectBuiltImage() error {
	if err := step.require("taito_zone", "taito_vc_repository", "taito_branch"); err != nil {
		return err
	}

	if step.first() != "" {
		return nil
	}

	step.println(
		"Image tag was not specified. Trying to fetch latest image tag from build history.",
	)
	output, err := step.gcloudOutput("-q", "--project", step.getenv("taito_zone"), "builds", "list",
		"--sort-by=~createTime", "--format=value(substitutions.COMMIT_SHA)",
		"--filter="+step.buildFilter("status:SUCCESS AND "))

	if err != nil {
		return err
	}

	image, _, _ := strings.Cut(output, "\n")
	image = strings.TrimSpace(image)
	step.set("taito_target_image", image)

	return step.confirm("Deploying with tag "+image+". Is this correct?", defaultYes)
}

// guideBuildTrigger guides connecting the repository to Cloud Build and
// creating its trigger.
func (step nativeStep) guideBuildTrigger() error {
	if err := step.require("taito_zone", "taito_vc_repository", "taito_project"); err != nil {
		return err
	}

	project, repository := step.getenv("taito_project"), step.getenv("taito_vc_repository")

	if !step.confirmed("Setup CI/CD for "+project+" in "+step.getenv("taito_zone"), defaultYes) {
		return nil
	}

	provider := cmp.Or(step.getenv("taito_vc_provider"), "GitHub")
	step.println(
		"",
		"Connect to repository with these settings if not already connected:",
		"",
		"- Source: "+provider,
		"- Repository: "+repository,
		"- Region: "+step.getenv("taito_provider_region"),
		"",
	)

	if fileExists(filepath.Join("scripts", "terraform.yaml")) {
		step.println(
			"NOTE: Connect only to repository. Do not create trigger, as it will be created",
			" automatically by Terraform.",
		)
	} else {
		step.println(
			"Create a new build trigger for the repository with these settings if one",
			"does not exist already:",
			"- Name: "+project,
			"- Event: Push to branch",
			"- Source repository: "+repository,
			"- Source branch - Most likely one of these depending on zone:",
			"    ^(demo|dev|test|uat)$",
			"    ^(stag|canary|master)$",
			"- File type: Cloud Build configuration file (YAML or JSON)",
			"- Cloud Build configuration file location: /cloudbuild.yaml",
		)
	}

	step.pause("", "Press enter to open build trigger management")

	if err := step.openConsole("cloud-build/triggers"); err != nil {
		return err
	}

	step.pause("Press enter when ready")

	if !step.confirmed("Show advanced CI/CD configuration tips", defaultNo) {
		return nil
	}

	step.pause(slices.Concat(
		[]string{""},
		sectionHeader("OPTIONAL: Advanced configuration"),
		[]string{
			"Note that these steps are optional!",
			"",
		},
		branchProtectionTip(provider),
		[]string{
			"b) Deploy manually to staging, canary, and production environments", "",
			"   Set trigger status to 'disabled' after you have created to build",
			"   trigger for stag/canary/master branches.", "",
			"c) Phases: Build automatically, deploy manually", "",
			"   Create a separate trigger for the deploy phase:",
			"   - Name: " + project + "-deploy",
			"   - Substitution variables: _TAITO_CI_PHASES=deploy,test,release",
			"   - Set all other settings as defined previously",
			"   - Set 'status=disabled' after trigger creation (use manual triggering)", "",
			"   Modify the original trigger:",
			"   - Substitution variables: _TAITO_CI_PHASES=build",
			"   - Branch (regex): dev", "",
			"d) Execute CI/CD steps without Taito CLI", "",
			ciWithoutTaito, "", "Press enter when ready"},
	)...)

	return nil
}

// guideBuildTriggerRemoval guides deleting a trigger that Terraform does not
// manage.
func (step nativeStep) guideBuildTriggerRemoval() error {
	if err := step.require("taito_zone", "taito_project"); err != nil {
		return err
	}

	if fileExists(filepath.Join("scripts", "terraform.yaml")) {
		step.println("CI/CD trigger will be removed automatically by Terraform.")
		return nil
	}

	if !step.confirmed(
		"Remove build trigger of "+step.getenv("taito_project")+" from "+step.getenv("taito_zone"),
		defaultYes,
	) {
		return nil
	}

	return step.guideTriggerRemoval(step.consoleURL("cloud-build/triggers"))
}

func (step nativeStep) listMonitoringChannels() error {
	if name := step.first(); name != "" && name != "monitoring" {
		return nil
	}

	if err := step.require("taito_zone"); err != nil {
		return err
	}

	step.println("Google Cloud monitoring channels:")

	return step.gcloud(
		"-q",
		"--project",
		step.getenv("taito_zone"),
		"beta",
		"monitoring",
		"channels",
		"list",
	)
}

// mountBucket mounts the storage bucket with gcsfuse until interrupted.
func (step nativeStep) mountBucket() error {
	if step.getenv("taito_host_os") == "macos" {
		step.println("macOS not supported", "")
		return ExitStatus(1)
	}

	bucket := cmp.Or(step.getenv("taito_target"), step.getenv("taito_storages"))
	mount := filepath.Join(".", "mounts", bucket)

	if path := step.first(); path != "" {
		mount = path
	}

	if err := os.MkdirAll(mount, 0o755); err != nil {
		return err
	}

	step.println("Mounting bucket '"+bucket+"'", "")
	step.note("NOTE: Press CTRL-C to unmount")
	step.println("")
	// The files are owned by root until gcsfuse maps them to the user.
	return step.run(
		process.New("", "gcsfuse", "--dir-mode", "777", "--file-mode", "777", bucket, mount),
	)
}
