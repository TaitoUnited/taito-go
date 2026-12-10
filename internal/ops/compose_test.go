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
