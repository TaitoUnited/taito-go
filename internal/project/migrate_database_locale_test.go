package project

import (
	"strings"
	"testing"
)

func TestMigrateDatabaseLocale(t *testing.T) {
	for name, test := range map[string]struct {
		environment, dialect string
		settings             map[string]string
		want                 string
	}{
		"default of the Bash version": {"dev", "postgres", nil, "fi_FI.UTF-8"},
		"own setting": {
			"dev", "postgres",
			map[string]string{"db_reports_collate": "en_US.UTF-8", "db_database_collate": "C"},
			"en_US.UTF-8",
		},
		"setting of database": {
			"dev", "postgres", map[string]string{"db_database_collate": "sv_SE.UTF-8"}, "sv_SE.UTF-8",
		},
		"local":   {"local", "postgres", map[string]string{"db_reports_collate": "C"}, ""},
		"mysql":   {"dev", "mysql", nil, ""},
		"invalid": {"dev", "postgres", map[string]string{"db_reports_collate": "a b"}, ""},
	} {
		m := newTestMigrator()
		m.consumed = map[string]bool{}
		db := Database{Dialect: test.dialect}
		m.databaseLocale(test.environment, "reports", &db, test.settings)

		if db.Locale != test.want || m.consumed["db_reports_collate"] != (test.want != "") {
			t.Errorf("%s: locale %q, consumed %v", name, db.Locale, m.consumed)
		}

		noted := false

		for key := range m.notes {
			noted = noted || strings.HasPrefix(key[1], "databases.reports")
		}

		if noted != (test.want != "" || name == "invalid") {
			t.Errorf("%s: notes %v", name, m.notes)
		}
	}
}
