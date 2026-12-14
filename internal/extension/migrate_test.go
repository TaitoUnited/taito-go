package extension

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func legacyPlugin(t *testing.T) Plugin {
	t.Helper()
	directory := t.TempDir()

	for _, name := range []string{"db-proxy-50", "env-apply-30"} {
		if err := os.WriteFile(
			filepath.Join(directory, name),
			[]byte("#!/bin/bash\ntaito::call_next \"$@\"\n"),
			0o755,
		); err != nil {
			t.Fatal(err)
		}
	}

	plugin, err := inspectPlugin("legacy", directory)

	if err != nil {
		t.Fatal(err)
	}

	return plugin
}

func TestMigrationApplyMovesHandlersAndWritesTheManifest(t *testing.T) {
	plugin := legacyPlugin(t)
	migration, err := Migrate(plugin, func(string) []Anchor { return nil })

	if err != nil {
		t.Fatal(err)
	}

	if err := migration.Apply(); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{ManifestName, "bin/db-proxy-50", "bin/env-apply-30"} {
		if !fileExists(filepath.Join(plugin.Directory, path)) {
			t.Errorf("%s is missing", path)
		}
	}

	if _, err := ReadManifest(filepath.Join(plugin.Directory, ManifestName)); err != nil {
		t.Fatal(err)
	}
}

func TestMigrationApplyRollsBackAFailedMove(t *testing.T) {
	plugin := legacyPlugin(t)
	migration, err := Migrate(plugin, func(string) []Anchor { return nil })

	if err != nil {
		t.Fatal(err)
	}

	// The second move fails: its source has gone.
	missing := filepath.Join(plugin.Directory, "env-apply-30")

	if err := os.Remove(missing); err != nil {
		t.Fatal(err)
	}

	if err := migration.Apply(); err == nil {
		t.Fatal("Apply succeeded")
	}

	entries, err := os.ReadDir(plugin.Directory)

	if err != nil {
		t.Fatal(err)
	}

	var names []string

	for _, entry := range entries {
		if !entry.IsDir() {
			names = append(names, entry.Name())
		}
	}

	if len(names) != 1 || names[0] != "db-proxy-50" {
		t.Fatalf("left %q", names)
	}
}

func TestMigrationApplyRefusesToReplaceFiles(t *testing.T) {
	plugin := legacyPlugin(t)
	migration, err := Migrate(plugin, func(string) []Anchor { return nil })

	if err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(plugin.Directory, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(plugin.Directory, "bin", "db-proxy-50"),
		nil,
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	if err := migration.Apply(); err == nil {
		t.Fatal("replaced bin/db-proxy-50")
	}

	if !fileExists(filepath.Join(plugin.Directory, "db-proxy-50")) {
		t.Fatal("moved a handler")
	}
}

func TestMigrateNotesALowercasedName(t *testing.T) {
	plugin := legacyPlugin(t)

	for name, notes := range map[string]int{"legacy": 0, "Legacy": 1} {
		plugin.Name = name
		migration, err := Migrate(plugin, func(string) []Anchor { return nil })

		if err != nil || migration.Manifest.Name != "legacy" || len(migration.Notes) != notes {
			t.Fatalf(
				"%s: manifest %q, notes %q, %v",
				name,
				migration.Manifest.Name,
				migration.Notes,
				err,
			)
		}
	}

	plugin.Name = "Legacy"
	migration, _ := Migrate(plugin, func(string) []Anchor { return nil })

	if want := "the manifest is named legacy: steps of other extensions anchored to Legacy/STEP must use legacy/STEP"; migration.Notes[0] != want {
		t.Fatalf("note %q", migration.Notes[0])
	}
}

// TestMigrationApplyRefusesAnInvalidDraft checks that a handler whose
// command has no valid version 2 name stops Apply before it moves files.
func TestMigrationApplyRefusesAnInvalidDraft(t *testing.T) {
	plugin := legacyPlugin(t)
	handler := filepath.Join(plugin.Directory, "db_proxy-50")

	if err := os.WriteFile(
		handler,
		[]byte("#!/bin/bash\ntaito::call_next \"$@\"\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	plugin, err := inspectPlugin("legacy", plugin.Directory)

	if err != nil {
		t.Fatal(err)
	}

	migration, err := Migrate(plugin, func(string) []Anchor { return nil })

	if err != nil {
		t.Fatal(err)
	}

	if !slices.ContainsFunc(
		migration.Notes,
		func(note string) bool { return strings.Contains(note, "the command db_proxy") },
	) {
		t.Errorf("notes %q", migration.Notes)
	}

	if err := migration.Apply(); err == nil ||
		!strings.Contains(
			err.Error(),
			"db_proxy-50: the command db_proxy is not a valid command name",
		) {
		t.Fatalf("Apply = %v", err)
	}

	if !fileExists(handler) || fileExists(filepath.Join(plugin.Directory, ManifestName)) {
		t.Fatal("Apply moved a handler or wrote the manifest")
	}
}
