package bridge

import (
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// middlewareSteps run around the commands they apply to. Each declares when
// it applies, so plans list only the middleware of the command.
func middlewareSteps() []goStep {
	return []goStep{
		{Plugin: "basic", Name: "ci.user", Phase: workflow.Before, Order: 5,
			Description: "Initialize the CI/CD user",
			When: func(step nativeStep) bool {
				return step.ci() && commandIs(step, "build-prepare", "deployment-deploy")
			},
			Run: (nativeStep).initializeCIUser},
		{Plugin: "basic", Name: "ci.secrets", Phase: workflow.Before, Order: 20,
			Description: "Export the CI/CD secrets",
			When: func(step nativeStep) bool {
				return commandIs(step, "db-deploy", "test") &&
					step.getenv("basic_cicd_secrets_already_fetched") != "true"
			},
			Run: (nativeStep).exportCISecrets},
		{Plugin: "github-ci", Name: "ci.id-token", Phase: workflow.Before, Order: 10,
			Description: "Retrieve the GitHub Actions ID token",
			When: func(step nativeStep) bool {
				return step.ci() &&
					step.getenv(
						"ACTIONS_ID_TOKEN_REQUEST_URL",
					) != "" && step.getenv("ACTIONS_ID_TOKEN_REQUEST_TOKEN") != ""
			},
			Run: (nativeStep).githubOIDCToken},
		{Plugin: "links-global", Name: "links.open", Phase: workflow.Before, Order: 50,
			Description: "Open or show a configured link",
			When: func(step nativeStep) bool {
				mode, _, ok := strings.Cut(step.getenv("taito_command"), "-")
				return ok && (mode == "open" || mode == "link")
			},
			Run: (nativeStep).openLink},
		// The override layer: a taito-COMMAND script in package.json
		// replaces the remaining steps, a COMMAND script runs before them.
		{Plugin: "npm", Name: "script", Phase: workflow.Before, Order: 50,
			Description: "Run the package.json script of the command",
			When:        npmScriptApplies, Plan: npmScriptPlan,
			Run: (nativeStep).npmCommandScripts},
		{Plugin: "basic", Name: "command.finish", Phase: workflow.After, Order: 95,
			Description: "Run command aliases and report commands that no plugin implements",
			Run:         (nativeStep).finishCommand},
		{Plugin: "ssh", Name: "db.forward", Phase: workflow.Before, Order: 50,
			Description: "Forward the database ports through SSH",
			When: func(step nativeStep) bool {
				return step.getenv("ssh_db_proxy_enabled") == "true" &&
					step.getenv("taito_command_requires_db_proxy") == "true"
			},
			Run: (nativeStep).sshForwardProxies},
		// kubectl
		{Plugin: "kubectl", Name: "kubernetes.reset", Phase: workflow.Before, Order: 50,
			Description: "Remove the Kubernetes settings with auth --reset",
			When:        kubeSettingsReset, Run: (nativeStep).resetKubeSettings},
		{Plugin: "kubectl", Name: "namespace.ensure", Phase: workflow.Before, Order: 50,
			Description: "Create the Kubernetes namespace of the environment",
			When:        func(step nativeStep) bool { return commandIs(step, "env-apply") },
			Run:         (nativeStep).ensureProjectNamespace},
		{
			Plugin:      "kubectl",
			Name:        "secrets.fetch",
			Phase:       workflow.Before,
			Order:       50,
			Description: "Read the secrets that the command needs from Kubernetes",
			When: func(step nativeStep) bool {
				return step.requiredSecrets(true).fetch || commandIs(step, "test") && step.ci()
			},
			Run: func(step nativeStep) error { return step.fetchSecrets("kubectl", true, true, step.set) },
		},
		{Plugin: "kubectl", Name: "db.proxy.start", Phase: workflow.Before, Order: 50,
			Description: "Forward the database port while the command runs",
			When: func(step nativeStep) bool {
				return kubeProxyApplies(step) &&
					(step.getenv("database_instance") != "" || step.dbProxyTarget() != "")
			},
			Run: (nativeStep).startProjectProxy},
		{Plugin: "kubectl", Name: "proxy-credentials.delete", Phase: workflow.After, Order: 50,
			Description: "Delete the database proxy credentials of CI/CD tests",
			When:        proxyCredentialsSaved, Run: (nativeStep).deleteProxyCredentials},
		// kubectl-zone
		{Plugin: "kubectl-zone", Name: "kubernetes.reset", Phase: workflow.Before, Order: 50,
			Description: "Remove the Kubernetes settings with auth --reset",
			When:        kubeSettingsReset, Run: (nativeStep).resetKubeSettings},
		{Plugin: "kubectl-zone", Name: "db.proxy.start", Phase: workflow.Before, Order: 50,
			Description: "Forward the database ports while the command runs",
			When: func(step nativeStep) bool {
				return kubeProxyApplies(step) ||
					kubeProxyEnabled(step) && commandIs(step, "zone-apply")
			},
			Run: (nativeStep).startZoneProxies},
		{
			Plugin:      "kubectl-zone",
			Name:        "secrets.fetch",
			Phase:       workflow.Before,
			Order:       50,
			Description: "Read the secrets that the command needs from Kubernetes",
			When:        func(step nativeStep) bool { return step.requiredSecrets(false).fetch },
			Run:         func(step nativeStep) error { return step.fetchSecrets("kubectl", false, false, step.set) },
		},
		// run
		{
			Plugin:      "run",
			Name:        "commands.before",
			Phase:       workflow.Before,
			Order:       80,
			Description: "Run the run_for_ commands and the scripts/run script of the command",
			When: runApplies(
				[]string{"run_bg_for_", "run_for_"},
				"",
			),
			Run: (nativeStep).runBeforeCommand,
		},
		{
			Plugin:      "run",
			Name:        "commands.after",
			Phase:       workflow.After,
			Order:       50,
			Description: "Run the scripts/run post script and the run_after_for_ commands of the command",
			When: runApplies(
				[]string{"run_after_for_"},
				"#post.sh",
			),
			Run: (nativeStep).runAfterCommand,
		},
	}
}

func commandIs(step nativeStep, commands ...string) bool {
	return slices.Contains(commands, step.getenv("taito_command"))
}
