package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// suggestProject is a local configuration whose Compose file repeats a
// file secret and the port of a database, with the given files.
func suggestProject(t *testing.T, files map[string]string) project.Effective {
	t.Helper()

	config := variablesProject(t, files)
	config.Environment = project.LocalEnvironment
	config.Secrets = map[string]project.Secret{
		"db-password": {File: &project.FileSecret{Path: "secrets/local/db-password"}},
	}
	config.Databases = map[string]project.Database{"main": {
		Dialect: "postgres", Host: "db", Name: "shop",
		Proxy: &project.DatabaseProxy{Local: &project.LocalProxy{Port: 6000}},
	}}
	config.Compose = &project.Compose{}

	return config
}

const suggestComposeFile = `# The services of the project.
services:
  db:
    image: postgres
    ports:
      - "6000:5432" # the database
  server:
    image: app
    secrets:
      - db-password
      - other

secrets:
  db-password:
    file: ./secrets/local/db-password
  # Stays.
  other:
    file: ./other
`

// changed applies the suggestion for config and returns the files that
// it changes, by name.
func changed(t *testing.T, config project.Effective) map[string]string {
	t.Helper()

	suggestion, err := SuggestComposeServices(config)

	if err != nil {
		t.Fatal(err)
	}

	changes, err := suggestion.Changes(config)

	if err != nil {
		t.Fatal(err)
	}

	files := map[string]string{}

	for _, change := range changes {
		files[change.Name] = string(change.After)

		if before, err := os.ReadFile(
			change.Path,
		); err != nil ||
			string(before) != string(change.Before) {
			t.Errorf("%s: Changes wrote the file, or read another: %v", change.Name, err)
		}
	}

	return files
}

func TestComposeSuggestionChanges(t *testing.T) {
	config := suggestProject(t, map[string]string{
		"taito.yaml":   "version: 1\n\n# Compose.\ncompose:\n  projectName: shop # the name\n\nlinks: {}\n",
		"compose.yaml": suggestComposeFile,
	})

	files := changed(t, config)

	// The comments, the order and the empty lines stay.
	if want := `version: 1

# Compose.
compose:
  projectName: shop # the name
  services:
    db:
      database: main
    server:
      secretFiles:
        db-password: db-password

links: {}
`; files["taito.yaml"] != want {
		t.Errorf("taito.yaml:\n%s\nwant:\n%s", files["taito.yaml"], want)
	}

	// The list of ports is left empty and goes; the one of secrets keeps
	// its other entry.
	if want := `# The services of the project.
services:
  db:
    image: postgres
  server:
    image: app
    secrets:
      - other

secrets:
  # Stays.
  other:
    file: ./other
`; files["compose.yaml"] != want {
		t.Errorf("compose.yaml:\n%s\nwant:\n%s", files["compose.yaml"], want)
	}
}

