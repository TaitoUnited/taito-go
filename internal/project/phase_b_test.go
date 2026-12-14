package project

import (
	"strings"
	"testing"
)

func TestTaskComposeSecretFilesAndMigrateValidation(t *testing.T) {
	valid := `version: 1
secrets:
  key: {file: {path: secrets/key}}
  users: {file: {path: secrets/users}, generate: {type: htpasswd}}
  tls: {file: {path: secrets/tls}, generate: {type: csrkey, domain: example.com, subject: {country: FI}}}
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    name: app
    create: true
    initFile: database/init.sql
    migrate: {deploy: db-migrate, status: db-migrate}
tasks:
  db-migrate:
    compose: {service: server}
    secretFiles: {key.json: key}
  in-app:
    compose: {service: server, exec: true, files: [compose.test.yaml], projectName: app-test}
    command: [npm, test]
`
	file, err := parseConfig([]byte(valid))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatalf("valid: %v", err)
	}

	local, err := file.Resolve(LocalEnvironment)
	db := local.Databases["app"]

	if err != nil || !db.Created() || db.Migrate["deploy"] != "db-migrate" ||
		local.Tasks["db-migrate"].Compose.Service != "server" ||
		!local.Secrets["users"].Generate.Htpasswd() || local.Secrets["tls"].Generate.Random() {
		t.Fatalf("resolved: %+v %v", db, err)
	}

	for change, want := range map[string]string{
		"migrate: {deploy: db-migrate, status: db-migrate}|migrate: {deploy: missing}": "missing",
		"migrate: {deploy: db-migrate, status: db-migrate}|migrate: {up: db-migrate}":  "migrate",
		"initFile: database/init.sql|initFile: /etc/init.sql":                          "initFile",
		"initFile: database/init.sql|initFile: ../init.sql":                            "initFile",
		"compose: {service: server}|compose: {service: server}\n    image: node:24":    "image and compose",
		"compose: {service: server}|compose: {service: ''}":                            "compose.service",
		"compose: {service: server}|compose: {service: server, exec: true}":            "exec",
		"secretFiles: {key.json: key}|secretFiles: {key.json: nope}":                   "nope",
		"secretFiles: {key.json: key}|secretFiles: {../key.json: key}":                 "secretFiles",
		"generate: {type: htpasswd}|generate: {type: htpasswd, length: 12}":            "length",
		"generate: {type: htpasswd}|generate: {type: template}":                        "type",
		"subject: {country: FI}|subject: {planet: Earth}":                              "subject",
		"generate: {type: htpasswd}|generate: {type: htpasswd, domain: example.com}":   "domain",
	} {
		old, replacement, _ := strings.Cut(change, "|")

		if !strings.Contains(valid, old) {
			t.Fatalf("the fixture lacks %q", old)
		}

		file, err := parseConfig([]byte(strings.Replace(valid, old, replacement, 1)))

		if err == nil {
			err = file.Validate()
		}

		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want one with %q", replacement, err, want)
		}
	}
}
