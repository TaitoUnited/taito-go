package bridge

import (
	"cmp"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/azure"
)

func (step nativeStep) azureClient() azure.Client {
	return azure.Client{
		Runner:    step.runner,
		Streams:   step.interactiveStreams(),
		Inherited: step.variables(),
	}
}

// azureAuthenticate logs in interactively unless already logged in, and
// fetches the cluster credentials.
func (step nativeStep) azureAuthenticate() error {
	client := step.azureClient()
	reset := step.hasArg("--reset")

	if reset || !client.LoggedIn(step.ctx) {
		if err := step.require("taito_provider_billing_account_id"); err != nil {
			return err
		}

		if err := step.guideBrowser(
			"https://microsoft.com/devicelogin", "Provide access to your Azure account.", "",
			"Press enter to start the login process.",
			"This'll open the authentication page automatically.",
		); err != nil {
			return err
		}

		tenant := cmp.Or(step.getenv("taito_provider_tenant"), step.getenv("taito_provider_org_id"))

		if err := client.Login(
			step.ctx,
			tenant,
			step.getenv("taito_provider_billing_account_id"),
		); err != nil {
			return err
		}
	} else {
		step.println("Already authenticated.", reauthenticateTip())
	}

	if step.getenv("kubernetes_name") != "" {
		step.println("Authenticating to Kubernetes")
		step.warnKubeAuth(step.azureClusterCredentials(reset))
	}

	return nil
}

// azureClusterCredentials fetches the AKS credentials unless the kubeconfig
// already has the user, or reset is set.
func (step nativeStep) azureClusterCredentials(reset bool) error {
	admin := step.getenv("kubernetes_admin")
	user := cmp.Or(admin, step.getenv("kubernetes_user"))

	if !reset && step.kubeconfigHasUser(user) {
		return nil
	}

	log, done := step.verboseOutput()

	defer done()

	return step.azureClient().ClusterCredentials(step.ctx, azure.Cluster{
		Name: step.getenv(
			"kubernetes_name",
		),
		ResourceGroup:    cmp.Or(step.getenv("azure_resource_group"), step.getenv("taito_zone")),
		Admin:            admin != "",
		Overwrite:        reset,
		ServicePrincipal: step.ci(),
	}, log)
}

// azurePrepare authenticates for env apply, and logs CI/CD service
// principals in to Azure, the container registry and the cluster.
func (step nativeStep) azurePrepare() error {
	if err := step.authenticateForEnvApply(step.azureAuthenticate); err != nil {
		return err
	}

	id := step.getenv("AZURE_CLIENT_ID")
	// util-test may run as another user.
	if !step.ci() && id == "" || step.getenv("taito_command") == "util-test" {
		return nil
	}

	secret, token := step.getenv("AZURE_CLIENT_SECRET"), step.getenv("taito_auth_id_token")

	if id == "" {
		return step.missingCIVariable(
			"ERROR: Configure AZURE_CLIENT_ID environment variable on your CI/CD settings.",
		)
	}

	if secret == "" && token == "" {
		return step.missingCIVariable(
			"ERROR: Configure either AZURE_CLIENT_SECRET environment variable or OIDC token",
			"federation on your CI/CD settings.",
		)
	}

	// kubelogin reads the service principal from these.
	if err := exportTool("AAD_SERVICE_PRINCIPAL_CLIENT_ID", id); err != nil {
		return err
	}

	if err := exportTool("AAD_SERVICE_PRINCIPAL_CLIENT_SECRET", secret); err != nil {
		return err
	}

	client := step.azureClient()

	if client.LoggedIn(step.ctx) {
		return nil
	}

	tenant := cmp.Or(step.getenv("taito_provider_tenant"), step.getenv("taito_provider_org_id"))

	if err := client.ServicePrincipalLogin(
		step.ctx,
		id,
		secret,
		token,
		tenant,
		step.getenv("taito_provider_billing_account_id"),
	); err != nil {
		return err
	}

	if step.getenv("taito_container_registry_provider") == "azure" {
		err := step.fetchCredentials(
			"container_registry",
			"Azure Container Registry",
			func() error {
				registry, _, _ := strings.Cut(step.getenv("taito_container_registry"), ".")
				log, done := step.verboseOutput()

				defer done()

				return client.LoginToRegistry(step.ctx, registry, log)
			},
		)

		if err != nil {
			return err
		}
	}

	return step.fetchCredentials(
		"kubernetes",
		"Kubernetes",
		func() error { return step.azureClusterCredentials(false) },
	)
}

