package bridge

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
)

const (
	ciWithoutTaito  = "   If you cannot use Taito CLI image on your CI/CD, see: https://taitounited.github.io/taito-cli/docs/06-continuous-integration-and-delivery#cicd-without-taito-cli"
	advancedSection = "--------------------------------"
)

// sectionHeader is the header of a section of CI/CD setup tips.
func sectionHeader(title string) []string {
	return []string{advancedSection, title, advancedSection, ""}
}

// branchProtectionTip is the first advanced CI/CD tip, for the version
// control provider.
func branchProtectionTip(provider string) []string {
	return []string{
		"a) Protect staging, canary, and production branches",
		"",
		"   Use branch protection features of the version control provider (" + provider + ")",
		"   to limit push access to staging (stag), canary (canary), and production",
		"   (master) branches.",
		"",
	}
}

// ciProviderName names the CI/CD provider of a plugin.
func ciProviderName(plugin string) string {
	switch plugin {
	case "aws-ci":
		return "AWS CodeBuild"
	case "azure-ci":
		return "Azure DevOps"
	case "bitbucket-ci":
		return "Bitbucket Pipelines"
	case "gcp-ci":
		return "Cloud Build"
	default:
		return plugin
	}
}

// ciDeploymentNotSupported explains that Taito cannot start or cancel the
// builds of the CI/CD provider. The command still succeeds, so pipelines
// that run it keep working.
func (step nativeStep) ciDeploymentNotSupported() error {
	provider := ciProviderName(filepath.Base(step.getenv("taito_plugin_path")))

	switch step.getenv("taito_command") {
	case "deployment-start":
		step.println(
			"Taito cannot start " + provider + " builds. Start the build on the " + provider + " web console.",
		)
	case "deployment-cancel":
		step.println("Taito cannot cancel " + provider + " builds. Previous builds keep running.")
	}

	return nil
}

// guideSetupDefault asks environments other than dev to skip one-time
// CI/CD setup that the dev environment most likely did already.
func (step nativeStep) guideSetupDefault(note string) reply {
	if step.getenv("taito_env") == "dev" {
		return defaultYes
	}

	step.println(note)

	return defaultNo
}

// githubOIDCToken requests the OpenID Connect token of a GitHub Actions job
// for logging in to a cloud provider.
func (step nativeStep) githubOIDCToken() error {
	address, bearer := step.getenv(
		"ACTIONS_ID_TOKEN_REQUEST_URL",
	), step.getenv(
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN",
	)
	step.title()
	step.println("", "Retrieving ID token from "+address)
	target, err := url.Parse(address)

	if err != nil {
		return fmt.Errorf("retrieve GitHub Actions ID token: %w", err)
	}

	if audience := step.getenv("ACTIONS_ID_TOKEN_AUDIENCE"); audience != "" {
		query := target.Query()
		query.Set("audience", audience)
		target.RawQuery = query.Encode()
	}

	request, err := http.NewRequestWithContext(
		step.ctx,
		http.MethodGet,
		target.String(),
		http.NoBody,
	)

	if err != nil {
		return err
	}

	request.Header.Set("User-Agent", "actions/oidc-client")
	request.Header.Set("Authorization", "Bearer "+bearer)
	response, err := httpClient.Do(request)

	if err != nil {
		return fmt.Errorf("retrieve GitHub Actions ID token: %w", err)
	}

	defer response.Body.Close()

	body, err := io.ReadAll(response.Body)

	if err != nil {
		return fmt.Errorf("retrieve GitHub Actions ID token: %w", err)
	}

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("retrieve GitHub Actions ID token: %s", response.Status)
	}

	var token struct {
		Value string `json:"value"`
	}

	if err := json.Unmarshal(body, &token); err != nil || token.Value == "" {
		return fmt.Errorf("retrieve GitHub Actions ID token: the response has no token")
	}

	step.set("taito_auth_id_token", token.Value)

	return nil
}

func (step nativeStep) guideGitHubSecrets() error {
	if err := step.require("taito_env"); err != nil {
		return err
	}

	if !step.confirmed("Configure secrets for GitHub Actions", defaultYes) {
		return nil
	}

	if err := step.guideBrowser(
		"https://"+step.getenv("taito_vc_repository_url")+"/settings/secrets/actions",
		"",
		"GitHub actions most likely requires some credentials for deploying the application.",
		"",
		"Press enter to open GitHub Actions secrets on your web browser.",
	); err != nil {
		return err
	}

	step.pause("Press enter when done.")

	return nil
}