func TestComposeSuggestionChangesPlaces(t *testing.T) {
	tests := map[string]struct {
		files map[string]string
		file  string
		want  string
	}{
		"an empty section": {
			files: map[string]string{"taito.yaml": "version: 1\ncompose: {}\n"},
			file:  "taito.yaml",
			want: "version: 1\ncompose:\n  services:\n    db:\n      database: main\n" +
				"    server:\n      secretFiles:\n        db-password: db-password\n",
		},
		"a section without a value and without a last line break": {
			files: map[string]string{"taito.yaml": "version: 1\ncompose:"},
			file:  "taito.yaml",
			want: "version: 1\ncompose:\n  services:\n    db:\n      database: main\n" +
				"    server:\n      secretFiles:\n        db-password: db-password\n",
		},
		"the section of local, as a migration writes it": {
			files: map[string]string{
				"taito.yaml": "version: 1\nenvironments:\n  local:\n    compose:\n      files:\n" +
					"        - compose.yaml\n  dev:\n    branch: dev\n",
			},
			file: "taito.yaml",
			want: "version: 1\nenvironments:\n  local:\n    compose:\n      files:\n" +
				"        - compose.yaml\n      services:\n        db:\n          database: main\n" +
				"        server:\n          secretFiles:\n            db-password: db-password\n" +
				"  dev:\n    branch: dev\n",
		},
		"a part": {
			files: map[string]string{
				"taito.yaml":          "version: 1\n",
				".taito/compose.yaml": "compose:\n  projectName: shop\n",
			},
			file: ".taito/compose.yaml",
			want: "compose:\n  projectName: shop\n  services:\n    db:\n      database: main\n" +
				"    server:\n      secretFiles:\n        db-password: db-password\n",
		},
		"the part of local": {
			files: map[string]string{
				"taito.yaml":                     "version: 1\n",
				".taito/environments/local.yaml": "compose:\n  projectName: shop\n",
			},
			file: ".taito/environments/local.yaml",
			want: "compose:\n  projectName: shop\n  services:\n    db:\n      database: main\n" +
				"    server:\n      secretFiles:\n        db-password: db-password\n",
		},
		"services that exist": {
			files: map[string]string{
				"taito.yaml": "version: 1\ncompose:\n  services:\n    server:\n      secretRefs:\n" +
					"        API_KEY: db-password\n    worker: {}\n",
			},
			file: "taito.yaml",
			want: "version: 1\ncompose:\n  services:\n    server:\n      secretRefs:\n" +
				"        API_KEY: db-password\n      secretFiles:\n        db-password: db-password\n" +
				"    worker: {}\n    db:\n      database: main\n",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			test.files["compose.yaml"] = suggestComposeFile
			config := suggestProject(t, test.files)

			// The services that the configuration has already.
			if strings.Contains(test.files["taito.yaml"], "API_KEY") {
				config.Compose.Services = map[string]project.ComposeService{
					"server": {SecretRefs: map[string]string{"API_KEY": "db-password"}},
					"worker": {},
				}
			}

			if got := changed(t, config)[test.file]; got != test.want {
				t.Errorf("%s:\n%s\nwant:\n%s", test.file, got, test.want)
			}
		})
	}
}

func TestComposeSuggestionChangesRefusesWhatItCannotEdit(t *testing.T) {
	tests := map[string]struct{ taito, compose, want string }{
		"a list on one line with an entry that stays": {
			"version: 1\ncompose: {}\n",
			strings.Replace(
				suggestComposeFile,
				"    secrets:\n      - db-password\n      - other\n",
				"    secrets: [db-password, other]\n",
				1,
			),
			"compose.yaml:9 the secret db-password of the service server",
		},
		"a section on one line": {
			"version: 1\ncompose: {projectName: shop}\n", suggestComposeFile,
			"taito.yaml: compose is written on one line",
		},
		"a section with a comment after it": {
			"version: 1\ncompose: {} # empty\n", suggestComposeFile,
			"taito.yaml: compose is written in a way that cannot be extended line by line",
		},
		"no section": {
			"version: 1\n", suggestComposeFile,
			"found no compose section of local",
		},
		"another value": {
			"version: 1\ncompose:\n  services:\n    db:\n      database: other\n",
			suggestComposeFile,
			`taito.yaml: compose.services.db.database is "other", and the suggestion has main`,
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			config := suggestProject(t, map[string]string{
				"taito.yaml": test.taito, "compose.yaml": test.compose,
			})

			suggestion, err := SuggestComposeServices(config)

			if err != nil {
				t.Fatal(err)
			}

			if _, err := suggestion.Changes(
				config,
			); err == nil ||
				!strings.Contains(err.Error(), test.want) {
				t.Errorf("error %v, want %q", err, test.want)
			}
		})
	}
}

func TestComposeSuggestionChangesRemovesAListOnOneLine(t *testing.T) {
	compose := "services:\n  db:\n    image: postgres\n    ports: ['6000:5432']\n" +
		"  server:\n    image: app\n    secrets: [db-password]\n" +
		"secrets:\n  db-password: {file: secrets/local/db-password}\n"
	config := suggestProject(t, map[string]string{
		"taito.yaml": "version: 1\ncompose: {}\n", "compose.yaml": compose,
	})

	if got, want := changed(t, config)["compose.yaml"],
		"services:\n  db:\n    image: postgres\n  server:\n    image: app\n"; got != want {
		t.Errorf("compose.yaml:\n%s\nwant:\n%s", got, want)
	}

	if _, err := os.Stat(filepath.Join(config.Directory, "compose.yaml")); err != nil {
		t.Fatal(err)
	}
}

