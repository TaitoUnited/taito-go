package bridge

import (
	"context"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/prompt"
)

func (step nativeStep) gcloudClient() gcloud.Client {
	return gcloud.Client{Runner: step.runner, Streams: step.interactiveStreams()}
}

// gcloudAuth reads the Google Cloud authentication settings of the zone.
func gcloudAuth(
	ctx context.Context,
	getenv func(string) string,
	mode string,
	input io.Reader,
	output io.Writer,
) gcloud.Auth {
	auth := gcloud.Auth{
		Project: getenv("taito_zone"), Environment: getenv("taito_target_env"),
		Mode: mode, Regional: getenv("kubernetes_regional") == "true",
		Location: getenv("taito_provider_zone"), Command: commandName(),
		BeforeInit: func() error {
			fmt.Fprintln(
				output,
				"Taito uses the project and region in its configuration. Choose any defaults in gcloud init.",
			)
			fmt.Fprintln(output, "Press Enter to continue.")

			_, err := prompt.ReadLineContext(ctx, input)

			return err
		},
	}

	if auth.Regional {
		auth.Location = getenv("taito_provider_region")
	}

	if getenv("gcp_kubernetes_enabled") != "false" {
		auth.Cluster = getenv("kubernetes_name")
	}

	return auth
}

// gcloudAuthenticate logs in to Google Cloud and the Kubernetes cluster of
// the project or zone. The mode is reset, cluster or "", with or without a
// leading --.
func (step nativeStep) gcloudAuthenticate(mode string) error {
	if provider := step.getenv("taito_provider"); provider != "gcp" {
		step.println("Skipping authentication because taito_provider = " + provider)
		return nil
	}

	auth := gcloudAuth(
		step.ctx,
		step.getenv,
		strings.TrimPrefix(mode, "--"),
		step.stdin(),
		step.streams.Stdout,
	)

	return step.gcloudClient().Authenticate(step.ctx, auth)
}

// gcloudAuthCommand is taito auth: a --reset or --cluster argument selects
// the mode.
func (step nativeStep) gcloudAuthCommand() error {
	return step.gcloudAuthenticate(step.first())
}

// zoneGCloudLogin authenticates before every zone command.
func (step nativeStep) zoneGCloudLogin() error {
	step.title()
	return step.gcloudAuthenticate("")
}

func (step nativeStep) zoneGCloudClusterCredentials() error {
	return step.zoneClusterCredentials(func(cluster string) error {
		auth := gcloudAuth(step.ctx, step.getenv, "", step.stdin(), step.streams.Stdout)
		auth.Cluster = cluster

		return step.gcloudClient().ClusterCredentials(step.ctx, auth)
	})
}

func (step nativeStep) gcloud(args ...string) error {
	return step.tool("gcloud", args...)
}

// zoneCreateBuildWorkerPool creates the optional private Cloud Build worker
// pool in the zone network.
func (step nativeStep) zoneCreateBuildWorkerPool() error {
	if !step.confirmed("Create Cloud Build worker pool (optional)", defaultNo) {
		return nil
	}

	if err := step.require("taito_zone"); err != nil {
		return err
	}

	network := step.terraformOutput("network_id")
	step.println("Using network: " + network)
	zone := step.getenv("taito_zone")
	// Other regions are not supported for peered worker pools yet.
	return step.gcloud("--project", zone, "beta", "builds", "worker-pools", "create", zone,
		"--peered-network="+network, "--region=us-central1")
}

// consoleURL returns a Google Cloud console page of the zone project.
// googleConsoleURL is a page of the Google Cloud console for a project, as
// the Google account of taito_google_authuser when it is set.
func googleConsoleURL(getenv func(string) string, page, project string) string {
	query := url.Values{"project": {project}}

	if user := getenv("taito_google_authuser"); user != "" {
		query.Set("authuser", user)
	}

	return "https://console.cloud.google.com/" + page + "?" + query.Encode()
}

// consoleURL is a page of the Google Cloud console for the zone.
func (step nativeStep) consoleURL(page string) string {
	return googleConsoleURL(step.getenv, page, step.getenv("taito_zone"))
}