func (step nativeStep) openBitbucketPipelines(intro ...string) error {
	if err := step.require("taito_vc_repository_url"); err != nil {
		return err
	}

	step.println(intro...)

	if err := step.guideBrowser(
		"https://"+step.getenv("taito_vc_repository_url")+"/admin/addon/admin/pipelines/settings",
		"",
		"Press enter to open BitBucket build pipeline management on your web browser.",
	); err != nil {
		return err
	}

	step.pause("Press enter when done")

	return nil
}

func (step nativeStep) guideBitbucketPipelines() error {
	if err := step.require("taito_project"); err != nil {
		return err
	}

	if !step.confirmed("Enable build pipelines for "+step.getenv("taito_project"), defaultYes) {
		return nil
	}

	return step.openBitbucketPipelines(slices.Concat(
		[]string{
			"Enable build pipelines and configure build notifications (e.g. Slack)",
			"in BitBucket web user interface.",
			"",
		},
		sectionHeader("OPTIONAL: Advanced configuration"),
		[]string{
			"a) Protect staging, canary, and production branches",
			"",
			"   Use BitBucket branch permissions to limit push access to staging (stag),",
			"   canary (canary), and production (master) branches.",
			"",
			"b) Phases: Build automatically, deploy manually",
			"",
			"   Modify bitbucket-pipelines.yml:",
			"   - Remove all other branches but dev: '{dev}'",
			"   - Enable all the 'export taito_ci_phases=build' lines",
			"   - Enable the custom section",
			"",
			"c) Execute CI/CD steps without Taito CLI",
			"",
			ciWithoutTaito,
		},
	)...)
}

func (step nativeStep) guideBitbucketPipelinesRemoval() error {
	if err := step.require("taito_project"); err != nil {
		return err
	}

	if !step.confirmed("Disable build pipelines for "+step.getenv("taito_project"), defaultYes) {
		return nil
	}

	return step.openBitbucketPipelines(
		"Disable build pipelines and build notifications (e.g. Slack)",
		"in BitBucket web user interface.",
	)
}

// startCodeBuildDocker starts the Docker daemon, which AWS CodeBuild
// does not run by itself.
func (step nativeStep) startCodeBuildDocker() error {
	if step.getenv("taito_mode") != "ci" || step.getenv("taito_container_registry") == "" {
		return nil
	}

	step.println("Starting dockerd (required for Docker builds on AWS CodeBuild)")

	return step.bash(
		`nohup /usr/bin/dockerd --host=unix:///var/run/docker.sock --host=tcp://127.0.0.1:2375 --storage-driver=overlay2 > /dev/null 2>&1 &`,
	)
}

func (step nativeStep) codeBuildConsole() string {
	return "https://console.aws.amazon.com/codesuite/codebuild/projects?region=" + step.getenv(
		"taito_provider_region",
	)
}

// guideCodeBuildProject guides creating the CodeBuild project.
func (step nativeStep) guideCodeBuildProject() error {
	if err := step.require(
		"taito_zone", "taito_provider_region", "taito_vc_repository", "taito_project", "taito_env",
	); err != nil {
		return err
	}

	project, zone, env := step.getenv(
		"taito_project",
	), step.getenv(
		"taito_zone",
	), step.getenv(
		"taito_env",
	)
	fallback := step.guideSetupDefault(
		"NOTE: You most likely already have created the AWS CodeBuild build project.",
	)

	if !step.confirmed("Create a AWS CodeBuild build project for "+project+" in "+zone, fallback) {
		return nil
	}

	provider := cmp.Or(step.getenv("taito_vc_provider"), "GitHub")
	image := cmp.Or(step.getenv("taito_ci_image"), "ghcr.io/taitounited/taito-cli:ci-aws")
	lines := []string{"", "Create a new AWS CodeBuild build project with the following settings",
		"if one does not exist already.", ""}
	lines = append(lines, sectionHeader("Basic configuration")...)
	lines = append(
		lines,
		"Project",
		"- Project name: "+project,
		"",
		"Source",
		"- Source provider: "+provider,
		"- Repository: "+step.getenv("taito_vc_repository"),
		"",
		"Primary source webhook events",
		"- Rebuild every time a code change is pushed to this repository: yes",
	)

	for _, branch := range []string{"demo", "dev", "test", "uat", "qa", "stag", "canary", "master"} {
		lines = append(
			lines,
			"- Filter group for "+branch+" branch:",
			"  * Event type: PUSH",
			"  * HEAD_REF: refs/heads/"+branch,
		)
	}

	lines = append(
		lines,
		"",
		"Environment",
		"- Environment image:",
		"  * Custom image",
		"  * Environment type: Linux",
		"  * Other registry",
		"  * External registry URL: "+image,
		"- PRIVILEGED: TRUE  (we want to build, push, and pull Docker images)",
		"- Service role: Existing service role",
		"- Role ARN: Role ARN of "+project+"-"+env+"-cicd role",
	)

	if step.getenv("kubernetes_name") == "" {
		lines = append(
			lines,
			"- VPC: Use virtual private cloud of "+zone+", for example",
			"  * VPC: "+zone+"-vpc",
			"  * Subnets: "+zone+"-vpc-private-"+step.getenv(
				"taito_provider_region",
			)+"a",
			"  * Security groups: default",
		)
	}

	lines = append(lines, "- Environment variables: taito_image="+image, "")
	lines = append(lines, sectionHeader("OPTIONAL: Advanced configuration")...)
	lines = append(lines, branchProtectionTip(provider)...)
	lines = append(
		lines,
		"b) Deploy manually to staging, canary, and production environments",
		"",
		"   Do not set source webhook events for stag/canary/master branches.",
		"",
		"c) Phases: Build automatically, deploy manually",
		"",
		"   Create another build project for the deploy phase:",
		"   - Project name: "+project+"-deploy",
		"   - Environment variables: taito_ci_phases=deploy,test,release",
		"   - No primary source webhook events (deploy is triggered manually)",
		"   - Set all other settings as defined previously",
		"",
		"   Modify the original build project:",
		"   - Environment variables: taito_ci_phases=build",
		"   - Optional: remove all other webhook events but dev",
		"",
		"d) Execute CI/CD steps without Taito CLI",
		"",
		ciWithoutTaito,
		"",
		"Press enter to open build trigger management",
	)

	if err := step.guideBrowser(step.codeBuildConsole(), lines...); err != nil {
		return err
	}

	step.pause("Press enter when ready")

	return nil
}