// azureResourceGroups creates the resource groups that Terraform expects
// to exist.
func (step nativeStep) azureResourceGroups() error {
	if !step.chainHasPlugin("terraform") {
		return nil
	}

	step.println("Ensuring required Azure resource groups exist")

	var groups []string

	if step.getenv("taito_provider") == "azure" && step.getenv("taito_provider_org_id") != "" &&
		step.getenv("taito_resource_namespace_id") != "" {
		groups = append(groups, step.getenv("taito_resource_namespace_id"))
	}

	if step.getenv("taito_uptime_provider") == "azure" &&
		step.getenv("taito_uptime_provider_org_id") != "" {
		if err := step.require("taito_uptime_namespace_id"); err != nil {
			return err
		}

		groups = append(groups, step.getenv("taito_uptime_namespace_id"))
	}

	if len(groups) == 0 {
		return nil
	}

	if err := step.require(
		"taito_provider_region",
		"taito_provider_billing_account_id",
	); err != nil {
		return err
	}

	for _, group := range groups {
		created, err := step.azureClient().EnsureResourceGroup(
			step.ctx, group, step.getenv("taito_provider_region"),
			step.getenv("taito_provider_billing_account_id"),
		)

		if err != nil {
			return err
		}

		if created {
			step.println("Created resource group " + group)
		}
	}

	return nil
}

// azureGuideCICredentials guides adding the CI/CD app registration
// credentials to the CI/CD provider.
func (step nativeStep) azureGuideCICredentials() error {
	if err := step.require("taito_env"); err != nil {
		return err
	}

	if !step.confirmed("Configure Azure credentials for CI/CD pipeline", defaultYes) {
		return nil
	}

	branch := strings.ToUpper(step.getenv("taito_branch"))
	id, secret := branch+"_AZURE_CLIENT_ID", branch+"_AZURE_CLIENT_SECRET"
	app := step.getenv("taito_project") + "-" + step.getenv("taito_env") + "-cicd"
	provider := step.getenv("taito_vc_provider")

	if err := step.guideBrowser(
		"https://portal.azure.com/#blade/Microsoft_AAD_IAM/ActiveDirectoryMenuBlade/RegisteredApps",
		"",
		"Your CI/CD requires credentials for deploying the application to Azure.",
		"",
		"Configure "+id+" and "+secret+" secret variables",
		"for your CI/CD pipeline according to your CI/CD provider instructions.",
		"You can most likely retrieve them from Azure Portal like this:",
		"",
		"Value for "+id+":",
		"- App registrations (in Azure Active Directory)",
		"- All applications",
		"- Search with '"+app+"' and select it",
		"- Copy the 'Application (client) ID' value and use it as value for "+id,
		"",
		"Value for "+secret+":",
		"- Certificates & secrets",
		"- Client secrets",
		"- New client secret",
		"- Enter some descriptive name for the secret (for example '"+provider+"')",
		"- Copy the randomly generated secret value and use it as value for "+secret,
		"",
		"Press enter to open Azure Active Directory app registrations",
	); err != nil {
		return err
	}

	step.pause("Press enter when done.")

	return nil
}

func (step nativeStep) azureZonePrepare() error {
	step.title()
	return step.azureAuthenticate()
}

func (step nativeStep) azureZoneEventGrid() error {
	if !step.confirmed(
		"Enable Azure Event Grid (required for listening Azure events)",
		defaultYes,
	) {
		return nil
	}

	step.println("Registering...")

	if err := step.azureClient().RegisterProvider(step.ctx, "Microsoft.EventGrid"); err != nil {
		return err
	}

	step.println("Done")

	return nil
}

// azureZonePrivateDNS shows the DNS entry of a private API server, which is
// reached over the VPN.
func (step nativeStep) azureZonePrivateDNS() error {
	cluster := step.getenv("kubernetes_name")

	if cluster == "" || step.getenv("taito_vpn_enabled") != "true" ||
		!step.confirmed("Add Kubernetes API server IP to your private DNS", defaultYes) {
		return nil
	}

	address, fqdn, err := step.azureClient().
		PrivateAPIServer(step.ctx, step.getenv("taito_zone"), cluster)

	if err != nil {
		return err
	}

	step.pause(
		"",
		"Add the following DNS entry to your private DNS service or to /etc/hosts file:",
		"",
		address+" "+fqdn,
		"",
		"Press enter when done.",
	)

	return nil
}

func (step nativeStep) azureZoneClusterCredentials() error {
	return step.zoneClusterCredentials(
		func(string) error { return step.azureClusterCredentials(false) },
	)
}
