package bridge

// environmentSteps are the steps that create, update and delete
// environments and zones, other than those of secrets and clouds.
func environmentSteps() []commandStep {
	return []commandStep{
		// env apply
		newStep("env-apply", "basic", "env.clean", 5, "Remove generated files with --clean", (nativeStep).cleanEnvironment),
		newStep("env-apply", "azure", "resource-groups", 5, "Create the resource groups that Terraform expects", (nativeStep).azureResourceGroups),
		newStep("env-apply", "gcp-ci", "ci.guide", 12, "Guide the setup of the Cloud Build trigger", (nativeStep).guideBuildTrigger),
		newStep("env-apply", "bitbucket-ci", "ci.guide", 50, "Guide the setup of Bitbucket Pipelines", (nativeStep).guideBitbucketPipelines),
		newStep("env-apply", "azure-ci", "ci.guide", 70, "Guide the setup of the Azure DevOps project", (nativeStep).guideAzureDevOpsProject),
		newStep("env-apply", "npm", "install", 80, "Install the npm libraries of a local environment", (nativeStep).npmInstallLocally),
		newStep("env-apply", "aws", "functions.restart-tip", 90, "Explain how to restart functions", (nativeStep).awsFunctionRestartTip),
		newStep("env-apply", "aws-ci", "ci.guide", 90, "Guide the setup of the CodeBuild project", (nativeStep).guideCodeBuildProject),
		newStep("env-apply", "github-ci", "ci.guide", 90, "Guide the setup of the GitHub Actions secrets", (nativeStep).guideGitHubSecrets),
		newStep("secret-rotate", "aws", "functions.restart-tip", 90, "Explain how to restart functions", (nativeStep).awsFunctionRestartTip),

		// env destroy
		newStep("env-destroy", "basic", "env.confirm", 5, "Confirm deleting the environment", (nativeStep).confirmEnvironmentDestroy),
		newStep("env-destroy", "aws-ci", "ci.guide", 50, "Guide the removal of the CodeBuild project", (nativeStep).guideCodeBuildProjectRemoval),
		newStep("env-destroy", "bitbucket-ci", "ci.guide", 50, "Guide the removal of Bitbucket Pipelines", (nativeStep).guideBitbucketPipelinesRemoval),
		newStep("env-destroy", "gcp-ci", "ci.guide", 50, "Guide the removal of the Cloud Build trigger", (nativeStep).guideBuildTriggerRemoval),

		// auth
		newStep("auth", "ssh", "ssh.note", 20, "Explain which SSH keys are used", (nativeStep).sshAuthNote),
		newStep("auth", "kubectl-zone", "kubernetes.context", 50, "Set the default Kubernetes context", (nativeStep).kubeAuth),
		newStep("auth", "basic", "admin.save", 80, "Encrypt and save the administrator credentials", (nativeStep).saveAdminCredentials),

		// zone apply
		newStep("zone-apply", "azure-zone", "event-grid", 6, "Enable Azure Event Grid", (nativeStep).azureZoneEventGrid),
		newStep("zone-apply", "terraform-zone", "terraform.apply", 10, "Apply the Terraform module of the zone", (nativeStep).zoneApplyTerraform),
		newStep("zone-apply", "azure-zone", "private-dns", 15, "Show the DNS entry of a private API server", (nativeStep).azureZonePrivateDNS),
		newStep("zone-apply", "ansible-zone", "ansible.apply", 20, "Configure the servers with Ansible", (nativeStep).zoneApplyAnsible),
		newStep("zone-apply", "helm-zone", "charts.install", 50, "Install the Helm charts of the zone", (nativeStep).zoneInstallCharts),
		newStep("zone-apply", "kubectl-zone", "namespace.common", 54, "Create the common namespace", (nativeStep).zoneCreateCommonNamespace),
		newStep("zone-apply", "kubectl-zone", "certificate.default", 56, "Store a self-signed default certificate for the Gateway", (nativeStep).zoneCreateDummyCertificate),
		newStep("zone-apply", "kubectl-zone", "registry.secret", 57, "Create the container registry secret", (nativeStep).zoneCreateRegistrySecret),
		newStep("zone-apply", "kubectl-zone", "namespace.labels", 58, "Label the kube-system namespace", (nativeStep).zoneLabelSystemNamespace),
		newStep("zone-apply", "do-zone", "registry", 60, "Guide the creation of the container registry", (nativeStep).doZoneRegistry),
		newStep("zone-apply", "upcloud-zone", "gateway.crds", 60, "Install the Gateway API resources", (nativeStep).upcloudZoneGatewayCRDs),
		newStep("zone-apply", "do-zone", "registry.secret", 61, "Create the container registry secret", (nativeStep).doZoneRegistrySecret),
		newStep("zone-apply", "upcloud-zone", "gateway.cilium", 62, "Enable the Cilium Gateway", (nativeStep).upcloudZoneCiliumGateway),
		newStep("zone-apply", "gcp-zone", "build-pool", 63, "Create the Cloud Build worker pool", (nativeStep).zoneCreateBuildWorkerPool),
		newStep("zone-apply", "do-zone", "team-id", 65, "Set the DigitalOcean team ID", (nativeStep).doZoneTeamID),
		newStep("zone-apply", "gcp-zone", "uptime.channels", 66, "Configure the uptime notification channels", (nativeStep).zoneConfigureUptimeChannels),
		newStep("zone-apply", "gcp-zone", "uptime.alerts", 67, "Enable the uptime alerts", (nativeStep).zoneEnableUptimeAlerts),
		newStep("zone-apply", "terraform-zone", "placeholders", 80, "Replace the example values of a new zone", (nativeStep).zoneReplacePlaceholders),

		// zone apply continue
		newStep("zone-apply-continue", "terraform-zone", "terraform.continue", 83, "Enable the remote state or apply the module again", (nativeStep).zoneContinueTerraform),
		newStep("zone-apply-continue", "terraform-zone", "bastion.keys", 84, "Move the bastion SSH keys to ~/.ssh", (nativeStep).zoneMoveBastionKeys),
		newStep("zone-apply-continue", "terraform-zone", "terraform.details", 85, "Show the zone details", (nativeStep).zoneShowTerraformDetails),
		newStep("zone-apply-continue", "aws-zone", "dns", 95, "Guide the DNS setup", (nativeStep).awsZoneDNS),
		newStep("zone-apply-continue", "kubectl-zone", "dns", 95, "Guide the DNS setup", (nativeStep).zoneConfigureDNS),

		// zone destroy
		newStep("zone-destroy", "helm-zone", "charts.delete", 20, "Delete the Helm charts of the zone", (nativeStep).zoneDeleteCharts),
		newStep("zone-destroy", "gcp-zone", "build-pools.list", 53, "List the worker pools to delete by hand", (nativeStep).zoneListBuildWorkerPools),
		newStep("zone-destroy", "ansible-zone", "ansible.destroy", 80, "Remove the servers", (nativeStep).zoneDestroyServers),
		newStep("zone-destroy", "terraform-zone", "terraform.destroy", 80, "Destroy the Terraform module of the zone", (nativeStep).zoneDestroyTerraform),

		// other zone commands
		newStep("zone-init", "terraform-zone", "terraform.init", 10, "Initialize the Terraform module of the zone", (nativeStep).zoneInitTerraform),
		newStep("zone-status", "kubectl-zone", "kubernetes.status", 50, "Show the cluster status", (nativeStep).zoneKubeStatus),
		newStep("zone-status", "helm-zone", "charts.list", 60, "List the Helm charts", (nativeStep).zoneListCharts),
		newStep("zone-status", "terraform-zone", "terraform.output", 80, "Show the Terraform outputs", (nativeStep).zoneTerraformOutput),
		newStep("pool-drain", "kubectl-zone", "pool.drain", 50, "Drain the nodes of a node pool", (nativeStep).zoneDrainPool),
		newStep("terraform-apply", "terraform-zone", "terraform.apply", 10, "Apply the Terraform module of the zone", (nativeStep).zoneTerraformApply),
		newStep("terraform-destroy", "terraform-zone", "terraform.destroy", 10, "Destroy the Terraform module of the zone", (nativeStep).zoneTerraformDestroy),
	}
}
