package bridge

// The steps that authenticate to the cloud providers share these helpers.

// reauthenticateTip follows the notice that taito auth found credentials.
func reauthenticateTip() string {
	return "You can reauthenticate with '" + commandName() + " auth --reset'."
}

// authenticateForEnvApply authenticates interactively before env apply,
// which needs the credentials of the user outside CI/CD.
func (step nativeStep) authenticateForEnvApply(authenticate func() error) error {
	if step.getenv("taito_command") != "env-apply" || step.ci() {
		return nil
	}

	step.title()
	step.println("Authenticating")

	return authenticate()
}

// missingCIVariable reports a credential that CI/CD settings must provide.
func (step nativeStep) missingCIVariable(lines ...string) error {
	step.title()
	step.println("")
	step.println(lines...)

	return ExitStatus(1)
}

// fetchCredentials fetches the credentials of a resource, such as
// "kubernetes" or "container_registry", when the command requires it.
func (step nativeStep) fetchCredentials(resource, label string, fetch func() error) error {
	if step.getenv("taito_command_requires_"+resource) != "true" {
		return nil
	}

	step.title()
	step.println("Getting credentials for " + label)

	return fetch()
}

// zoneClusterCredentials fetches the credentials of the zone cluster, if
// any, once the user agrees.
func (step nativeStep) zoneClusterCredentials(fetch func(cluster string) error) error {
	cluster := step.getenv("kubernetes_name")

	if cluster == "" || !step.confirmed("Authenticate to Kubernetes "+cluster, defaultYes) {
		return nil
	}

	step.println("Authenticating")

	return fetch(cluster)
}

const kubeAuthWarning = "--------------------------------------------------------------------"

// warnKubeAuth warns when fetching the cluster credentials failed, which
// is expected before the cluster exists.
func (step nativeStep) warnKubeAuth(err error) {
	if err != nil {
		step.println(
			"",
			kubeAuthWarning,
			"WARNING: Kubernetes authentication failed. Note that Kubernetes",
			"authentication failure is OK if the Kubernetes cluster does",
			"not exist yet.",
			kubeAuthWarning,
		)
	}
}
