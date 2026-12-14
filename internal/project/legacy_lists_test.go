package project

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func TestTidyList(t *testing.T) {
	m := migrator{}

	for _, test := range []struct{ name, value, want string }{
		// A list with a line break gets a word a line, ending in one.
		{"taito_cicd_secrets", "\n    app-db-mgr.password\n    app-token.secret\n", "app-db-mgr.password\napp-token.secret\n"},
		{"taito_remote_secrets", "\n  a.auth:htpasswd-plain\n\n  b.key:manual c.key:random\n  ", "a.auth:htpasswd-plain\nb.key:manual\nc.key:random\n"},
		// A single word, and a list on one line, stay plain scalars.
		{"taito_testing_secrets", "\n    app-basic-auth.auth\n", "app-basic-auth.auth"},
		{"taito_networks", " default ", "default"},
		{"taito_extensions", "./a  ./b", "./a ./b"},
		// Whitespace only is empty, unless a reader tells the two apart.
		{"taito_local_secrets", "\n", ""},
		{"taito_secrets", "\n  ", "\n  "},
		{"taito_targets", " ", " "},
		// taito::is_target_of_type matches the words of a list of targets
		// that spaces surround: the tidy value matches the same words.
		{"taito_containers", " client server pdfservice storage ", "client server pdfservice storage"},
		{"taito_buckets", " bucket ", "bucket"},
		{"taito_databases", "\n  database\n", "database\n"},
		{"taito_containers", "\n  client\n  server\n", "client\nserver\n"},
		{"taito_containers", "\tclient\tserver", "client\nserver\n"},
		{"taito_containers", "client server\n  admin\n", "client server\n  admin\n"},
		// Settings whose layout matters, or that are not word lists, stay.
		{"taito_secret_hints", "\n  * basic-auth=Basic authentication\n", "\n  * basic-auth=Basic authentication\n"},
		{"link_urls", "\n  * app=https://example.com App\n", "\n  * app=https://example.com App\n"},
		{"taito_storages", " bucket ", " bucket "},
		{"taito_project_note", "\n  a\n  b\n", "\n  a\n  b\n"},
		// Bash does not split at a carriage return, unlike strings.Fields.
		{"taito_secrets", "\n  a\r\n  b\r\n", "\n  a\r\n  b\r\n"},
	} {
		if got := m.tidyList(test.name, test.value); got != test.want {
			t.Errorf("tidyList(%s, %q) = %q, want %q", test.name, test.value, got, test.want)
		}
	}

	// A project file that reads a list, or the copy of it that the runtime
	// makes, keeps its layout.
	references := projectReferences{
		words: map[string]string{
			"taito_cicd_secrets":      "ci.sh",
			"taito_container_targets": "main.tf",
		},
		patterns:  map[string]string{},
		untracked: map[string]bool{},
	}
	m.references = &references

	for _, name := range []string{"taito_cicd_secrets", "taito_containers"} {
		if value := "\n  a\n  b\n"; m.tidyList(name, value) != value || m.tidied(name) {
			t.Errorf("%s: tidied although a project file reads it", name)
		}
	}

	if m.tidyList("taito_remote_secrets", "\n  a\n  b\n") != "a\nb\n" {
		t.Error("taito_remote_secrets: not tidied")
	}
}

