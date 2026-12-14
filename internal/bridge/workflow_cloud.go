package bridge

import (
	"strings"

	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// cloudPlugin places a cloud provider plugin in the workflows. Each step
// that it implements adds a step; nil steps add none. The plugins of a
// cloud's projects and zones are separate.
type cloudPlugin struct {
	plugin string
	label  string
	// authenticate signs in to the cloud, for taito auth.
	authenticate nativeHandler
	// prepare prepares the cloud before every command of a project, for
	// example by setting the region and authenticating CI/CD.
	prepare nativeHandler
	// prepareZone authenticates before zone commands.
	prepareZone nativeHandler
	// clusterCredentials fetches the Kubernetes credentials of a zone when
	// it is applied.
	clusterCredentials nativeHandler
	// guideCI guides the setup of the cloud credentials of CI/CD when an
	// environment is applied.
	guideCI nativeHandler
	// prepareOrder and ciOrder are the order numbers of the prepare and
	// CI/CD credential steps.
	prepareOrder, ciOrder int
	// when limits the prepare step; nil means always.
	when func(nativeStep) bool
}

var cloudPlugins = []cloudPlugin{
	{
		plugin:       "aws",
		label:        "AWS",
		authenticate: (nativeStep).awsAuthenticate,
		prepare:      (nativeStep).awsPrepare,
		guideCI:      (nativeStep).awsGuideCICredentials,
		prepareOrder: 10,
		ciOrder:      85,
	},
	// Sets the region for every command and authenticates for zone commands.
	{
		plugin:             "aws-zone",
		label:              "AWS",
		authenticate:       (nativeStep).awsAuthenticate,
		prepare:            (nativeStep).awsZonePrepare,
		clusterCredentials: (nativeStep).awsZoneClusterCredentials,
		prepareOrder:       10,
	},
	{
		plugin:       "azure",
		label:        "Azure",
		authenticate: (nativeStep).azureAuthenticate,
		prepare:      (nativeStep).azurePrepare,
		guideCI:      (nativeStep).azureGuideCICredentials,
		prepareOrder: 10,
		ciOrder:      85,
	},
	{
		plugin:             "azure-zone",
		label:              "Azure",
		authenticate:       (nativeStep).azureAuthenticate,
		prepareZone:        (nativeStep).azureZonePrepare,
		clusterCredentials: (nativeStep).azureZoneClusterCredentials,
	},
	{
		plugin:       "do",
		label:        "DigitalOcean",
		authenticate: (nativeStep).doAuth,
		prepare:      (nativeStep).doPrepare,
		guideCI:      (nativeStep).doGuideCICredentials,
		prepareOrder: 50,
		ciOrder:      80,
	},
	{
		plugin:             "do-zone",
		label:              "DigitalOcean",
		authenticate:       (nativeStep).doAuth,
		prepareZone:        (nativeStep).doZonePrepare,
		clusterCredentials: (nativeStep).doZoneClusterCredentials,
	},
	// Authenticates once per command chain; see gcpPrepare.
	{
		plugin:       "gcp",
		label:        "Google Cloud",
		authenticate: (nativeStep).gcloudAuthCommand,
		prepare:      (nativeStep).gcpPrepare,
		prepareOrder: 10,
		when:         gcpPrepareApplies,
	},
	{
		plugin:             "gcp-zone",
		label:              "Google Cloud",
		authenticate:       (nativeStep).gcloudAuthCommand,
		prepareZone:        (nativeStep).zoneGCloudLogin,
		clusterCredentials: (nativeStep).zoneGCloudClusterCredentials,
	},
	{
		plugin:       "openshift",
		label:        "OpenShift",
		authenticate: (nativeStep).openshiftAuth,
		prepare:      (nativeStep).openshiftPrepare,
		prepareOrder: 50,
		when:         func(step nativeStep) bool { return step.ci() || commandIs(step, "env-apply") },
	},
	// Projects authenticate in the prepare step; they have no auth step.
	{plugin: "upcloud", label: "UpCloud", prepare: (nativeStep).upcloudPrepare, prepareOrder: 10},
	{
		plugin:             "upcloud-zone",
		label:              "UpCloud",
		authenticate:       (nativeStep).upcloudAuth,
		prepareZone:        (nativeStep).upcloudPrepare,
		clusterCredentials: (nativeStep).upcloudZoneKubeconfig,
	},
}

// cloudSteps are the steps of the cloud plugins.
func cloudSteps() []commandStep {
	var steps []commandStep

	add := func(command string, step goStep) {
		if step.Run != nil {
			steps = append(steps, commandStep{command, step})
		}
	}

	for _, provider := range cloudPlugins {
		add("auth", goStep{Plugin: provider.plugin, Name: "cloud.auth", Order: 20,
			Description: "Authenticate to " + provider.label, Run: provider.authenticate})
		add(
			"",
			goStep{
				Plugin:      provider.plugin,
				Name:        "cloud.prepare",
				Phase:       workflow.Before,
				Order:       provider.prepareOrder,
				Description: "Prepare " + provider.label + " for the command",
				When:        provider.when,
				Run:         provider.prepare,
			},
		)
		add(
			"",
			goStep{
				Plugin:      provider.plugin,
				Name:        "zone.auth",
				Phase:       workflow.Before,
				Order:       10,
				Description: "Authenticate to " + provider.label + " for zone commands",
				When:        func(step nativeStep) bool { return strings.HasPrefix(step.getenv("taito_command"), "zone-") },
				Run:         provider.prepareZone,
			},
		)
		add("zone-apply", goStep{
			Plugin:      provider.plugin,
			Name:        "zone.cluster",
			Order:       50,
			Description: "Fetch the Kubernetes credentials of the zone",
			Run:         provider.clusterCredentials,
		})
		add(
			"env-apply",
			goStep{
				Plugin:      provider.plugin,
				Name:        "ci.credentials",
				Order:       provider.ciOrder,
				Description: "Guide the setup of " + provider.label + " credentials for CI/CD",
				Run:         provider.guideCI,
			},
		)
	}

	return steps
}
