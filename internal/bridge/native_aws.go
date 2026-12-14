package bridge

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/aws"
)

const iamUsersConsole = "https://console.aws.amazon.com/iam/home?#users"

func (step nativeStep) awsClient() aws.Client {
	client := aws.Client{
		Runner:    step.runner,
		Streams:   step.interactiveStreams(),
		Inherited: step.variables(),
		Region:    step.getenv("taito_provider_region"),
	}

	client.Profile, _ = aws.Profile(step.getenv)

	return client
}

// awsAuthenticate configures the credential profile when it has none or when
// --reset is given, and fetches the cluster credentials.
func (step nativeStep) awsAuthenticate() error {
	client := step.awsClient()
	_, profile := aws.Profile(step.getenv)

	if !client.Configured(step.ctx) || step.hasArg("--reset") {
		if err := step.guideBrowser(
			iamUsersConsole,
			"Authenticating with profile name '"+profile+"'.",
			"",
			"Provide access keys with proper access rights. Instructions:",
			"https://docs.aws.amazon.com/cli/latest/userguide/cli-chap-configure.html#cli-quick-configuration",
			"",
			"Recommended settings:",
			"- Access type: Programmatic access",
			"- Policies: AdministratorAccess",
			"- Default region: "+client.Region,
			"- Default output format: text",
			"",
			"Press enter to open the AWS IAM console for retrieving the access keys",
		); err != nil {
			return err
		}

		step.println("")

		if err := client.Configure(step.ctx); err != nil {
			return err
		}
	} else {
		step.println("Already authenticated with profile '"+profile+"'.", reauthenticateTip())
	}

	if err := client.DisableURLParameterFetch(step.ctx); err != nil {
		return err
	}

	if step.getenv("kubernetes_name") != "" {
		step.warnKubeAuth(step.awsKubeconfig())
	}

	return nil
}

func (step nativeStep) awsKubeconfig() error {
	log, done := step.verboseOutput()

	defer done()

	return step.awsClient().UpdateKubeconfig(step.ctx, step.getenv("kubernetes_name"), log)
}

// awsDefaults exports the region and profile for the later steps.
func (step nativeStep) awsDefaults() error {
	if err := step.require("taito_provider_region"); err != nil {
		return err
	}

	if err := exportTool("AWS_DEFAULT_REGION", step.getenv("taito_provider_region")); err != nil {
		return err
	}

	if step.getenv("AWS_ACCESS_KEY_ID") == "" {
		return exportTool(
			"AWS_PROFILE",
			cmp.Or(step.getenv("taito_provider_user_profile"), step.getenv("taito_organization")),
		)
	}

	return nil
}

// awsPrepare sets the AWS defaults and authenticates for env apply, CI/CD
// runs, the container registry and the cluster.
func (step nativeStep) awsPrepare() error {
	if err := step.awsDefaults(); err != nil {
		return err
	}

	if err := step.authenticateForEnvApply(step.awsAuthenticate); err != nil {
		return err
	}

	if !step.ci() && step.getenv("AWS_ACCESS_KEY_ID") == "" {
		return nil
	}

	if step.getenv("taito_ci_provider") != "aws" {
		for _, name := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY"} {
			if step.getenv(name) == "" {
				return step.missingCIVariable(
					"ERROR: "+name+" environment variable not set.",
					"Configure "+name+" in your CI/CD settings.",
				)
			}
		}
	}

	if step.getenv("taito_container_registry_provider") == "aws" {
		err := step.fetchCredentials(
			"container_registry",
			"Elastic Container Registry",
			func() error {
				host, _, _ := strings.Cut(step.getenv("taito_container_registry"), "/")
				return step.awsClient().LoginToRegistry(step.ctx, host)
			},
		)

		if err != nil {
			return err
		}
	}

	return step.fetchCredentials("kubernetes", "Kubernetes", step.awsKubeconfig)
}