// TestTidyListSplitsTheSameWords checks with Bash that the runtime splits
// a tidy list into the same words, and that taito::is_target_of_type of
// legacy/lib/bash/target.bash matches the same ones.
func TestTidyListSplitsTheSameWords(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}

	target, err := os.ReadFile(filepath.Join("..", "..", "legacy", "lib", "bash", "target.bash"))

	if err != nil {
		t.Fatal(err)
	}

	words := func(value string) (string, string) {
		t.Helper()

		script := string(target) + `
set -f
value=$1 taito_containers=$1
for word in ${value}; do printf '%s|' "${word}"; done
printf '\n'
for word in client server database; do
  if taito::is_target_of_type container "${word}"; then printf '%s|' "${word}"; fi
done`
		output, err := process.Exec{}.Output(
			context.Background(),
			process.Bash(script, value),
			io.Discard,
		)

		if err != nil {
			t.Fatal(err)
		}

		split, matched, _ := strings.Cut(string(output), "\n")

		return split, matched
	}

	m := migrator{}

	for _, value := range []string{"\n    client\n    server\n", " client server database ", "\n  client\n", "\tclient\tserver", "client server\n  database\n",
		"\n", "client"} {
		tidy := m.tidyList("taito_containers", value)
		split, matched := words(value)
		tidySplit, tidyMatched := words(tidy)

		if split != tidySplit || matched != tidyMatched {
			t.Errorf(
				"%q: Bash splits %q and matches %q; tidy %q splits %q and matches %q",
				value,
				split,
				matched,
				tidy,
				tidySplit,
				tidyMatched,
			)
		}
	}
}

// TestMigrationTidiesLists converts environments whose word lists differ
// only in layout, and an override that changes the words, and checks that
// the check of the result accepts the tidy lists.
func TestMigrationTidiesLists(t *testing.T) {
	runs := map[string]LegacyRun{}

	for _, environment := range []string{"dev", "prod", "local"} {
		runs[environment] = LegacyRun{Variables: map[string]string{
			"taito_project":      "orders",
			"taito_plugins":      "docker",
			"taito_cicd_secrets": "\n    orders-" + environment + "-db-mgr.password\n    orders-" + environment + "-token.secret\n",
			"taito_containers":   " client server ",
			"taito_secret_hints": "\n  * token=API token\n",
		}}
	}

	runs["prod"].Variables["taito_containers"] = "\n  client server\n"
	runs["local"].Variables["taito_containers"] = " client server database "

	migration, _, err := convertWithPatterns(
		migrator{directory: t.TempDir(), listed: []string{"dev", "prod"}},
		runs,
	)

	if err != nil || migration.Problem != nil {
		t.Fatalf("convert: %v, %v\n%s", err, migration.Problem, migration.YAML)
	}

	text := string(migration.YAML)

	for _, want := range []string{
		"    taito_cicd_secrets: |\n      orders-dev-db-mgr.password\n      orders-dev-token.secret\n",
		"        taito_cicd_secrets: |\n          orders-prod-db-mgr.password\n          orders-prod-token.secret\n",
		"    taito_containers: client server\n",
		"        taito_containers: client server database\n",
		// The line structure of the hints stays.
		"    taito_secret_hints: |2\n\n        * token=API token\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("taito.yaml lacks %q:\n%s", want, text)
		}
	}

	// In prod only client is next to spaces, so its list stays as it is.
	if !strings.Contains(text, "        taito_containers: |2\n\n            client server\n") {
		t.Errorf("prod taito_containers changed:\n%s", text)
	}

	for _, note := range migration.Notes {
		if note.Kind == NoteReview &&
			strings.Contains(note.Message, "taito.yaml exports a different value") {
			t.Errorf("unexpected note %+v", note)
		}
	}
}

func TestExportProblemsComparesWordsOfTidyLists(t *testing.T) {
	tidied := func(name string) bool { return name == "taito_cicd_secrets" }
	want := map[string]string{
		"taito_cicd_secrets": "\n  a\n  b\n",
		"taito_secret_hints": "\n  * a=A\n",
	}

	if found := exportProblems(
		map[string]string{"taito_cicd_secrets": "a\nb\n", "taito_secret_hints": "\n  * a=A\n"},
		want,
		nil,
		tidied,
	); len(
		found,
	) > 0 {
		t.Errorf("problems %v", found)
	}

	// Other settings must be the same text, and a tidy list the same words.
	found := exportProblems(
		map[string]string{"taito_cicd_secrets": "b\na\n", "taito_secret_hints": "* a=A\n"},
		want,
		nil,
		tidied,
	)
	names := make([]string, len(found))

	for index, problem := range found {
		names[index] = problem[0]
	}

	if !slices.Equal(names, []string{"taito_cicd_secrets", "taito_secret_hints"}) {
		t.Errorf("problems %v", found)
	}
}
