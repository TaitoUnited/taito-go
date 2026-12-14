package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func legacyComposeFixture(environment string) project.Effective {
	return project.Effective{
		Path:        "/p/taito.yaml",
		Directory:   "/p",
		Environment: environment,
		Legacy: &project.LegacyConfig{Project: "demo", Variables: map[string]string{
			"taito_default_password": "local-default", "taito_app_url": "http://localhost:9999",
		}},
		Databases: map[string]project.Database{
			"database": {
				Dialect: "postgres",
				Host:    "demo-database",
				Name:    "demo_local",
				Port:    5432,
			},
		},
	}
}

func TestLegacyComposeVariables(t *testing.T) {
	variables, err := LegacyComposeVariables(
		legacyComposeFixture("local"),
		[]string{"local", "dev"},
	)

	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"taito_project=demo", "taito_default_password=local-default", "taito_app_url=http://localhost:9999",
		"db_database_name=demo_local", "db_database_port=5432", "taito_environments=local dev"} {
		if !slices.Contains(variables.Inherited, want) {
			t.Errorf("inherited lacks %q: %q", want, variables.Inherited)
		}
	}

	want := []string{"taito_env=local", "taito_target_env=local", "dockerfile=Dockerfile"}

	if uid := os.Getuid(); uid >= 0 {
		gid := strconv.Itoa(os.Getgid())
		want = append(
			want,
			"taito_host_user="+strconv.Itoa(uid)+":"+gid,
			"taito_host_user_uid="+strconv.Itoa(uid),
			"taito_host_user_gid="+gid,
		)
	}

	if !slices.Equal(variables.Shown, want) {
		t.Errorf("shown %q, want %q", variables.Shown, want)
	}

	// Settings of taito.yaml never reach the printed variables.
	if strings.Contains(strings.Join(variables.Shown, " "), "local-default") {
		t.Errorf("shown variables hold the default password: %q", variables.Shown)
	}
}

func TestLegacyComposeVariablesOfSelectedEnvironment(t *testing.T) {
	variables, err := LegacyComposeVariables(legacyComposeFixture("dev"), []string{"dev", "local"})

	if err != nil || !slices.Contains(variables.Shown, "taito_env=dev") ||
		!slices.Contains(variables.Shown, "taito_target_env=dev") {
		t.Fatalf("variables %q, error %v", variables.Shown, err)
	}
}

func TestLegacyComposeVariablesWithoutLegacySection(t *testing.T) {
	config := legacyComposeFixture("local")
	config.Legacy = nil

	variables, err := LegacyComposeVariables(config, []string{"dev", "local"})

	if err != nil || variables.Shown != nil || variables.Inherited != nil {
		t.Fatalf("variables %+v, error %v", variables, err)
	}
}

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
		!slices.Contains(commands[0].Environment, "IMAGE_TAG=1.2.3") {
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

// In local, the literal assignments of taito-user-config.sh override the
// settings of taito.yaml; on a server they do not apply.
func TestLegacyComposeVariablesWithUserConfig(t *testing.T) {
	directory := t.TempDir()
	content := "# my settings\ntaito_app_url=http://localhost:7777\nexport my_port='8 0'\nother=$HOME/x\nif true; then\n  late=1\nfi\n"

	if err := os.WriteFile(
		filepath.Join(directory, project.LegacyUserConfigName),
		[]byte(content),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	config := legacyComposeFixture("local")
	config.Directory = directory
	variables, err := LegacyComposeVariables(config, []string{"local", "dev"})

	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"taito_app_url=http://localhost:7777", "my_port=8 0", "taito_default_password=local-default"} {
		if !slices.Contains(variables.Inherited, want) {
			t.Errorf("inherited lacks %q: %q", want, variables.Inherited)
		}
	}

	for _, entry := range variables.Inherited {
		if strings.HasPrefix(entry, "taito_app_url=http://localhost:9999") ||
			strings.HasPrefix(entry, "other=") ||
			strings.HasPrefix(entry, "late=") {
			t.Errorf("inherited %q", entry)
		}
	}

	if variables.UserConfig != filepath.Join(directory, project.LegacyUserConfigName) ||
		!slices.Equal(
			variables.UserVariables,
			[]string{"my_port", "taito_app_url"},
		) || len(variables.Notes) != 2 ||
		variables.Notes[0].Name != "other" || variables.Notes[1].Line != 5 {
		t.Errorf(
			"user config %q %q %+v",
			variables.UserConfig,
			variables.UserVariables,
			variables.Notes,
		)
	}

	config.Environment = "prod"

	if variables, err = LegacyComposeVariables(
		config,
		[]string{"local", "prod"},
	); err != nil ||
		variables.UserConfig != "" ||
		!slices.Contains(variables.Inherited, "taito_app_url=http://localhost:9999") {
		t.Errorf("on a server: %+v %v", variables, err)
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