func (step nativeStep) guideCodeBuildProjectRemoval() error {
	if err := step.require("taito_zone", "taito_provider_region", "taito_project"); err != nil {
		return err
	}

	if !step.confirmed(
		"Remove build trigger of "+step.getenv("taito_project")+" from "+step.getenv("taito_zone"),
		defaultYes,
	) {
		return nil
	}

	return step.guideTriggerRemoval(step.codeBuildConsole())
}

// guideAzureDevOpsProject guides creating the Azure DevOps project and
// pipeline.
func (step nativeStep) guideAzureDevOpsProject() error {
	if err := step.require(
		"taito_zone", "taito_provider_region", "taito_vc_repository", "taito_project", "taito_env",
	); err != nil {
		return err
	}

	project := step.getenv("taito_project")
	fallback := step.guideSetupDefault(
		"NOTE: You most likely already have created the Azure DevOps project.",
	)

	if !step.confirmed(
		"Create Azure DevOps project for "+project+" in "+step.getenv("taito_zone"),
		fallback,
	) {
		return nil
	}

	provider := cmp.Or(step.getenv("taito_vc_provider"), "GitHub")
	organization := cmp.Or(step.getenv("taito_ci_organization"), step.getenv("taito_organization"))

	if err := step.guideBrowser(
		"https://dev.azure.com/"+organization+"/",
		"",
		"Create a new Azure DevOps project with the following settings if one does not exist already.",
		"",
		"- Project name: "+project,
		"- Visibility: Private",
		"",
		"Then create a new pipeline for the project with the following settings if one does not exist already. Save it but do not run it yet.",
		"",
		"- Source code location: "+provider,
		"- Repository: "+step.getenv("taito_vc_repository"),
		"- Configuration: Existing Azure Pipelines YAML file (/azure-pipelines.yaml)",
		"",
		"Press enter to open Azure DevOps management",
	); err != nil {
		return err
	}

	step.pause("Press enter when ready")

	if !step.confirmed("Show advanced CI/CD configuration tips", defaultNo) {
		return nil
	}

	step.pause(
		slices.Concat(
			[]string{""},
			sectionHeader("OPTIONAL: Advanced configuration"),
			branchProtectionTip(provider),
			[]string{
				"b) Deploy manually to staging, canary, and production environments",
				"",
				"   Modify current pipeline on DevOps web console:",
				"   - Override YAML triggers: demo, dev, test, uat",
				"",
				"   Deploy manually with '" + commandName() + " ci run:ENV' or create another pipeline with:",
				"   - Override YAML triggers: -",
				"",
				"c) Phases: Always build automatically, and deploy manually",
				"",
				"   Modify current pipeline on DevOps web console:",
				"   - Variables: TAITO_CI_PHASES=build",
				"",
				"   Deploy manually with '" + commandName() + " ci run:ENV' or create another pipeline with:",
				"   - Variables: TAITO_CI_PHASES=deploy,test,release",
				"   - Override YAML triggers: -",
				"",
				"d) Execute CI/CD steps without Taito CLI",
				"",
				ciWithoutTaito,
				"",
				"Press enter when ready",
			},
		)...)

	return nil
}
