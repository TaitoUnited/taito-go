package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// reportOf returns the plain text of the report of a migration.
func reportOf(t *testing.T, result migrationResult, verbose bool) string {
	t.Helper()

	var out bytes.Buffer

	if err := ui.Write(&out, migrationReport(result, false, verbose)...); err != nil {
		t.Fatal(err)
	}

	return out.String()
}

// migrationOf is a migration of dev, local and prod with notes of each
// kind.
func migrationOf() project.Migration {
	all := []string{"dev", "local", "prod"}

	return project.Migration{
		Environments: all,
		Variables:    7,
		Notes: []project.MigrationNote{
			{Kind: project.NoteMapped, Subject: "databases.db.passwordSecret",
				Message: "secret db-app.password, which holds the password of orders_local_app",
				Summary: "secret db-app.password", Environments: []string{"local"}},
			{Kind: project.NoteMapped, Subject: "databases.db.passwordSecret",
				Message: "secret db-mgr.password, which holds the password of orders_dev",
				Summary: "secret db-mgr.password", Environments: []string{"dev"}},
			{Kind: project.NoteMapped, Subject: "databases.db.passwordSecret",
				Message: "secret db-mgr.password, which holds the password of orders_prod",
				Summary: "secret db-mgr.password", Environments: []string{"prod"}},
			{Kind: project.NoteMapped, Subject: "links", Message: "from link_urls",
				Environments: all},
			{Kind: project.NoteDropped, Subject: "2 settings",
				Message: "only the sourced configuration reads them (default_ 2)",
				Summary: "only the sourced configuration reads them",
				Names:   []string{"default_a", "default_b"}},
			{Kind: project.NoteDropped, Subject: "bucket",
				Message: "not plugin settings (local variables or invocation state)"},
			{Kind: project.NoteDropped, Subject: "dockerfile",
				Message: "not plugin settings (local variables or invocation state)"},
			{Kind: project.NoteReview, Subject: "taito_default_password",
				Message: "kept in legacy.variables, so it applies to every environment, as in 1.x",
				Summary: "Make sure that it is not a real password.",
				Guide:   project.MigrationGuide + "#the-taito_default_password-note"},
			{Kind: project.NoteReview, Subject: "taito_state_path",
				Message: "made relative to the project directory", Environments: []string{"dev"}},
		},
	}
}

// TestMigrationReportPutsReviewFirst orders the report by what its reader
// does, and groups the notes that say the same.
func TestMigrationReportPutsReviewFirst(t *testing.T) {
	t.Parallel()

	result := migrationResult{
		source:    "/work/orders/taito-config.sh",
		target:    "/work/orders/taito.yaml",
		migration: migrationOf(),
	}
	report := reportOf(t, result, false)

	for _, want := range []string{
		"Migrated taito-config.sh\nSource            /work/orders/taito-config.sh\n" +
			"taito.yaml        not written: printed to stdout; pass --write to write it\n",
		"Settings          4 mapped, 0 kept, 4 dropped, 2 to review\n",
		"Review (2)\n• taito_default_password\n  Make sure that it is not a real password.\n" +
			"  https://taitounited.github.io/taito-go/legacy/migrate/#the-taito_default_password-note\n" +
			"• taito_state_path (dev)\n  Made relative to the project directory.\n",
		"databases.db.passwordSecret  local: secret db-app.password\n" +
			"                             dev, prod: secret db-mgr.password\n" +
			"links                        from link_urls\n",
		"2 settings          only the sourced configuration reads them\n" +
			"bucket, dockerfile  not plugin settings (local variables or invocation state)\n" +
			"--verbose lists the settings behind each count.\n",
		"Next steps\n1. Work through the review notes above.\n" +
			"2. Write taito.yaml: taito-go config migrate --write\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}

	if strings.Index(report, "Review") > strings.Index(report, "Mapped to typed sections (4)") {
		t.Errorf("review after mapped:\n%s", report)
	}

	verbose := reportOf(t, result, true)

	for _, want := range []string{
		"  Kept in legacy.variables, so it applies to every environment, as in 1.x.\n",
		"                             dev: secret db-mgr.password, which holds the password of orders_dev\n",
		"                    default_a default_b\n",
		"only the sourced configuration reads them (default_ 2)",
	} {
		if !strings.Contains(verbose, want) {
			t.Errorf("verbose report lacks %q:\n%s", want, verbose)
		}
	}

	if strings.Contains(verbose, "--verbose lists") {
		t.Errorf("verbose report hints at --verbose:\n%s", verbose)
	}
}

// TestMigrationReportExplainsWhyNothingWasWritten names the problem, or
// the lost environments, and the command that writes taito.yaml anyway.
func TestMigrationReportExplainsWhyNothingWasWritten(t *testing.T) {
	t.Parallel()

	migration := migrationOf()
	migration.Lost = []string{"scripts/taito/env-stag.sh"}
	report := flat(reportOf(t, migrationResult{
		source: "/work/orders/taito-config.sh", target: "/work/orders/taito.yaml",
		migration: migration, lost: true,
		options: migrateOptions{write: true, force: true, alone: true},
	}, false))

	for _, want := range []string{
		"taito.yaml not written: environments set up by name would stop working",
		"Warning: environments set up by name would stop working " +
			"scripts/taito/env-stag.sh set up environments by name",
		"taito-go config migrate --no-user-config --write --force --accept-lost-environments",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}

	migration = migrationOf()
	migration.Problem = errors.New("databases.db: unknown field")
	report = flat(reportOf(t, migrationResult{
		source: "/work/orders/taito-config.sh", target: "/work/orders/taito.yaml",
		migration: migration, options: migrateOptions{write: true},
	}, false))

	for _, want := range []string{
		"taito.yaml not written: the converted configuration does not load",
		"Error: the converted configuration does not load databases.db: unknown field",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report lacks %q:\n%s", want, report)
		}
	}
}

// TestUserDefaultsReport lists each group of settings with what to do.
func TestUserDefaultsReport(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	_, groups := project.MigrateUserDefaults(map[string]string{"taito_image": "x", "foo": "1"})
	blocks := userDefaultsReport("/home/me/.taito/taito-config.sh",
		"/home/me/.taito/defaults.yaml", 2, groups, true, false)

	if err := ui.Write(&out, blocks...); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"defaults.yaml  /home/me/.taito/defaults.yaml\n",
		"• Settings of the Taito CLI 1.x runtime (1)\n" +
			"  The 1.x commands still read them from ~/.taito/taito-config.sh: leave them there.\n" +
			"  taito_image\n",
		"• Other variables (1)\n",
		"2. Check the file: taito-go config validate --defaults /home/me/.taito/defaults.yaml\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}
