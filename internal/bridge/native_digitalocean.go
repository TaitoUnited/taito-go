package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"go.yaml.in/yaml/v3"
)

// The steps of the do and do-zone plugins, for DigitalOcean.

// doTokens is the token page of the DigitalOcean control panel.
const doTokens = "https://cloud.digitalocean.com/account/api/tokens" //nolint:gosec // A URL, not a credential.

// doAuth authenticates for taito auth, again with --reset.
func (step nativeStep) doAuth() error {
	return step.doAuthenticate(step.hasArg("--reset"))
}

// doAuthenticate initializes doctl and the Spaces keys, and fetches the
// cluster credentials.
func (step nativeStep) doAuthenticate(reset bool) error {
	config, err := homePath(".config", "doctl")

	if err != nil {
		return err
	}

	if _, err := step.toolOutput("doctl", "account", "get"); err != nil || reset {
		if err := step.guideBrowser(
			doTokens, "Provide access keys with proper access rights. Instructions:",
			"https://www.digitalocean.com/docs/api/create-personal-access-token/", "",
			"Press enter to open the Digital Ocean control panel for retrieving the access keys",
		); err != nil {
			return err
		}

		step.println("", "Note: The inputted API key won't be shown in the terminal.", "")

		if err := os.Remove(
			filepath.Join(config, "config.yaml"),
		); err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return err
		}

		if err := step.tool("doctl", "auth", "init"); err != nil {
			return err
		}
	} else {
		step.println("Already authenticated.", reauthenticateTip())
	}

	if !fileExists(filepath.Join(config, "spaces_secret_key")) || reset {
		step.println(
			"",
			"Enter Spaces access and secret key. You can retrieve them from Digital Ocean",
			"web user interface.",
			"",
			"Spaces access id:",
		)
		id := step.readLine()
		step.println("Spaces secret key:")
		secret := step.readHiddenLine()

		if err := os.MkdirAll(config, 0o700); err != nil {
			return err
		}

		for _, file := range [][2]string{{"spaces_access_id", id}, {"spaces_secret_key", secret}} {
			if err := os.WriteFile(
				filepath.Join(config, file[0]),
				[]byte(file[1]+"\n"),
				0o600,
			); err != nil {
				return err
			}
		}
	} else {
		step.println(
			"Spaces secret key already set.",
			"You can reset it with '"+commandName()+" auth --reset'.",
		)
	}

	if step.getenv("kubernetes_name") != "" {
		step.warnKubeAuth(step.doKubeconfig())
	}

	return nil
}

func (step nativeStep) doKubeconfig() error {
	return step.toolTo(
		"taito_vout",
		"doctl",
		"kubernetes",
		"cluster",
		"kubeconfig",
		"save",
		step.getenv("kubernetes_name"),
	)
}

// doPrepare authenticates for env apply and CI/CD.
func (step nativeStep) doPrepare() error {
	if err := step.authenticateForEnvApply(
		func() error { return step.doAuthenticate(false) },
	); err != nil {
		return err
	}

	key := step.getenv("DO_API_KEY")

	if !step.ci() && key == "" {
		return nil
	}

	if key == "" {
		return step.missingCIVariable(
			"ERROR: DO_API_KEY environment variable not set.",
			"Configure DO_API_KEY in your CI/CD settings.",
		)
	}

	// doctl auth init saves the token of DIGITALOCEAN_ACCESS_TOKEN without
	// asking for one, as its help says, so the token stays out of the
	// arguments, which the process list shows.
	initialize := process.New("", "doctl", "auth", "init")
	initialize.Secrets = []string{"DIGITALOCEAN_ACCESS_TOKEN=" + key}

	out, done := step.outputFile("taito_dout")
	err := step.runTo(initialize, out)

	done()

	if err != nil {
		return err
	}

	return step.fetchCredentials("kubernetes", "Kubernetes", step.doKubeconfig)
}

func (step nativeStep) doGuideCICredentials() error {
	cluster := step.getenv("kubernetes_name")

	if cluster == "" {
		return nil
	}

	fallback := step.guideSetupDefault(
		"NOTE: You most likely already have configured the DO credentials.",
	)

	if !step.confirmed("Configure DO credentials for CI/CD pipeline", fallback) {
		return nil
	}

	if err := step.guideBrowser(
		doTokens, "Your CI/CD requires DO access keys with read & write access.", "",
		"If you have already configured a DO access token for your CI/CD, you can ignore",
		"this step.", "",
		"Press enter to open the DO control panel for retrieving the access tokens",
	); err != nil {
		return err
	}

	step.pause("", "Now add DO access token (DO_API_KEY) to your",
		"CI/CD pipeline according to your CI/CD provider instructions. If you",
		"configure them on organization/account level, you don't have to configure",
		"them for each git repository separately. You should mask and encrypt the",
		"DO_API_KEY value if your CI/CD provides such an option.", "", "Press enter when done.")

	return nil
}

