package compose

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDockerConfig(t *testing.T) {
	user := t.TempDir()
	t.Setenv("DOCKER_CONFIG", user)

	if err := os.WriteFile(filepath.Join(user, "config.json"), []byte(`{
  "auths": {"other.example.com": {"auth": "b3RoZXI6c2VjcmV0"}},
  "credsStore": "desktop",
  "credHelpers": {"europe-docker.pkg.dev": "gcloud", "registry.example.com": "old"},
  "cliPluginsExtraDirs": ["/opt/docker/plugins"],
  "currentContext": "remote"
}`), 0o600); err != nil {
		t.Fatal(err)
	}

	directory, cleanup, err := DockerConfig(
		Registry{Server: "registry.example.com", Username: "deploy", Password: []byte("pa:ss\n")},
	)

	if err != nil {
		t.Fatal(err)
	}

	info, err := os.Stat(directory)

	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory: %v %v", info, err)
	}

	path := filepath.Join(directory, "config.json")

	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("config.json: %v %v", info, err)
	}

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	var config struct {
		Auths       map[string]struct{ Auth string } `json:"auths"`
		CredsStore  string                           `json:"credsStore"`
		CredHelpers map[string]string                `json:"credHelpers"`
		Plugins     []string                         `json:"cliPluginsExtraDirs"`
		Context     string                           `json:"currentContext"`
	}

	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}

	// Only the credentials of the registry, which no store or helper of
	// the user hides; the helpers of other registries stay, and docker
	// finds the plugins of the user.
	auth, _ := base64.StdEncoding.DecodeString(config.Auths["registry.example.com"].Auth)

	if len(config.Auths) != 1 || string(auth) != "deploy:pa:ss\n" || config.CredsStore != "" ||
		config.Context != "" ||
		len(config.CredHelpers) != 1 ||
		config.CredHelpers["europe-docker.pkg.dev"] != "gcloud" ||
		!slices.Equal(
			config.Plugins,
			[]string{filepath.Join(user, "cli-plugins"), "/opt/docker/plugins"},
		) {
		t.Errorf("config: %s", data)
	}

	cleanup()

	if _, err := os.Stat(directory); !os.IsNotExist(err) {
		t.Errorf("after cleanup: %v", err)
	}
}

func TestDockerConfigWithoutUserConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("DOCKER_CONFIG", "")
	t.Setenv("HOME", home)

	directory, cleanup, err := DockerConfig(
		Registry{Server: "docker.io", Username: "me", Password: []byte("token")},
	)

	if err != nil {
		t.Fatal(err)
	}

	defer cleanup()

	data, err := os.ReadFile(filepath.Join(directory, "config.json"))

	// Docker Hub has a key of its own.
	if err != nil || !strings.Contains(string(data), `"https://index.docker.io/v1/"`) ||
		!strings.Contains(string(data), filepath.Join(home, ".docker", "cli-plugins")) {
		t.Errorf("config: %s %v", data, err)
	}
}

func TestRegistryValidation(t *testing.T) {
	for _, server := range []string{"registry.example.com", "localhost:5000", "europe-north1-docker.pkg.dev", "10.0.0.1:443"} {
		if err := ValidateRegistryServer(server); err != nil {
			t.Errorf("%s: %v", server, err)
		}
	}

	for _, server := range []string{"", "https://registry.example.com", "registry.example.com/path", "-x", "a b"} {
		if err := ValidateRegistryServer(server); err == nil {
			t.Errorf("server %q accepted", server)
		}
	}

	for _, username := range []string{"", "a:b", "a b", "a\n"} {
		if err := ValidateRegistryUsername(username); err == nil {
			t.Errorf("username %q accepted", username)
		}
	}

	if _, _, err := DockerConfig(Registry{Server: "https://x", Username: "u"}); err == nil {
		t.Error("an invalid server was accepted")
	}
}