func (step nativeStep) openConsole(page string) error {
	return step.openBrowser(step.consoleURL(page))
}

// guideTriggerRemoval guides deleting the build trigger of the project on
// the page at address.
func (step nativeStep) guideTriggerRemoval(address string) error {
	if err := step.guideBrowser(
		address,
		"Delete trigger manually. Press enter to open build trigger management.",
	); err != nil {
		return err
	}

	step.pause("Press enter when you have deleted the trigger.")

	return nil
}

// zoneConfigureUptimeChannels guides the manual setup of the monitoring
// notification channels, which need a Slack token Terraform cannot handle.
func (step nativeStep) zoneConfigureUptimeChannels() error {
	switch {
	case step.getenv("taito_uptime_provider") != "gcp":
		step.println("Not using GCP for uptime monitoring")
		return nil
	case step.getenv("taito_uptime_channels") != "":
		step.println("Uptime channels already configured")
		return nil
	case !step.confirmed("Configure uptime monitoring channels for Google Cloud", defaultYes):
		return nil
	}

	if err := step.require("taito_zone"); err != nil {
		return err
	}

	zone := step.getenv("taito_zone")
	critical := step.getenv("taito_messaging_critical_channel")
	step.pause(
		"",
		"Monitoring notification channels are currently configured manually instead of",
		"using Terraform, because of Slack auth token handling.",
		"",
		"Add the following "+step.getenv(
			"taito_messaging_app",
		)+" channels with the Google Cloud web console:",
		"",
		"- "+step.getenv("taito_messaging_builds_channel"),
		"- "+critical,
		"- "+step.getenv("taito_messaging_monitoring_channel"),
		"",
		"Press enter to open Google Cloud notification channel settings in web browser",
	)

	if err := step.openConsole("monitoring/alerting/notifications"); err != nil {
		return err
	}

	step.pause("Press enter once done")
	step.println("")

	if step.gcloud("-q", "--project", zone, "beta", "monitoring", "channels", "list") != nil {
		step.println("ERROR: Listing channels failed.")
	}

	line := "----------------------------------------------------------------------------"
	step.pause("", line,
		"Channels are shown above. Configure taito_uptime_channels setting in",
		"taito-config.sh using the "+critical+" channel name. For example:", "",
		`taito_uptime_channels="projects/`+zone+`/notificationChannels/1234567890"`,
		line, "", "Press enter once done")

	return nil
}

func (step nativeStep) zoneEnableUptimeAlerts() error {
	if step.getenv("taito_uptime_provider") != "gcp" ||
		!step.confirmed("Enable suggested uptime check alerts?", defaultYes) {
		return nil
	}

	if err := step.require("taito_zone"); err != nil {
		return err
	}

	line := "------------------------------------------------------------------"
	step.pause("", line,
		"Enable suggested uptime alerts on Google Cloud web console.",
		"You can see the suggested alerts on the top right corner of the",
		"uptime checks page.", line, "",
		"Press enter to open Google Cloud uptime checks page in web browser")

	if err := step.openConsole("monitoring/uptime"); err != nil {
		return err
	}

	step.pause("Press enter once done")

	return nil
}

// zoneListBuildWorkerPools lists the worker pools to delete by hand before
// the zone is destroyed.
func (step nativeStep) zoneListBuildWorkerPools() error {
	if !step.confirmed("Destroy Cloud Build worker pools", defaultYes) {
		return nil
	}

	if err := step.require("taito_provider_region", "taito_zone"); err != nil {
		return err
	}

	step.println("Worker pools:", "")

	region, project := step.getenv("taito_provider_region"), step.getenv("taito_zone")

	if err := step.gcloud(
		"beta", "builds", "worker-pools", "list", "--region="+region, "--project="+project,
	); err != nil {
		return err
	}

	step.pause(
		"",
		"Delete each worker pools with 'gcloud beta builds worker-pools delete POOL'.",
		"Press enter when done.",
	)

	return nil
}