// doZonePrepare authenticates before zone commands and exports the
// credentials that the zone Terraform scripts use.
func (step nativeStep) doZonePrepare() error {
	step.title()

	if err := step.doAuthenticate(false); err != nil {
		return err
	}

	config, err := homePath(".config", "doctl")

	if err != nil {
		return err
	}

	token, err := doctlToken(filepath.Join(config, "config.yaml"))

	if err != nil {
		return err
	}

	values := [][2]string{{"DO_API_KEY", token}, {"taito_provider_do_token", token}}

	for _, name := range []string{"spaces_access_id", "spaces_secret_key"} {
		data, err := os.ReadFile(filepath.Join(config, name))

		if err != nil {
			return err
		}

		values = append(
			values,
			[2]string{"taito_provider_" + name, strings.TrimRight(string(data), "\n")},
		)
	}

	for _, value := range values {
		setenv(value[0], value[1])
	}

	return nil
}

// doctlToken reads the access token of the doctl configuration.
func doctlToken(config string) (string, error) {
	data, err := os.ReadFile(config)

	if err != nil {
		return "", err
	}

	var settings struct {
		AccessToken string `yaml:"access-token"`
	}

	if err := yaml.Unmarshal(data, &settings); err != nil {
		return "", fmt.Errorf("read %s: %w", config, err)
	}

	return settings.AccessToken, nil
}

func (step nativeStep) doZoneClusterCredentials() error {
	return step.zoneClusterCredentials(func(string) error { return step.doKubeconfig() })
}

const doRegistryConsole = "https://cloud.digitalocean.com/images/container-registry"

func (step nativeStep) doZoneRegistry() error {
	if step.getenv("kubernetes_name") == "" ||
		!step.confirmed("Create container registry", defaultYes) {
		return nil
	}

	if err := step.guideBrowser(
		doRegistryConsole, "", "Create container registry with the Digital Ocean web UI.", "",
		"Press enter to open the web console at:", doRegistryConsole,
	); err != nil {
		return err
	}

	step.pause("Press enter when done")
	step.pause("", "Replace CONTAINER_REGISTRY in taito-config.sh with the name of your",
		"container registry.", "", "Press enter when done")

	return nil
}

// doZoneRegistrySecret saves the registry credentials as the default image
// pull secret.
func (step nativeStep) doZoneRegistrySecret() error {
	if step.getenv("kubernetes_name") == "" ||
		!step.confirmed("Save container registry credentials to Kubernetes", defaultYes) {
		return nil
	}

	if err := step.guideBrowser(
		doRegistryConsole, "",
		"Download registry config for Digital Ocean web UI and save it to the zone", "directory.",
		"", "Press enter to open the web console at:", doRegistryConsole,
	); err != nil {
		return err
	}

	step.println("")

	file := ""

	for attempt := 0; !fileExists(file); attempt++ {
		if attempt == 10 {
			return errors.New("registry config file not found")
		}

		step.println("Registry config filename:")
		file = step.readLine()
	}

	step.println("", "Saving container registry credentials to Kubernetes")

	if err := step.kubectl(
		"create", "secret", "generic", "do-registry", "--from-file="+file,
		"--type=kubernetes.io/dockerconfigjson",
	); err != nil {
		return err
	}

	step.println("", "Setting default image pull secrets")

	return step.kubectl(
		"patch",
		"serviceaccount",
		"default",
		"-p",
		`{"imagePullSecrets": [{"name": "do-registry"}]}`,
	)
}

func (step nativeStep) doZoneTeamID() error {
	if step.getenv("kubernetes_name") == "" ||
		!step.confirmed("Set Digital Ocean team id", defaultYes) {
		return nil
	}

	const databases = "https://cloud.digitalocean.com/databases"

	if err := step.guideBrowser(
		databases, "", "Press enter to open the web console at:", databases,
	); err != nil {
		return err
	}

	step.pause(
		"",
		"See connection details of one of your databases. Set taito_provider_org_id",
		"in taito-config.sh to the numeric value shown on the database host url",
		"(e.g. 123456).",
		"",
		"Press enter when done",
	)

	return nil
}
