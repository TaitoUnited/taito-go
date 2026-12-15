package project

import (
	"strings"
	"testing"
)

// Settings that validate must not be able to select another server, hide a
// destroy, show a credential or replace what Taito tells a task.
func TestValidationRefusesUnsafeSettings(t *testing.T) {
	for name, test := range map[string]struct{ config, want string }{
		"connection string as database name": {
			"version: 1\ndatabases:\n  app: {dialect: postgres, host: localhost, name: 'host=prod.example dbname=shop'}\n",
			"not a connection string",
		},
		"URI as database name": {
			"version: 1\ndatabases:\n  app: {dialect: postgres, host: localhost, name: 'postgresql://prod.example/shop'}\n",
			"not a connection string",
		},
		"destroy among apply options": {
			"version: 1\ndeployments:\n  terraform:\n    app: {directory: infra, applyOptions: [-destroy, -auto-approve]}\n",
			"action: destroy",
		},
		"credential in the backend": {
			"version: 1\ndeployments:\n  terraform:\n    app: {directory: infra, backend: {bucket: b, password: hunter2}}\n",
			"backend.password is a credential",
		},
		"secret ref that replaces TAITO_ENV": {
			"version: 1\nsecrets:\n  s: {file: {path: s}}\ntasks:\n  t: {command: [true], secretRefs: {TAITO_ENV: s}}\n",
			"reserved",
		},
		"secret variable that replaces a database setting": {
			"version: 1\ntasks:\n  t: {command: [true], secretEnv: [TAITO_DATABASE_URL]}\n",
			"reserved",
		},
		"key twice in an environment": {
			"version: 1\ndatabases:\n  app: {dialect: postgres, host: base, name: demo}\n" +
				"environments:\n  dev:\n    databases:\n      app:\n        host: dev.example\n        host: prod.example\n",
			`mapping key "host" already defined at line 8`,
		},
		"alias that contains itself": {
			"version: 1\nvariables: &loop\n  NAME: value\n  SELF: *loop\n",
			"contains itself",
		},
	} {
		file, err := parseConfig([]byte(test.config))

		if err == nil {
			_, err = file.Resolve("")
		}

		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: err = %v; want %q", name, err, test.want)
		}
	}

	// The same settings without the problem are valid.
	valid := "version: 1\ndatabases:\n  app: {dialect: postgres, host: localhost, name: shop}\n" +
		"deployments:\n  terraform:\n    app: {directory: infra, applyOptions: [-auto-approve], backend: {bucket: b, prefix: p}}\n"

	if _, err := parseConfig([]byte(valid)); err != nil {
		t.Errorf("valid settings: %v", err)
	}
}

func TestMaskCredentials(t *testing.T) {
	for line, want := range map[string]string{
		"DATABASE_URL: postgres://app:hunter2@db:5432/shop": "DATABASE_URL: postgres://app:[secret]@db:5432/shop",
		`export API_TOKEN="abc123" taito_zone=x`:            `export API_TOKEN=[secret] taito_zone=x`,
		"db_password: s3cret":                               "db_password: [secret]",
		"mysql --password=s3cret -h $taito_host":            "mysql --password=[secret] -h $taito_host",
		"DB_PASSWORD=${db_database_password}":               "DB_PASSWORD=${db_database_password}",
		"image: ${taito_container_registry}/server":         "image: ${taito_container_registry}/server",
		"url: https://example.com/path":                     "url: https://example.com/path",
		// A setting that describes a credential is none.
		"token_expiry: 3600":                "token_expiry: 3600",
		"AWS_ACCESS_KEY_ID=AKIAEXAMPLE":     "AWS_ACCESS_KEY_ID=AKIAEXAMPLE",
		"db_password_file: /run/secrets/db": "db_password_file: /run/secrets/db",
		"AWS_SECRET_ACCESS_KEY=abcd/efgh":   "AWS_SECRET_ACCESS_KEY=[secret]",
		`"client_secret": "abc", "ttl": 5`:  `"client_secret": [secret], "ttl": 5`,
		// A dollar sign inside a value does not make it a reference.
		`DB_PASSWORD="dummy$example!"`:               `DB_PASSWORD=[secret]`,
		"db_password: pa$$word":                      "db_password: [secret]",
		`db_mgr_secret="${taito_project}-db.passwd"`: `db_mgr_secret="${taito_project}-db.passwd"`,
		"API_TOKEN=$(cat token)":                     "API_TOKEN=$(cat token)",
	} {
		if got := MaskCredentials(line); got != want {
			t.Errorf("MaskCredentials(%q) = %q; want %q", line, got, want)
		}
	}
}

// Two AWS secrets are one only when the service, the region, the profile
// and the name agree.
func TestSecretStoreTellsAWSServicesApart(t *testing.T) {
	manager := SecretStore(Secret{AWS: &AWSSecret{Region: "eu-north-1", Name: "app/key"}})
	parameter := SecretStore(
		Secret{AWS: &AWSSecret{Region: "eu-north-1", Name: "app/key", ParameterStore: true}},
	)
	profile := SecretStore(
		Secret{AWS: &AWSSecret{Region: "eu-north-1", Name: "app/key", Profile: "other"}},
	)

	if manager == parameter || manager == profile || parameter == profile {
		t.Errorf("stores: %q, %q, %q", manager, parameter, profile)
	}
}

// A backend setting is a credential by its whole name: one that names
// where a key or a credential is, is accepted.
func TestBackendCredentialNames(t *testing.T) {
	for setting, credential := range map[string]bool{
		"password": true, "access_key": true, "secret_key": true, "sas_token": true,
		"client_secret": true, "credentials": true, "encryption_key": true, "conn_str": true,
		"token": true, "client_certificate_password": true,
		"kms_encryption_key": false, "kms_key_id": false, "secret_suffix": false,
		"shared_credentials_file": false, "oidc_token_file_path": false, "bucket": false,
		"dynamodb_table": false, "client_certificate_path": false,
	} {
		if got := backendCredential.MatchString(setting); got != credential {
			t.Errorf("backend.%s is a credential: %v; want %v", setting, got, credential)
		}
	}

	file, err := parseConfig([]byte(
		"version: 1\ndeployments:\n  terraform:\n    app:\n      directory: infra\n" +
			"      backend: {bucket: b, kms_encryption_key: projects/p/locations/l/keyRings/r/cryptoKeys/k}\n",
	))

	if err == nil {
		_, err = file.Resolve("")
	}

	if err != nil {
		t.Errorf("a key identifier in the backend: %v", err)
	}
}
