package project

import (
	"os"
	"path/filepath"
	"testing"
)

// An environment that takes the settings of another with a YAML merge key
// gets them over the base settings, key by key, and its own keys win.
func TestMergeKeysOfEnvironments(t *testing.T) {
	directory := t.TempDir()
	config := `version: 1
name: shop
databases:
  main: {dialect: postgres, host: db, name: shop, port: 5432}
environments:
  dev: &dev
    databases:
      main: {port: 6000, user: dev}
  stag:
    <<: *dev
  prod:
    <<: [*dev]
    databases:
      main: {port: 7000}
`

	path := filepath.Join(directory, ConfigName)

	if err := os.WriteFile(path, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := LoadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	for environment, want := range map[string]struct {
		port int
		user string
	}{
		"dev": {6000, "dev"}, "stag": {6000, "dev"}, "prod": {7000, ""},
	} {
		resolved, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(environment, err)
		}

		db := resolved.Databases["main"]

		if db.Port != want.port || db.User != want.user || db.Host != "db" {
			t.Errorf("%s: port %d, user %q, host %q", environment, db.Port, db.User, db.Host)
		}
	}
}
