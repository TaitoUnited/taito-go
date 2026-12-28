package project

import (
	"cmp"

	"github.com/TaitoUnited/taito-go/internal/database"
)

// bashDatabaseLocale is the locale that the postgres-db plugin of the Bash
// version created a database with when db_ALIAS_collate was not set.
const bashDatabaseLocale = "fi_FI.UTF-8"

// databaseLocale sets the locale of a PostgreSQL database of a remote
// environment to the one that the postgres-db plugin of the Bash version
// created it with: db_ALIAS_collate, or its default. The local environment
// gets none: the postgres image has no such locale, so that creating the
// database would fail.
func (m *migrator) databaseLocale(
	environment, alias string,
	db *Database,
	settings map[string]string,
) {
	if db.Dialect != "postgres" || environment == LocalEnvironment {
		return
	}

	set := legacyDatabaseSetting(settings, alias, "collate")
	locale := cmp.Or(set, bashDatabaseLocale)

	if !database.LocalePattern.MatchString(locale) {
		m.note(
			NoteReview,
			"databases."+alias,
			"db_"+alias+"_collate is not the name of a locale: set locale by hand",
			environment,
		)

		return
	}

	if m.consumed != nil {
		m.consumed["db_"+alias+"_collate"] = true
		m.consumed["db_database_collate"] = true
	}

	db.Locale = locale
	from := "from db_" + alias + "_collate"

	if set == "" {
		from = "the default of the Bash version, as db_" + alias + "_collate is not set"
	}

	m.noteWith(
		noteDetail{
			summary: locale + ", as the Bash version created it; not in local",
			guide:   guideDatabases,
		},
		NoteMapped,
		"databases."+alias+".locale",
		locale+", "+from+": the collation and character classes of a database that Taito creates; "+
			"one that exists keeps its own. local gets none, because the postgres image does not have "+
			"the locale: to use it there, build an image that adds it with localedef, and set locale "+
			"under environments.local.databases."+alias,
		environment,
	)
}
