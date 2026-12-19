package project

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestEmptyDefaults(t *testing.T) {
	use := func(text string) []Use { return []Use{{File: "scripts/helm.yaml", Line: 1, Text: text}} }
	m := newTestMigrator()
	m.full = map[string]map[string]string{
		"dev":   {"db_ssl_secret": "", "everywhere": "a", "dashed": "", "colon": ""},
		"prod":  {"db_ssl_secret": "ca", "everywhere": "b", "dashed": "x", "colon": "y"},
		"local": {"everywhere": "c"},
		// The sample of a pattern environment, such as pr-*.
		"pr-1": {"everywhere": "d"},
	}
	m.needed = map[string]string{
		"db_ssl_secret": "db_ssl_secret", "everywhere": "everywhere",
		"dashed": "dashed", "colon": "colon",
	}
	m.usage = &projectUsage{references: map[string][]Use{
		"db_ssl_secret": use("CA: ${db_ssl_secret}"),
		"everywhere":    use("A: ${everywhere}"),
		"dashed":        use("B: ${dashed-default}"),
		"colon":         use("C: ${colon:-default}"),
	}}

	want := map[string]bool{"db_ssl_secret": true, "colon": true}

	if got := m.emptyDefaults(); !reflect.DeepEqual(got, want) {
		t.Errorf("empty defaults %v, want %v", got, want)
	}

	if len(m.notes) != 1 {
		t.Errorf("notes %v, want one", m.notes)
	}
}

func TestUnsetSettings(t *testing.T) {
	lines := []string{
		"a: ${typo_setting}\n",
		"b: ${set_setting}\n",
		"c: ${TAITO_ENV}\n",
		"d: ${taito_mode}\n",
		"e: $${literal_name}\n",
		"# f: ${commented_name}\n",
		"g: ${dashed-default}\n",
		"h: ${CI_BUILD}\n",
		"i: ${taito_project_path}\n",
		"j: ${renamed_setting}\n",
	}
	comment := make([]bool, len(lines))
	comment[5] = true

	m := newTestMigrator()
	m.raw = map[string]bool{"set_setting": true}
	m.names = renames{to: map[string]string{"renamed_setting": "TAITO_RENAMED"}}
	m.rendered = map[string]bool{"scripts/helm.yaml": true, "scripts/helm-dev.yaml": true}
	m.usage = &projectUsage{files: map[string]*scannedFile{
		"scripts/helm.yaml": {kind: kindValues, lines: lines, comment: comment},
		// A Compose file is not rendered by Taito: Compose reads an unset
		// name as empty.
		"docker-compose.yaml": {
			kind:    kindCompose,
			lines:   []string{"x: ${compose_only}\n"},
			comment: []bool{false},
		},
	}}

	m.unsetSettings()

	item, found := m.checklist.items[UnsetSettingsItem]

	if !found {
		t.Fatal("no item")
	}

	if want := []string{"typo_setting", "CI_BUILD"}; !reflect.DeepEqual(item.Settings, want) {
		t.Errorf("settings %v, want %v", item.Settings, want)
	}

	if len(item.Uses) != 2 || item.Uses[0].Line != 1 || item.Uses[1].Line != 8 {
		t.Errorf("uses %+v", item.Uses)
	}

	// Nothing to list: no item.
	m = newTestMigrator()
	m.rendered = map[string]bool{"scripts/helm.yaml": true}
	m.usage = &projectUsage{files: map[string]*scannedFile{
		"scripts/helm.yaml": {
			kind:    kindValues,
			lines:   []string{"b: ${TAITO_ENV}\n"},
			comment: []bool{false},
		},
	}}
	m.unsetSettings()

	if len(m.checklist.items) != 0 {
		t.Errorf("items %v", m.checklist.items)
	}
}

func TestUnsetSettingsSettle(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, ConfigName)
	item := ChecklistItem{
		ID:       UnsetSettingsItem,
		Kind:     ItemDecide,
		Settings: []string{"typo_setting"},
	}

	for text, settled := range map[string]bool{
		"version: 1\nname: shop\nenvironments:\n  dev: {}\n":                                   false,
		"version: 1\nname: shop\nvariables:\n  typo_setting: \"\"\nenvironments:\n  dev: {}\n": true,
		"version: 1\nname: shop\nvariables:\n  typo_setting: \"\"\nenvironments:\n  dev: {}\n" +
			"  local:\n    variables:\n      typo_setting: null\n": false,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}

		file, err := LoadFile(path)

		if err != nil {
			t.Fatal(err)
		}

		if got := Settled(file, item); got != settled {
			t.Errorf("%q: settled %v, want %v", text, got, settled)
		}
	}
}
