package database

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestGuideShowsTheSQLOfCreate compares the SQL in the guide on creating a
// database with the statements that Taito runs.
func TestGuideShowsTheSQLOfCreate(t *testing.T) {
	page, err := os.ReadFile(
		"../../docs/src/content/docs/guides/databases/create-drop-recreate.mdx",
	)

	if err != nil {
		t.Fatal(err)
	}

	normal := func(sql string) string {
		return strings.Join(strings.Fields(strings.ReplaceAll(sql, ";", " ")), " ")
	}

	var blocks []string

	for _, match := range regexp.MustCompile("(?s)```sql[^\n]*\n(.*?)```").
		FindAllStringSubmatch(string(page), -1) {
		blocks = append(blocks, match[1])
	}

	grants := Grants{
		Dialect:     "postgres",
		Connection:  Connection{Name: "example", Credentials: Credentials{User: "example"}},
		Manager:     "example",
		Application: "example_app",
		Viewer:      "example_viewer",
	}

	if len(blocks) != 3 {
		t.Fatalf("the guide has %d SQL blocks, want 3", len(blocks))
	}

	if want := normal(strings.Join(granted(t, grants, "create"), " ")); normal(blocks[0]) != want {
		t.Errorf("the guide shows:\n%s\nwant:\n%s", normal(blocks[0]), want)
	}

	grants.Restrict = true
	managed := granted(t, grants, "create")

	for _, statement := range strings.Split(strings.TrimSpace(blocks[1]), "\n") {
		found := false

		for _, want := range managed {
			found = found || normal(want) == normal(statement)
		}

		if !found {
			t.Errorf("create with managed users does not run %s", statement)
		}
	}

	grants.Locale = "fi_FI.UTF-8"

	if want := granted(t, grants, "create")[1]; normal(blocks[2]) != normal(want) {
		t.Errorf("the guide shows %s, want %s", blocks[2], want)
	}
}
