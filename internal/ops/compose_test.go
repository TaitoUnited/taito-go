package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func TestComposeRunsInLocalOrOnAServer(t *testing.T) {
	config := project.Effective{
		Path:        "/p/taito.yaml",
		Directory:   "/p",
		Environment: "dev",
		Compose:     &project.Compose{},
	}

	if ComposeRuns(config) {
		t.Error("dev without a host runs Compose")
	}

	if _, _, _, err := ComposeStep(
		config,
		"up",
		nil,
		"",
		ComposeVariables{},
	); err == nil ||
		!strings.Contains(err.Error(), "set environments.dev.compose.host") {
		t.Errorf("step in dev: %v", err)
	}

	config.Compose.Host = "ssh://deploy@app1"

	if !ComposeRuns(config) {
		t.Error("dev with a host does not run Compose")
	}

	// The variables of the environment reach Compose on the server, and
	// the image tag that compose.imageTagVariable names, for pull and up.
	config.Compose.ImageTagVariable = "IMAGE_TAG"
	config.Images = map[string]project.Image{"web": {Repository: "registry.example.com/web"}}
	commands, inputs, preflight, err := ComposeStep(
		config,
		"up",
		[]string{"web"},
		"1.2.3",
		ComposeVariables{Shown: []string{"taito_env=dev"}},
	)

	if err != nil || len(commands) != 2 || len(inputs) != 0 ||
		!slices.Contains(commands[1].Environment, "taito_env=dev") ||
		!slices.Contains(commands[1].Environment, "IMAGE_TAG=1.2.3") ||
		!slices.Contains(commands[0].Environment, "IMAGE_TAG=1.2.3") ||
		// The reference of each image with a repository, for pull and up.
		!slices.Contains(
			commands[0].Environment,
			"TAITO_IMAGE_WEB=registry.example.com/web:1.2.3",
		) ||
		!slices.Contains(
			commands[1].Environment,
			"TAITO_IMAGE_WEB=registry.example.com/web:1.2.3",
		) {
		t.Errorf("up: %v %v %v", commands, inputs, err)
	}

	// The check of up interpolates the files with the same variables, on
	// the server of the environment; without compose.registry it needs
	// no credentials.
	if preflight.Check == nil || !slices.Contains(preflight.Check.Environment, "IMAGE_TAG=1.2.3") ||
		preflight.Host == nil || preflight.Host.URL != "ssh://deploy@app1" || preflight.Registry != nil {
		t.Errorf("preflight of up: %+v", preflight)
	}

	config.Compose.Registry = &project.ComposeRegistry{
		Server:         "registry.example.com",
		Username:       "deploy",
		PasswordSecret: "registry",
	}

	if _, _, preflight, err = ComposeStep(
		config,
		"up",
		nil,
		"",
		ComposeVariables{},
	); err != nil ||
		preflight.Registry == nil {
		t.Errorf("preflight with a registry: %+v %v", preflight, err)
	}

	// down pulls nothing and starts nothing: no check, no registry.
	if _, _, preflight, err = ComposeStep(
		config,
		"down",
		nil,
		"",
		ComposeVariables{},
	); err != nil || preflight.Check != nil ||
		preflight.Registry != nil {
		t.Errorf("preflight of down: %+v %v", preflight, err)
	}

	if _, _, _, err := ComposeStep(config, "restart", nil, "", ComposeVariables{}); err == nil {
		t.Error("an unknown step was accepted")
	}

	config.Environment, config.Compose = project.LocalEnvironment, nil

	if !ComposeRuns(config) {
		t.Error("local does not run Compose")
	}

	if _, _, _, err := ComposeStep(
		config,
		"status",
		nil,
		"",
		ComposeVariables{},
	); err == nil ||
		!strings.Contains(err.Error(), "configure compose") {
		t.Errorf("no compose section: %v", err)
	}
}

func TestComposeVariablesProduction(t *testing.T) {
	variables := ComposeVariables{
		Shown: []string{"taito_env=local", "dockerfile=Dockerfile", "taito_host_user=1:1"},
	}
	shown := variables.Shown
	variables.Production()

	if !slices.Equal(
		variables.Shown,
		[]string{"taito_env=local", "taito_host_user=1:1", "dockerfile=Dockerfile.build"},
	) ||
		shown[1] != "dockerfile=Dockerfile" {
		t.Errorf("shown %q, before %q", variables.Shown, shown)
	}

	// Without a legacy section the files may still read ${dockerfile}.
	none := ComposeVariables{}
	none.Production()

	if !slices.Equal(none.Shown, []string{"dockerfile=Dockerfile.build"}) {
		t.Errorf("without a legacy section: %q", none.Shown)
	}
}

// ComposeSecrets copies every secret over one connection, with the group of
// compose.secrets.
func TestComposeSecretsOneCommand(t *testing.T) {
	config := project.Effective{
		Path:        "/p/taito.yaml",
		Directory:   "/p",
		Environment: "prod",
		Compose: &project.Compose{
			Host:    "ssh://deploy@app1",
			Secrets: &project.ComposeSecrets{Directory: "/srv/s", Group: "app"},
		},
		Secrets: map[string]project.Secret{
			"b-key": {
				File: &project.FileSecret{Path: "secrets/b"},
			},
			"a-key": {File: &project.FileSecret{Path: "secrets/a"}},
		},
	}

	commands, inputs, err := ComposeSecrets(config)

	if err != nil || len(commands) != 1 || len(inputs) != 1 || len(inputs[0]) != 2 ||
		inputs[0][0] != (SecretInput{Name: "a-key", Path: "/srv/s/a-key"}) || inputs[0][1].Name != "b-key" {
		t.Fatalf("%v %v %v", commands, inputs, err)
	}

	// The remote command is the last argument of ssh.
	if remote := commands[0].Arguments[len(commands[0].Arguments)-1]; !strings.HasSuffix(
		remote,
		" sh '/srv/s' 'app' '640' '750' 'a-key' 'b-key'",
	) {
		t.Errorf("remote command %q", remote)
	}
}
