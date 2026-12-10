package project

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestDetectEnvironmentLogic(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"taito-config.sh": ". scripts/taito/main.sh\n",
		"scripts/taito/main.sh": `if [[ ${taito_target_env} == "pr-"* ]]; then taito_env=dev; fi
if [[ $taito_env == "dev" ]] || [[ $taito_env == f-* ]]; then :; fi
case $taito_env in
  prod) ;;
  h-*) ;;
  *) ;;
esac
`,
		"scripts/taito/project.sh":  "[[ ${taito_env} == dev ]] && x=1\n",
		"scripts/taito/env-dev.sh":  "x=1\n",
		"scripts/taito/env-prod.sh": "x=1\n",
		"scripts/taito/env-pr.sh":   "db_database_name_override=x\n",
		"scripts/taito/env-stag.sh": "x=1\n",
		"scripts/other/env-pr.sh":   "x=1\n",
	}

	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	directory := realPath(root)
	sources := map[string]bool{}

	for _, name := range []string{"taito-config.sh", "scripts/taito/main.sh", "scripts/taito/project.sh", "scripts/taito/env-dev.sh"} {
		sources[filepath.Join(directory, filepath.FromSlash(name))] = true
	}

	// env-prod.sh is not sourced because only dev was migrated, but prod is
	// an environment of taito_environments.
	logic := detectEnvironmentLogic(directory, sources, []string{"dev", "prod"})

	if !slices.Equal(logic.files, []string{"scripts/taito/env-pr.sh", "scripts/taito/env-stag.sh"}) ||
		!reflect.DeepEqual(logic.tests, map[string][]string{"scripts/taito/main.sh": {"f-*", "h-*", "pr-*"}}) {
		t.Fatalf("logic %+v", logic)
	}

	if !slices.Equal(logic.sources(), []string{"scripts/taito/env-pr.sh", "scripts/taito/env-stag.sh", "scripts/taito/main.sh"}) {
		t.Errorf("sources %v", logic.sources())
	}

	if logic := detectEnvironmentLogic(directory, map[string]bool{filepath.Join(directory, "taito-config.sh"): true}, nil); logic.found() {
		t.Errorf("found logic without environment tests: %+v", logic)
	}
}

func TestDifferentSettings(t *testing.T) {
	sample := map[string]string{"taito_env": "dev", "taito_target_env": "pr-1", "taito_domain": "pr-1.example.com",
		"db_database_name": "orders_pr_1", "taito_zone": "acme", "lowercase": "x", "SECONDS": "2"}
	base := map[string]string{"taito_env": "dev", "taito_target_env": "dev", "taito_domain": "dev.example.com",
		"db_database_name": "orders_dev", "taito_zone": "acme", "taito_basic_auth_enabled": "true", "SECONDS": "1"}

	if got := differentSettings(sample, base); !slices.Equal(got, []string{"db_database_name", "taito_basic_auth_enabled", "taito_domain"}) {
		t.Errorf("differentSettings = %v", got)
	}
}
