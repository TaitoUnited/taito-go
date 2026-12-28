package shortform

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

func TestParse(t *testing.T) {
	for _, test := range []struct {
		args    string
		count   int
		words   string
		address string
		fails   bool
	}{
		{args: "start", count: 1, words: "start"},
		{args: "restart:server:dev 1", count: 1, words: "restart", address: "server,dev"},
		{args: "status:dev", count: 1, words: "status", address: "dev"},
		{args: "db connect:dev", count: 2, words: "db connect", address: "dev"},
		{args: "db connect:main:dev", count: 2, words: "db connect", address: "main,dev"},
		{args: "db-deploy:dev", count: 1, words: "db-deploy", address: "dev"},
		{args: "copy to:server:dev a b", count: 2, words: "copy to", address: "server,dev"},
		{args: "database migrate deploy:main:dev", count: 3, words: "database migrate deploy", address: "main,dev"},
		{args: "secret show:dev api-key", count: 2, words: "secret show", address: "dev"},
		// The parts of an address are kept as they are, for CheckAddress.
		{args: "logs::dev", count: 1, words: "logs", address: ",dev"},
		{args: "logs:a:b:c", count: 1, words: "logs", address: "a,b,c"},
		{args: "open:http://example.com", count: 1, words: "open", address: "http,//example.com"},
		// Only the first count arguments are read.
		{args: "exec:server echo a:b", count: 1, words: "exec", address: "server"},
		{args: "seed C:\\data", count: 1, words: "seed"},
		// Not command words.
		{args: "db:dev connect", count: 2, fails: true},
		{args: "db --plan", count: 2, fails: true},
		{args: "-- start", count: 1, fails: true},
		{args: "--help", count: 1, fails: true},
		{args: "http://example.com", count: 1, words: "http", address: "//example.com"},
		{args: "./script:dev", count: 1, fails: true},
		{args: "C:\\x", count: 1, words: "C", address: "\\x"},
		{args: ":dev", count: 1, fails: true},
		{args: "start", count: 2, fails: true},
		{args: "start", count: 0, fails: true},
	} {
		parsed, err := Parse(strings.Fields(test.args), test.count)

		if test.fails {
			if !errors.Is(err, ErrNotShort) {
				t.Errorf("%q: %+v, %v", test.args, parsed, err)
			}

			continue
		}

		if err != nil || strings.Join(parsed.Words, " ") != test.words ||
			strings.Join(parsed.Address, ",") != test.address || parsed.Used != test.count {
			t.Errorf("%q: %+v, %v", test.args, parsed, err)
		}
	}
}

func TestCheckAddress(t *testing.T) {
	for address, want := range map[string]string{
		"":             "",
		"dev":          "",
		"server,dev":   "",
		"pr-12,web.1":  "",
		",dev":         "empty part",
		"server,":      "empty part",
		"a,b,c":        "more than a target and an environment",
		"//example,x":  `"//example" is not a name`,
		"-x":           `"-x" is not a name`,
		"a b":          `"a b" is not a name`,
		"\\x":          "is not a name",
		"server,dev/x": "is not a name",
	} {
		var parts []string

		if address != "" {
			parts = strings.Split(address, ",")
		}

		err := CheckAddress(parts)

		if want == "" && err != nil ||
			want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v; want %q", address, err, want)
		}
	}
}

func TestForms(t *testing.T) {
	for _, test := range []struct{ key, synopsis, command string }{
		{"restart", "restart[:TARGET][:ENV] [INDEX]", "compose restart"},
		{"db-connect", "db connect[:DATABASE][:ENV] [-- CLIENT OPTION ...]", "database connect"},
		{"db-deploy", "db deploy[:DATABASE][:ENV] [SQITCH OPTION ...]", "database migrate deploy"},
		{"env-apply", "env apply:ENV", "environment apply"},
		{"deployment-deploy", "deployment deploy[:WORKFLOW]:ENV [TAG]", "deploy"},
		{"secret-rotate", "secret rotate[:ENV] SECRET", "secret generate"},
		{"secret-update", "secret update[:ENV] SECRET", "secret generate"},
		{"open", "open LINK[:ENV]", "open"},
		{"config", "config:ENV", "config explain"},
		{"down", "down[:ENV]", "compose down"},
	} {
		form, found := Find(test.key)

		if !found || form.Synopsis() != test.synopsis || form.Runs[0].Command != test.command {
			t.Errorf("%s: %q, %+v", test.key, form.Synopsis(), form.Runs)
		}
	}

	if _, found := Find("db connect"); found {
		t.Error("a name with a space is no key")
	}

	if Key([]string{"db", "deploy"}) != Key([]string{"db-deploy"}) {
		t.Error("the hyphenated word has another key")
	}

	var grouped int

	for _, group := range Groups {
		grouped += len(InGroup(group))
	}

	if grouped != len(Forms) {
		t.Errorf("%d of %d forms are in a group", grouped, len(Forms))
	}

	names := func(forms []Form) (list []string) {
		for _, form := range forms {
			list = append(list, form.Name)
		}

		return list
	}

	if got := names(Of("kubernetes restart")); !slices.Equal(got, []string{"restart", "kill"}) {
		t.Errorf("the forms of kubernetes restart: %v", got)
	}

	if retired, found := FindRetired(
		"env-merge",
	); !found ||
		!strings.Contains(retired.Instead, "git") {
		t.Errorf("env merge: %+v", retired)
	}
}

// TestMigrationGuideMapsEveryForm keeps the command mapping of the
// migration guide complete: every short form has a row.
func TestMigrationGuideMapsEveryForm(t *testing.T) {
	t.Parallel()

	page, err := os.ReadFile("../../docs/src/content/docs/legacy/migrate.mdx")

	if err != nil {
		t.Fatal(err)
	}

	_, mapping, found := strings.Cut(string(page), "\n## Command mapping\n")

	if !found {
		t.Fatal("the migration guide has no Command mapping section")
	}

	for _, form := range Forms {
		if !strings.Contains(mapping, "`"+cliname.Command+" "+form.Name) {
			t.Errorf("the command mapping of the migration guide has no row for %q", form.Name)
		}
	}
}
