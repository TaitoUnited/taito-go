package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// dockerWorkflow is a workflow of the Bash version with steps that run its
// image: two jobs, a folded command, one step whose uses line comes first,
// and steps that the migration cannot convert.
const dockerWorkflow = `jobs:
  deploy:
    steps:
      - uses: actions/checkout@v6

      - name: Migrate
        uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          args: db deploy:${{ env.ENV }}

      - name: Deploy
        uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          args: >
            deployment deploy:${{ env.ENV }}
            ${{ github.sha }}

      - name: Notify
        uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          entrypoint: /bin/sh
          args: -c "scripts/notify.sh"
  cleanup:
    steps:
      - uses: TaitoUnited/taito-go@v1.0.0
      - uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          args: db drop:pr-1
      - name: Unknown
        uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          args: no-such-command:dev
`

// TestDockerSteps reads the steps that run the image of the Bash version.
func TestDockerSteps(t *testing.T) {
	steps := dockerSteps(strings.Split(dockerWorkflow, "\n"))

	want := []string{
		`5-10 uses 6 args "db deploy:${{ env.ENV }}" lines [7 8] problem ""`,
		`10-17 uses 11 args "deployment deploy:${{ env.ENV }} ${{ github.sha }}" ` +
			`lines [12 13 14 15] problem ""`,
		`17-22 uses 18 args "" lines [19] problem "the step sets with.entrypoint, which the ` +
			`image of the Bash version read, so the migration cannot convert it"`,
		`25-28 uses 25 args "db drop:pr-1" lines [26 27] problem ""`,
		`28-33 uses 29 args "no-such-command:dev" lines [30 31] problem ""`,
	}

	var got []string

	for _, step := range steps {
		got = append(got, step.String())
	}

	if !slices.Equal(got, want) {
		t.Errorf("steps:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// TestWorkflowEdits converts the steps to run steps that call taito-go,
// with the setup step of the GitHub Action once in each job that lacks
// it, and puts the others on the checklist.
func TestWorkflowEdits(t *testing.T) {
	directory := t.TempDir()
	file := ".github/workflows/pipeline.yaml"
	path := filepath.Join(directory, filepath.FromSlash(file))

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(dockerWorkflow), 0o600); err != nil {
		t.Fatal(err)
	}

	m := confirmMigrator()
	m.directory = directory
	m.toolsVersion = "1.2.3"
	m.usage.files[file] = &scannedFile{kind: kindWorkflow}
	lines := strings.Split(dockerWorkflow, "\n")
	edits := m.workflowEdits(file, lines)

	var list []FileEdit

	for _, index := range slices.Sorted(func(yield func(int) bool) {
		for index := range edits {
			if !yield(index) {
				return
			}
		}
	}) {
		if edit := edits[index]; edit.Delete || edit.New != edit.Old {
			list = append(list, edit)
		}
	}

	if err := ApplyEdits(directory, list); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	want := `jobs:
  deploy:
    steps:
      - uses: actions/checkout@v6

      - uses: TaitoUnited/taito-go@v1.2.3
        with:
          tools: container
          tools-image: ghcr.io/taitounited/taito-tools:gcp-1.2.3

      - name: Migrate
        run: taito-go db deploy:${{ env.ENV }}

      - name: Deploy
        run: taito-go deployment deploy:${{ env.ENV }} --yes ${{ github.sha }}

      - name: Notify
        uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          entrypoint: /bin/sh
          args: -c "scripts/notify.sh"
  cleanup:
    steps:
      - uses: TaitoUnited/taito-go@v1.0.0
      - run: taito-go db drop:pr-1 --yes
      - name: Unknown
        uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp
        with:
          args: no-such-command:dev
`

	if string(data) != want {
		t.Errorf("workflow:\n%s\nwant:\n%s", data, want)
	}

	item, found := m.checklist.items["ci-docker-steps:"+file]

	if !found || len(item.Uses) != 2 || item.Uses[0].Line != 19 || item.Uses[1].Line != 30 {
		t.Errorf("checklist item: %+v", item)
	}
}

// TestCICondition writes an example condition with the patterns.
func TestCICondition(t *testing.T) {
	if got := ciCondition([]string{"dev", "pr-*"}); got !=
		"env.ENV == 'dev' || startsWith(env.ENV, 'pr-')" {
		t.Errorf("condition %q", got)
	}

	if got := ciCondition(nil); got != "false" {
		t.Errorf("condition %q", got)
	}
}

// TestTestedNames finds the names that a configuration tests one by one,
// such as canary, and the environment whose settings each runs with.
func TestTestedNames(t *testing.T) {
	file := filepath.Join(t.TempDir(), "main.sh")
	script := `if [[ ${taito_target_env} == "pr-"* ]]; then taito_env=dev
elif [[ ${taito_target_env} == "canary" ]]; then taito_env=prod; fi
[[ $taito_env == "local" ]] && x=1
[ "$taito_target_env" = "hotfix" ] && x=2
if [[ $taito_env == "dev" ]]; then y=1; fi
`

	if err := os.WriteFile(file, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	got := testedNames(map[string]bool{file: true}, []string{"dev", "prod"})

	if !slices.Equal(got, []string{"canary", "hotfix"}) {
		t.Errorf("names %v", got)
	}

	listed := []string{"dev", "prod"}

	for _, test := range []struct {
		name, env, want string
	}{
		{"canary", "prod", "prod"},
		{"hotfix", "hotfix", ""},
		{"other", "staging", ""},
		{"other", "local", ""},
	} {
		run := LegacyRun{Variables: map[string]string{"taito_env": test.env}}

		if got := runsAs(test.name, run, listed); got != test.want {
			t.Errorf("%s with taito_env=%s runs as %q, not %q", test.name, test.env, got, test.want)
		}
	}
}

// TestPlanNamesWithPatterns keeps taito_env as a variable of its own when
// a pattern runs with the settings of another environment.
func TestPlanNamesWithPatterns(t *testing.T) {
	settings := map[string]map[string]string{
		"dev":  {"taito_env": "dev", "taito_target_env": "dev"},
		"prod": {"taito_env": "prod", "taito_target_env": "prod"},
	}

	names := planNames(settings, nil)

	if names.to["taito_env"] != "TAITO_ENV" {
		t.Errorf("without patterns: %v", names.to["taito_env"])
	}

	names = planNames(settings, map[string]map[string]string{
		"pr-1": {"taito_env": "dev", "taito_target_env": "pr-1"},
	})

	if names.to["taito_env"] == "TAITO_ENV" || names.to["taito_target_env"] != "TAITO_ENV" {
		t.Errorf("with a pattern: taito_env %v, taito_target_env %v",
			names.to["taito_env"], names.to["taito_target_env"])
	}
}

// TestDefinedPatterns reads the patterns of a taito.yaml that a person
// wrote, which a migration that keeps the file does not report as lost.
func TestDefinedPatterns(t *testing.T) {
	path := filepath.Join(t.TempDir(), ConfigName)
	data := "version: 1\nenvironments:\n  dev: {}\n  pr-*:\n    extends: dev\n  f-*: {}\n"

	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := DefinedPatterns(path); !slices.Equal(got, []string{"f-*", "pr-*"}) {
		t.Errorf("patterns %v", got)
	}

	if got := DefinedPatterns(filepath.Join(t.TempDir(), ConfigName)); got != nil {
		t.Errorf("patterns of a missing file %v", got)
	}
}

// TestMissingDatabasePassword puts a remote database on the checklist when
// the secret with the password of its user is not mapped, once for all its
// environments.
func TestMissingDatabasePassword(t *testing.T) {
	m := newTestMigrator()
	m.cleanMode = true

	for _, environment := range []string{"dev", "prod", "local"} {
		databases := map[string]Database{"database": {
			Name:  "orders_" + environment,
			Roles: DatabaseRoles{Manager: DatabaseRole{User: "orders_" + environment}},
		}}

		m.passwordSecrets(environment, databases, map[string]string{}, secretMapping{
			aliases: map[string]string{},
		})
	}

	item, found := m.checklist.items["database-password:database"]

	if !found || !strings.Contains(item.Why, "dev and prod connect as orders_") ||
		!strings.Contains(item.Do, "databases.database.passwordSecret") {
		t.Errorf("item: %+v", item)
	}

	// A mapped secret needs nothing.
	m = newTestMigrator()
	m.cleanMode = true
	databases := map[string]Database{"database": {
		Name:  "orders_dev",
		Roles: DatabaseRoles{Manager: DatabaseRole{User: "orders_dev"}},
	}}

	m.passwordSecrets("dev", databases, map[string]string{}, secretMapping{
		aliases: map[string]string{"orders-dev-db-mgr.password": "db-mgr.password"},
	})

	if _, found := m.checklist.items["database-password:database"]; found ||
		databases["database"].PasswordSecret != "db-mgr.password" {
		t.Errorf("mapped: %+v", databases["database"])
	}
}
