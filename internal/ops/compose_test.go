package ops

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func legacyComposeFixture(environment string) project.Effective {
	return project.Effective{
		Path: "/p/taito.yaml", Directory: "/p", Environment: environment,
		Legacy: &project.LegacyConfig{Project: "demo", Variables: map[string]string{
			"taito_default_password": "local-default", "taito_app_url": "http://localhost:9999",
		}},
		Databases: map[string]project.Database{"database": {Dialect: "postgres", Host: "demo-database", Name: "demo_local", Port: 5432}},
	}
}

func TestLegacyComposeVariables(t *testing.T) {
	variables, err := LegacyComposeVariables(legacyComposeFixture("local"), []string{"local", "dev"})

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
		want = append(want, "taito_host_user="+strconv.Itoa(uid)+":"+gid, "taito_host_user_uid="+strconv.Itoa(uid), "taito_host_user_gid="+gid)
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

	if err != nil || !slices.Contains(variables.Shown, "taito_env=dev") || !slices.Contains(variables.Shown, "taito_target_env=dev") {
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
	config := project.Effective{Path: "/p/taito.yaml", Directory: "/p", Environment: "dev", Compose: &project.Compose{}}

	if ComposeRuns(config) {
		t.Error("dev without a host runs Compose")
	}

	if _, _, err := ComposeStep(config, "up", nil, "", ComposeVariables{}); err == nil || !strings.Contains(err.Error(), "set environments.dev.compose.host") {
		t.Errorf("step in dev: %v", err)
	}

	config.Compose.Host = "ssh://deploy@app1"

	if !ComposeRuns(config) {
		t.Error("dev with a host does not run Compose")
	}

	// The variables of the environment reach Compose on the server, and
	// the image tag that compose.imageTagVariable names, for pull and up.
	config.Compose.ImageTagVariable = "IMAGE_TAG"
	commands, inputs, err := ComposeStep(config, "up", []string{"web"}, "1.2.3", ComposeVariables{Shown: []string{"taito_env=dev"}})

	if err != nil || len(commands) != 2 || len(inputs) != 0 || !slices.Contains(commands[1].Environment, "taito_env=dev") ||
		!slices.Contains(commands[1].Environment, "IMAGE_TAG=1.2.3") || !slices.Contains(commands[0].Environment, "IMAGE_TAG=1.2.3") {
		t.Errorf("up: %v %v %v", commands, inputs, err)
	}

	if _, _, err := ComposeStep(config, "restart", nil, "", ComposeVariables{}); err == nil {
		t.Error("an unknown step was accepted")
	}

	config.Environment, config.Compose = project.LocalEnvironment, nil

	if !ComposeRuns(config) {
		t.Error("local does not run Compose")
	}

	if _, _, err := ComposeStep(config, "status", nil, "", ComposeVariables{}); err == nil || !strings.Contains(err.Error(), "configure compose") {
		t.Errorf("no compose section: %v", err)
	}
}
