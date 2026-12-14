package bridge

import "github.com/TaitoUnited/taito-go/internal/workflow"

// secretPlugin describes a secret plugin and the steps it adds.
type secretPlugin struct {
	plugin, provider string
	// order of the secret command steps, and of saving zone secrets.
	order, zoneOrder int
	// flags of the save, delete and read (show, export and fetch) steps.
	save, delete, read secretFlags
	// zone reports whether the plugin keeps zone secrets.
	zone bool
}

// secretSteps are the steps of the secret commands and of the secret
// handling in the environment and zone commands.
func secretSteps() []commandStep {
	var steps []commandStep

	add := func(command string, step goStep) {
		steps = append(steps, commandStep{command, step})
	}

	for _, store := range []secretPlugin{
		{plugin: "aws-secrets", provider: "aws-secrets", order: 60, zoneOrder: 55, zone: true,
			save: secretsLocated, delete: secretsLocated | secretsPrimary, read: secretsLocated | secretsPrimary},
		{plugin: "aws-secrets-ssm", provider: "aws-ssm", order: 60, zoneOrder: 55, zone: true,
			save: secretsLocated, delete: secretsLocated | secretsPrimary, read: secretsLocated | secretsPrimary},
		{plugin: "gcp-secrets", provider: "gcp", order: 60,
			save: secretsLocated | secretsBackedUp, delete: secretsLocated | secretsPrimary, read: secretsLocated | secretsPrimary},
	} {
		label := secretProviderLabel(store.provider)
		project := store.read

		if store.provider == "gcp" {
			// The Google Cloud steps skip zones.
			project |= secretsOfProject
		}

		add("", fetchStep(store.plugin, store.provider, 50, store.read))
		add(
			"env-apply",
			saveStep(
				store.plugin,
				store.provider,
				30,
				"Save changed secrets to "+label,
				store.save,
			),
		)
		add(
			"env-destroy",
			deleteStep(
				store.plugin,
				store.provider,
				60,
				"Delete secrets of namespace ${taito_namespace} from "+label,
				store.delete,
			),
		)
		add("secret-export", exportStep(store.plugin, store.provider, store.order, project))
		add(
			"secret-rotate",
			saveStep(
				store.plugin,
				store.provider,
				store.order,
				"Save newly created secrets to "+label,
				store.save|project&secretsOfProject,
			),
		)
		add("secret-show", showStep(store.plugin, store.provider, store.order, project))

		if store.zone {
			add(
				"zone-apply",
				saveStep(
					store.plugin,
					store.provider,
					store.zoneOrder,
					"Save changed secrets to "+label,
					store.save,
				),
			)
			add(
				"zone-destroy",
				deleteStep(
					store.plugin,
					store.provider,
					60,
					"Delete secrets of zone ${taito_zone} from "+label,
					store.delete,
				),
			)
		}
	}

	// Azure provides only the database access token.
	add("", fetchStep("azure-secrets", "azure", 50, 0))
	add("secret-export", exportStep("azure-secrets", "azure", 60, secretsLocated|secretsPrimary))
	add("secret-show", showStep("azure-secrets", "azure", 60, secretsLocated|secretsPrimary))

	// Docker Compose keeps the secrets in ./secrets/ENV.
	add(
		"",
		goStep{
			Plugin:      "docker-compose",
			Name:        "secrets.fetch",
			Phase:       workflow.Before,
			Order:       51,
			Description: "Read the secrets from ./secrets and remove the copies when the command ends",
			Run:         (nativeStep).composeSecretsHook,
		},
	)
	add(
		"env-apply",
		saveStep(
			"docker-compose",
			"docker-compose",
			28,
			"Save changed secrets to ./secrets/${taito_env}",
			0,
		),
	)
	add(
		"env-destroy",
		deleteStep(
			"docker-compose",
			"docker-compose",
			50,
			"Delete secrets from ./secrets/${taito_env}",
			0,
		),
	)
	add("secret-export", exportStep("docker-compose", "docker-compose", 50, 0))
	add(
		"secret-rotate",
		saveStep(
			"docker-compose",
			"docker-compose",
			50,
			"Save newly created secrets to ./secrets/${taito_env}",
			0,
		),
	)
	add("secret-show", showStep("docker-compose", "docker-compose", 50, 0))

	// Kubernetes keeps the secrets of a namespace as Secrets.
	add(
		"env-apply",
		saveStep(
			"kubectl",
			"kubectl",
			28,
			"Save changed secrets to Kubernetes",
			secretsOnKubernetes,
		),
	)
	add(
		"env-destroy",
		deleteStep(
			"kubectl",
			"kubectl",
			50,
			"Delete secrets of namespace ${taito_namespace} from Kubernetes",
			secretsOnKubernetes,
		),
	)
	add("secret-export", exportStep("kubectl", "kubectl", 50, secretsOnKubernetes))
	add("secret-rotate", goStep{Plugin: "kubectl", Name: "secrets.save", Order: 50,
		Description: "Save newly created secrets to Kubernetes, creating the namespace",
		Run:         (nativeStep).rotateKubernetesSecrets})
	add("secret-show", showStep("kubectl", "kubectl", 50, secretsOnKubernetes))
	add(
		"secret-rotate",
		saveStep(
			"kubectl-zone",
			"kubectl",
			50,
			"Save newly created secrets to Kubernetes",
			secretsOnKubernetes,
		),
	)

	for _, command := range []string{"zone-apply", "zone-maintenance"} {
		order := 55

		if command == "zone-maintenance" {
			order = 50
		}

		add(command, goStep{Plugin: "kubectl-zone", Name: "secrets.save", Order: order,
			Description: "Save the zone secrets to Kubernetes", Run: (nativeStep).saveZoneSecrets})
	}

	// Generating new values and cleaning up the generated files.
	generate := func(command string, run nativeHandler, cleanup string, cleanOrder int) {
		add(command, goStep{Plugin: "generate-secrets", Name: "secrets.generate", Order: 20,
			Description: "Generate the values of new and changed secrets", Run: run})
		add(command, goStep{Plugin: "generate-secrets", Name: "secrets.clean", Order: cleanOrder,
			Description: cleanup, Run: cleanGeneratedSecrets(cleanup)})
	}
	generate(
		"env-apply",
		(nativeStep).generateEnvironmentSecrets,
		"Cleaning up temporary secret files from disk",
		39,
	)
	generate(
		"secret-rotate",
		(nativeStep).generateRotatedSecrets,
		"Cleaning up secrets from disk",
		80,
	)
	generate(
		"zone-apply",
		generateZoneSecrets(false),
		"Cleaning up temporary secret files from disk",
		80,
	)
	generate(
		"zone-maintenance",
		generateZoneSecrets(true),
		"Cleaning up temporary secret files from disk",
		80,
	)

	for _, defaults := range []struct {
		command string
		order   int
	}{{"env-apply", 16}, {"secret-rotate", 10}} {
		add(
			defaults.command,
			goStep{
				Plugin:      "default-secrets",
				Name:        "secrets.defaults",
				Order:       defaults.order,
				Description: "Copy the default secret values from another environment",
				Run:         (nativeStep).fetchDefaultSecrets,
			},
		)
	}

	add("", goStep{Plugin: "run", Name: "secrets.script", Phase: workflow.Before, Order: 50,
		Description: "Fetch the secrets with taito-prehook-fetch-secrets.sh",
		When:        func(step nativeStep) bool { return step.requiredSecrets(false).fetch },
		Run:         (nativeStep).runSecretScript})

	return steps
}

