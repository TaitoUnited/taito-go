package project

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMigrateCompose(t *testing.T) {
	directory := t.TempDir()
	m := migrator{directory: directory, notes: map[[3]string]map[string]bool{}}
	variables := map[string]string{
		"taito_project":    "orders",
		"taito_plugins":    "docker-compose:local docker",
		"taito_containers": "server admin orders-worker",
	}
	review := func(subject string) string {
		for key := range m.notes {
			if key[0] == NoteReview && key[1] == subject {
				return key[2]
			}
		}

		return ""
	}

	// Without the file of the plugin there is nothing to derive.
	if compose := m.compose(
		variables,
	); compose != nil ||
		!strings.Contains(review("compose"), "missing or has no services") {
		t.Errorf("without a file: %v, %v", compose, m.notes)
	}

	if err := os.WriteFile(
		filepath.Join(directory, legacyComposeFile),
		[]byte("services:\n  orders-server: {}\n  orders-worker: {}\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	compose := m.compose(variables)
	want := section{
		"files":   []any{legacyComposeFile},
		"targets": map[string]any{"server": "orders-server"},
	}

	if !reflect.DeepEqual(compose, want) ||
		!strings.Contains(
			review("compose.targets"),
			"taito_containers lists admin, whose services",
		) {
		t.Errorf("compose %v, notes %v", compose, m.notes)
	}

	// The plugin of another environment, and a copy of the file without
	// the local services, are not converted.
	for name, value := range map[string]string{"taito_plugins": "docker-compose:dev", "docker_compose_local_services": "server:8080"} {
		changed := map[string]string{name: value}

		for key, setting := range variables {
			if _, found := changed[key]; !found {
				changed[key] = setting
			}
		}

		if compose := m.compose(changed); compose != nil {
			t.Errorf("%s: %v", name, compose)
		}
	}
}