// awsZonePrepare authenticates before every zone command.
func (step nativeStep) awsZonePrepare() error {
	if err := step.require("taito_provider_region"); err != nil {
		return err
	}

	if err := exportTool("AWS_DEFAULT_REGION", step.getenv("taito_provider_region")); err != nil {
		return err
	}

	if !strings.HasPrefix(step.getenv("taito_command"), "zone-") {
		return nil
	}

	step.title()

	return step.awsAuthenticate()
}

func (step nativeStep) awsZoneClusterCredentials() error {
	return step.zoneClusterCredentials(func(string) error { return step.awsKubeconfig() })
}

func (step nativeStep) awsZoneDNS() error {
	domain := step.getenv("taito_default_domain")

	if domain == "" {
		return nil
	}

	if err := step.require("taito_provider_region"); err != nil {
		return err
	}

	region := step.getenv("taito_provider_region")

	if err := step.guideBrowser(
		"https://console.aws.amazon.com/route53/home?region="+region+"#hosted-zones:",
		"If you want to manage your "+domain+" DNS settings in AWS,",
		"you may need to add NS records for the main domain. You can check",
		domain+" hosted zone NS records from AWS console.",
		"",
		"Press enter to open hosted zones on AWS console",
	); err != nil {
		return err
	}

	step.pause("", "Press enter once you have configured DNS")

	return nil
}

// awsAssetsLocation points serverless static content at its S3 bucket.
func (step nativeStep) awsAssetsLocation() error {
	bucket := step.getenv("taito_static_assets_bucket")

	if bucket == "" || step.getenv("kubernetes_name") != "" {
		return nil
	}

	location := "https://" + bucket + ".s3.amazonaws.com/" + step.getenv("taito_static_assets_path")
	step.println("Setting public assets location: " + location)
	step.set("taito_static_assets_location", location)

	return nil
}

// awsPublishAssets copies a function package or static content of the
// current target to S3 under the image tag, and under its untested tag on
// CI builds.
func (step nativeStep) awsPublishAssets() error {
	if err := step.require("taito_target", "taito_project", "taito_zone"); err != nil {
		return err
	}

	if !step.targetOfType("function", "static_content") {
		return nil
	}

	if imagesExist() || step.ciSkipsBuild() {
		return nil
	}

	target, tag := step.getenv("taito_target"), step.first()

	var source, base, name string

	recursive := false
	cdn := step.getenv("taito_cdn_project_path")

	switch {
	case step.targetOfType("function"):
		if err := step.require("taito_functions_bucket", "taito_functions_path"); err != nil {
			return err
		}

		source = filepath.Join("tmp", target+".zip")
		base = "s3://" + step.getenv(
			"taito_functions_bucket",
		) + "/" + step.getenv(
			"taito_functions_path",
		)
		name = target + ".zip"
	case !step.targetOfType("container") || cdn != "" && cdn != "-":
		if err := step.require(
			"taito_static_assets_bucket",
			"taito_static_assets_path",
		); err != nil {
			return err
		}

		service := filepath.Join("tmp", target, "service")

		if err := stageIndex(service); err != nil {
			return err
		}

		source, recursive = service, true
		base = "s3://" + step.getenv(
			"taito_static_assets_bucket",
		) + "/" + step.getenv(
			"taito_static_assets_path",
		)
		name = target
	default:
		step.println("No need for copying assets to storage bucket")
		return nil
	}

	tags := []string{tag}

	if untested := step.untestedImage(tag); untested != tag {
		tags = append(tags, untested)
	}

	for _, tag := range tags {
		destination := base + "/" + tag + "/" + name
		step.println("Copying " + target + " assets to " + destination)

		if err := step.awsClient().Copy(step.ctx, "./"+source, destination, recursive); err != nil {
			return err
		}
	}

	return nil
}