// applies returns the condition of a secret step with flags.
func applies(flags secretFlags) func(nativeStep) bool {
	if flags&(secretsLocated|secretsPrimary|secretsOfProject) == 0 {
		return nil
	}

	return func(step nativeStep) bool { return step.secretStepApplies(flags) }
}

// needsSecrets tells whether a command needs secrets before it runs, or the
// proxy secret of CI/CD tests.
func needsSecrets(step nativeStep) bool {
	return step.requiredSecrets(false).fetch ||
		step.getenv("taito_command") == "test" && step.ci()
}

func fetchStep(plugin, provider string, order int, flags secretFlags) goStep {
	located := applies(flags)

	return goStep{
		Plugin: plugin,
		Name:   "secrets.fetch",
		Phase:  workflow.Before,
		Order:  order,
		Description: "Read the secrets that the command needs from " + secretProviderLabel(
			provider,
		),
		When: func(step nativeStep) bool { return (located == nil || located(step)) && needsSecrets(step) },
		Run:  fetchSecretsHook(provider),
	}
}

func saveStep(plugin, provider string, order int, question string, flags secretFlags) goStep {
	return goStep{Plugin: plugin, Name: "secrets.save", Order: order, Description: question,
		When: applies(flags), Run: saveSecretsStep(provider, question, flags)}
}

func deleteStep(plugin, provider string, order int, question string, flags secretFlags) goStep {
	return goStep{Plugin: plugin, Name: "secrets.delete", Order: order, Description: question,
		When: applies(flags), Run: deleteSecretsStep(provider, question, flags)}
}

func exportStep(plugin, provider string, order int, flags secretFlags) goStep {
	return goStep{Plugin: plugin, Name: "secrets.export", Order: order,
		Description: "Save the secrets from " + secretProviderLabel(provider) + " to files",
		When:        applies(flags), Run: exportSecretsStep(provider, flags)}
}

func showStep(plugin, provider string, order int, flags secretFlags) goStep {
	return goStep{Plugin: plugin, Name: "secrets.show", Order: order,
		Description: "Show the secret values from " + secretProviderLabel(provider),
		When:        applies(flags), Run: showSecretsStep(provider, flags)}
}
