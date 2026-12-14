package compose

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Registry is a container registry that the Docker engine of a server
// pulls private images from, with a username and a password or token.
//
// Docker Compose sends the registry credentials of the Docker
// configuration of this computer to the engine with each pull: the server
// keeps none, and a docker login on the server does not help the pulls
// that Taito starts. Taito therefore gives the docker calls of a command a
// Docker configuration of its own (DockerConfig), with the credentials of
// the registry in it, instead of logging in.
type Registry struct {
	// Server is the host of the registry, with its port if any, as image
	// names start with it, such as registry.example.com or
	// europe-north1-docker.pkg.dev.
	Server   string
	Username string
	Password []byte
}

// RegistryServerPattern is the server of a Registry: a host with an
// optional port.
var RegistryServerPattern = regexp.MustCompile(
	`^[a-zA-Z0-9]([a-zA-Z0-9.-]*[a-zA-Z0-9])?(:[0-9]{1,5})?$`,
)

// ValidateRegistryServer refuses a registry server that is not a host with
// an optional port, such as a URL or a host with a path.
func ValidateRegistryServer(server string) error {
	if !RegistryServerPattern.MatchString(server) {
		return fmt.Errorf(
			"server %q must be the host of the registry, with its port if any, such as registry.example.com",
			server,
		)
	}

	return nil
}

// ValidateRegistryUsername refuses a username that Docker could not store:
// Docker joins the username and the password with a colon.
func ValidateRegistryUsername(username string) error {
	if username == "" || strings.ContainsAny(username, ": \t\r\n") ||
		strings.ContainsRune(username, 0) {
		return fmt.Errorf("username %q must not be empty or hold a colon or whitespace", username)
	}

	return nil
}

// dockerHubKey is the key of Docker Hub in the auths of a Docker
// configuration.
const dockerHubKey = "https://index.docker.io/v1/"

// authKey returns the key of server in the auths of a Docker
// configuration.
func authKey(server string) string {
	switch server {
	case "docker.io", "index.docker.io", "registry-1.docker.io":
		return dockerHubKey
	}

	return server
}

// DockerConfig writes a Docker configuration directory for the docker
// calls of one command to a new temporary directory, readable by the user
// only, and returns it with the function that removes it. The
// configuration holds the credentials of registry, and keeps from the
// configuration of the user (DOCKER_CONFIG, or ~/.docker) only what the
// calls need: the directories of the CLI plugins, so that docker finds
// Compose, and the credential helpers of other registries. It leaves out
// the credential store (credsStore) of the user, which would hide the
// credentials of registry. Pass the directory to docker as DOCKER_CONFIG.
func DockerConfig(registry Registry) (string, func(), error) {
	if err := errors.Join(
		ValidateRegistryServer(registry.Server),
		ValidateRegistryUsername(registry.Username),
	); err != nil {
		return "", nil, fmt.Errorf("registry %w", err)
	}

	user, err := userDockerConfig()

	if err != nil {
		return "", nil, err
	}

	key := authKey(registry.Server)
	config := map[string]any{
		"auths": map[string]any{
			key: map[string]string{
				"auth": base64.StdEncoding.EncodeToString(
					append([]byte(registry.Username+":"), registry.Password...),
				),
			},
		},
		"cliPluginsExtraDirs": append(
			[]string{filepath.Join(user.directory, "cli-plugins")},
			user.PluginDirectories...),
	}

	helpers := map[string]string{}

	for server, helper := range user.CredentialHelpers {
		if server != registry.Server && server != key {
			helpers[server] = helper
		}
	}

	if len(helpers) > 0 {
		config["credHelpers"] = helpers
	}

	data, err := json.Marshal(config)

	if err != nil {
		return "", nil, err
	}

	directory, err := os.MkdirTemp("", "taito-docker-")

	if err != nil {
		return "", nil, fmt.Errorf("create a Docker configuration for the registry: %w", err)
	}

	cleanup := func() { _ = os.RemoveAll(directory) }

	if err := os.WriteFile(filepath.Join(directory, "config.json"), data, 0o600); err != nil {
		cleanup()

		return "", nil, fmt.Errorf("create a Docker configuration for the registry: %w", err)
	}

	return directory, cleanup, nil
}

// userConfig is what DockerConfig keeps of the Docker configuration of
// the user.
type userConfig struct {
	directory         string
	PluginDirectories []string          `json:"cliPluginsExtraDirs"`
	CredentialHelpers map[string]string `json:"credHelpers"`
}

// userDockerConfig reads the Docker configuration of the user, if any.
func userDockerConfig() (userConfig, error) {
	directory := os.Getenv("DOCKER_CONFIG")

	if directory == "" {
		home, err := os.UserHomeDir()

		if err != nil {
			return userConfig{}, fmt.Errorf("find the Docker configuration: %w", err)
		}

		directory = filepath.Join(home, ".docker")
	}

	config := userConfig{directory: directory}
	data, err := os.ReadFile(filepath.Join(directory, "config.json"))

	switch {
	case errors.Is(err, os.ErrNotExist):
		return config, nil
	case err != nil:
		return userConfig{}, fmt.Errorf("read the Docker configuration: %w", err)
	}

	if err := json.Unmarshal(data, &config); err != nil {
		return userConfig{}, fmt.Errorf(
			"read the Docker configuration %s: %w",
			filepath.Join(directory, "config.json"),
			err,
		)
	}

	config.directory = directory

	return config, nil
}
