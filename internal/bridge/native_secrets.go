package bridge

import (
	"bufio"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// secretFlags limit when the step of a secret plugin applies, see
// secretStepApplies.
type secretFlags uint8

const (
	// secretsLocated steps run only with taito_provider_secrets_location.
	secretsLocated secretFlags = 1 << iota
	// secretsPrimary steps do not run when the store only keeps backups.
	secretsPrimary
	// secretsOfProject steps do not run for zones.
	secretsOfProject
	// secretsOnKubernetes steps switch to the Kubernetes context first.
	secretsOnKubernetes
	// secretsBackedUp steps save only backups in backup mode.
	secretsBackedUp
)

func (step nativeStep) secretStepApplies(flags secretFlags) bool {
	return (flags&secretsLocated == 0 || step.getenv("taito_provider_secrets_location") != "") &&
		(flags&secretsPrimary == 0 || step.getenv("taito_provider_secrets_mode") != "backup") &&
		(flags&secretsOfProject == 0 || step.getenv("taito_type") != "zone")
}

// prepareSecretStep switches to the Kubernetes context when flags ask for it.
func (step nativeStep) prepareSecretStep(flags secretFlags) error {
	if flags&secretsOnKubernetes != 0 {
		return step.useKubeContext()
	}

	return nil
}

// saveSecretsStep saves the changed secrets after confirmation.
func saveSecretsStep(provider, question string, flags secretFlags) nativeHandler {
	return func(step nativeStep) error {
		if !step.confirmed(os.Expand(question, step.getenv), defaultYes) {
			return nil
		}

		if err := step.prepareSecretStep(flags); err != nil {
			return err
		}

		backup := flags&secretsBackedUp != 0 &&
			step.getenv("taito_provider_secrets_mode") == "backup"

		return step.saveSecrets(step.secretStore(provider), backup)
	}
}

// deleteSecretsStep deletes the secrets of the environment after
// confirmation. The question names the variables it requires.
func deleteSecretsStep(provider, question string, flags secretFlags) nativeHandler {
	return func(step nativeStep) error {
		var missing []string

		os.Expand(question, func(name string) string {
			missing = append(missing, name)
			return ""
		})

		if err := step.require(missing...); err != nil {
			return err
		}

		if !step.confirmed(os.Expand(question, step.getenv), defaultYes) {
			return nil
		}

		if err := step.prepareSecretStep(flags); err != nil {
			return err
		}

		return step.deleteSecrets(step.secretStore(provider))
	}
}

// exportSecretsStep saves the secrets matching each argument to
// taito_tmp_secrets_dir. Like the Bash steps, it uses up the arguments, so
// later secret plugins export nothing.
func exportSecretsStep(provider string, flags secretFlags) nativeHandler {
	return func(step nativeStep) error {
		if err := step.prepareSecretStep(flags); err != nil {
			return err
		}

		if err := step.require("taito_tmp_secrets_dir"); err != nil {
			return err
		}

		step.println("Exporting secrets to " + step.getenv("taito_tmp_secrets_dir"))
		store := step.secretStore(provider)

		for _, filter := range step.args {
			step.println(filter)

			if err := step.exportSecrets(store, true, filter, step.set); err != nil {
				return err
			}
		}

		return step.continueWith(nil, nil)
	}
}

// showSecretsStep shows the secret values, or saves them for a nested Taito
// command with --save-as-taito-secrets.
func showSecretsStep(provider string, flags secretFlags) nativeHandler {
	return func(step nativeStep) error {
		if err := step.prepareSecretStep(flags); err != nil {
			return err
		}

		filter, saveToDisk, showFiles := "", false, false

		for _, arg := range step.args {
			switch arg {
			case "--save-as-taito-secrets":
				saveToDisk = true
			case "--show-files":
				showFiles = true
			default:
				filter, showFiles = arg, true
			}
		}

		if step.getenv("taito_quiet") != "true" && !saveToDisk && filter == "" {
			if err := step.showSecretOverview(provider); err != nil {
				return err
			}
		}

		if err := step.exportSecrets(
			step.secretStore(provider),
			saveToDisk,
			filter,
			step.set,
		); err != nil {
			return err
		}

		if saveToDisk {
			return saveSecretEnvironment(step.getenv, step.getenv("taito_project_path"), filter)
		}

		return printSecrets(step.streams.Stdout, step.getenv, showFiles, filter)
	}
}

var composeSecretLine = regexp.MustCompile(`(?i)SECRET:|PASSWORD:|KEY:|ID:`)

func (step nativeStep) showSecretOverview(provider string) error {
	switch provider {
	case "kubectl":
		if err := step.kubectl("get", "secrets"); err != nil {
			return err
		}
	case "docker-compose":
		if step.getenv("taito_env") != "local" {
			return nil
		}

		step.println("Secrets in docker-compose.yaml:")

		if file, err := os.Open("docker-compose.yaml"); err == nil {
			defer file.Close()

			scanner := bufio.NewScanner(file)

			for scanner.Scan() {
				if composeSecretLine.MatchString(scanner.Text()) {
					step.println(scanner.Text())
				}
			}
		}

		step.println("")

		return nil
	}

	step.println("Showing secret values from "+secretProviderLabel(provider)+":", "")

	return nil
}

// fetchSecretsHook exports the secrets that the command needs.
func fetchSecretsHook(provider string) nativeHandler {
	return func(step nativeStep) error {
		return step.fetchSecrets(provider, false, true, step.set)
	}
}

// composeSecretsHook fetches the secrets from ./secrets/ENV and removes the
// copies of remote and changed secrets when the command ends.
func (step nativeStep) composeSecretsHook() error {
	if err := step.fetchSecrets("docker-compose", false, true, step.set); err != nil {
		return err
	}

	project, env := step.getenv("taito_project_path"), step.getenv("taito_env")

	return step.continueWith(step.args, func() {
		if project == "" || env == "" {
			return
		}

		if env != "local" {
			_ = os.RemoveAll(filepath.Join(project, "secrets", env))
		}

		_ = os.RemoveAll(filepath.Join(project, "secrets", "changed", env))
	})
}

// rotateKubernetesSecrets saves the rotated secrets to the namespace of the
// environment, creating it when needed.
func (step nativeStep) rotateKubernetesSecrets() error {
	if !step.confirmed("Save newly created secrets to Kubernetes", defaultYes) {
		return nil
	}

	if err := step.require("taito_namespace"); err != nil {
		return err
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	if err := step.ensureNamespace(step.getenv("taito_namespace"), true); err != nil {
		return err
	}

	return step.saveSecrets(step.secretStore("kubectl"), false)
}

// saveZoneSecrets saves the zone secrets to Kubernetes when the zone has
// secrets.
func (step nativeStep) saveZoneSecrets() error {
	if step.getenv("taito_secrets") == "" ||
		!step.confirmed("Save secrets to Kubernetes", defaultYes) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	return step.saveSecrets(step.secretStore("kubectl"), false)
}

// runSecretScript fetches the secrets with the taito-prehook-fetch-secrets.sh
// script of the project.
func (step nativeStep) runSecretScript() error {
	request := step.requiredSecrets(false)

	if !request.fetch {
		return nil
	}

	if err := step.require("run_scripts_location"); err != nil {
		return err
	}

	script := strings.TrimSuffix(
		step.getenv("run_scripts_location"),
		"/",
	) + "/taito-prehook-fetch-secrets.sh"

	if !fileExists(script) {
		return nil
	}

	step.title()
	step.println("Getting secrets by running script "+script+":", "")

	return step.bash(`taito::execute_with_ssh_agent "$@"`, script, request.filter)
}