// stageIndex writes stage.html, which serves the site under the /stage/
// path of an API Gateway stage.
func stageIndex(service string) error {
	index, stage := filepath.Join(service, "index.html"), filepath.Join(service, "stage.html")
	data, err := os.ReadFile(index)

	if err != nil || fileExists(stage) {
		return nil //nolint:nilerr // Without an index there is nothing to stage.
	}

	staged := strings.ReplaceAll(string(data), `<base href="/`, `<base href="/stage/`)

	return os.WriteFile(stage, []byte(staged), 0o644) //nolint:gosec // Published web content.
}

// awsDistribution finds the CloudFront distribution of the CDN domain, or
// of the application domain.
func (step nativeStep) awsDistribution() (string, error) {
	client := step.awsClient()
	distribution, err := client.Distribution(step.ctx, step.getenv("taito_cdn_domain"))

	if err != nil || distribution != "" {
		return distribution, err
	}

	return client.Distribution(step.ctx, step.getenv("taito_domain"))
}

func (step nativeStep) awsInvalidateCDN() error {
	paths := step.args

	if len(paths) == 0 {
		paths = strings.Fields(step.getenv("taito_cdn_invalidation_paths"))
	}

	return step.invalidateCDN(paths, "CDN not found.")
}

func (step nativeStep) awsInvalidateDeployedCDN() error {
	paths := strings.Fields(step.getenv("taito_cdn_invalidation_paths"))

	if len(paths) == 0 {
		step.println("CDN needs no invalidation.")
		return nil
	}

	return step.invalidateCDN(paths, "CDN needs no invalidation.")
}

// invalidateCDN invalidates paths in the CloudFront distribution of the
// environment, or prints notFound without one.
func (step nativeStep) invalidateCDN(paths []string, notFound string) error {
	distribution, err := step.awsDistribution()

	if err != nil {
		return err
	}

	if distribution == "" {
		step.println(notFound)
		return nil
	}

	step.println("Invalidating the following CDN resources: " + strings.Join(paths, " "))

	return step.awsClient().Invalidate(step.ctx, distribution, paths)
}

// awsGuideCICredentials guides adding the CI/CD user's access keys to a
// CI/CD provider outside AWS.
func (step nativeStep) awsGuideCICredentials() error {
	if err := step.require("taito_env"); err != nil {
		return err
	}

	if step.getenv("taito_ci_provider") == "aws" ||
		!step.confirmed("Configure AWS credentials for CI/CD pipeline", defaultYes) {
		return nil
	}

	if err := step.guideBrowser(
		iamUsersConsole, "",
		"Press enter to open the AWS IAM console for retrieving the access keys",
		"of the CI/CD user.",
	); err != nil {
		return err
	}

	branch := strings.ToUpper(step.getenv("taito_branch"))
	step.pause("",
		"Now add AWS credentials ("+branch+"_AWS_ACCESS_KEY_ID, "+branch+"_AWS_SECRET_ACCESS_KEY)",
		"to your CI/CD pipeline according to your CI/CD provider instructions. If you",
		"configure them on organization/account level, you don't have to configure",
		"them for each project separately. You should mask and encrypt the",
		"AWS_SECRET_ACCESS_KEY value if your CI/CD provides such an option.", "",
		"Press enter when done.")
	step.println("")

	return nil
}

// awsFunctionRestartTip explains how to restart functions, which Taito
// cannot do.
func (step nativeStep) awsFunctionRestartTip() error {
	step.println(
		"TIP: Change function environment variables to force a restart of AWS functions.",
		"",
	)

	return nil
}

func (step nativeStep) awsFunctionLogs() error {
	if !step.targetOfType("function") {
		return nil
	}

	if err := step.require("taito_project", "taito_target_env"); err != nil {
		return err
	}

	region := step.getenv("taito_provider_region")
	group := step.getenv(
		"taito_project",
	) + "-" + step.getenv(
		"taito_target",
	) + "-" + step.getenv(
		"taito_target_env",
	)

	return step.openBrowser(
		"https://" + region + ".console.aws.amazon.com/cloudwatch/home?region=" + region +
			"#logsV2:log-groups$3FlogGroupNameFilter$3D" + group,
	)
}