// suggested returns the suggestion for the files, and the Compose files
// as its changes leave them, or the error of the changes.
func suggested(
	t *testing.T,
	files map[string]string,
) (ComposeSuggestion, map[string]string, error) {
	t.Helper()

	if files["taito.yaml"] == "" {
		files["taito.yaml"] = "version: 1\ncompose: {}\n"
	}

	config := suggestProject(t, files)
	suggestion, err := SuggestComposeServices(config)

	if err != nil {
		t.Fatal(err)
	}

	changes, err := suggestion.Changes(config)
	after := map[string]string{}

	for _, change := range changes {
		after[change.Name] = string(change.After)
	}

	return suggestion, after, err
}

// The usual layout: one file defines the database, and the override
// publishes its port.
func TestComposeSuggestionReadsTheFilesTogether(t *testing.T) {
	_, files, err := suggested(t, map[string]string{
		"compose.yaml": "services:\n  db:\n    image: postgres\n  server:\n    image: app\n" +
			"secrets:\n  db-password:\n    file: ./secrets/local/db-password\n",
		"compose.override.yml": "services:\n  db:\n    ports:\n      - \"6000:5432\"\n" +
			"  server:\n    secrets:\n      - db-password\n",
	})

	if err != nil {
		t.Fatal(err)
	}

	if want := "services:\n  db:\n    image: postgres\n  server:\n    image: app\n"; files["compose.yaml"] != want {
		t.Errorf("compose.yaml:\n%s", files["compose.yaml"])
	}

	if want := "services:\n  db:\n  server:\n"; files["compose.override.yml"] != want {
		t.Errorf("compose.override.yml:\n%s", files["compose.override.yml"])
	}
}

// A secret that an image is built with keeps its top-level definition.
func TestComposeSuggestionKeepsABuildSecret(t *testing.T) {
	suggestion, files, err := suggested(t, map[string]string{
		"compose.yaml": "services:\n  server:\n    build:\n      context: .\n      secrets:\n" +
			"        - db-password\n    secrets:\n      - db-password\n" +
			"secrets:\n  db-password:\n    file: ./secrets/local/db-password\n",
	})

	if err != nil {
		t.Fatal(err)
	}

	if len(suggestion.Services) != 0 || len(files) != 0 {
		t.Errorf("suggested %v, changed %v", suggestion.Services, files)
	}
}

// The line of a service that is written on one line holds its image too.
func TestComposeSuggestionLeavesAServiceOnOneLine(t *testing.T) {
	_, _, err := suggested(t, map[string]string{
		"compose.yaml": "services:\n  server: {image: app, secrets: [db-password]}\n" +
			"secrets:\n  db-password:\n    file: ./secrets/local/db-password\n",
	})

	if err == nil || !strings.Contains(err.Error(), "compose.yaml:2 the secret db-password") {
		t.Errorf("error %v", err)
	}
}

func TestComposeSuggestionReadsEveryDocument(t *testing.T) {
	_, files, err := suggested(t, map[string]string{
		"compose.yaml": "services:\n  server:\n    image: app\n---\nservices:\n  server:\n" +
			"    secrets:\n      - db-password\nsecrets:\n  db-password:\n" +
			"    file: ./secrets/local/db-password\n",
	})

	if err != nil {
		t.Fatal(err)
	}

	if want := "services:\n  server:\n    image: app\n---\nservices:\n  server:\n"; files["compose.yaml"] != want {
		t.Errorf("compose.yaml:\n%s", files["compose.yaml"])
	}
}

func TestComposeSuggestionReadsAPortWithVariables(t *testing.T) {
	_, files, err := suggested(t, map[string]string{
		"compose.yaml": "services:\n  db:\n    image: postgres\n    ports:\n" +
			"      - \"127.0.0.1:${DB_PORT:-6000}:5432\"\n",
	})

	if err != nil {
		t.Fatal(err)
	}

	if want := "services:\n  db:\n    image: postgres\n"; files["compose.yaml"] != want {
		t.Errorf("compose.yaml:\n%s", files["compose.yaml"])
	}
}
