package project

import (
	"context"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"
)

func TestSecretValue(t *testing.T) {
	for value, want := range map[string]bool{
		"":                           false,
		"orders-dev-db-app.password": false,
		"projects/acme/notificationChannels/1234567890123456789": false,
		"TAITO_RESOURCE_NAMESPACE_PREFIX_SHA1SUM":                false,
		"0123456789abcdef0123456789abcdef01234567":               false,
		"https://orders.example.com/api":                         false,
		"-----BEGIN RSA PRIVATE KEY-----\nMIIE\n":                true,
		"AKIAABCDEFGHIJKLMNOP":                                   true,
		"ghp_abcdefghijklmnopqrstuvwxyz0123456789":               true,
		"https://hooks.slack.com/services/T000/B000/XXXX":        true,
		"postgres://admin:hunter2@db.example.com/orders":         true,
		"Zx8kQ2mN4pR7sT1vW3yA5bC6dE9fG0hJ2kL4":                   true,
	} {
		if got := secretValue(value); got != want {
			t.Errorf("secretValue(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestDifference(t *testing.T) {
	for _, test := range []struct {
		name           string
		document, base map[string]any
		want           map[string]any
	}{
		{"same", map[string]any{"a": "1"}, map[string]any{"a": "1"}, map[string]any{}},
		{"changed and added", map[string]any{"a": "2", "b": "3"}, map[string]any{"a": "1"}, map[string]any{"a": "2", "b": "3"}},
		{"removed", map[string]any{}, map[string]any{"a": "1"}, map[string]any{"a": nil}},
		{"nested", map[string]any{"legacy": map[string]any{"variables": map[string]any{"a": "1", "b": "2"}}},
			map[string]any{"legacy": map[string]any{"variables": map[string]any{"a": "1", "b": "1"}}},
			map[string]any{"legacy": map[string]any{"variables": map[string]any{"b": "2"}}}},
		{"sections are replaced whole", map[string]any{"cloudRun": section{"project": "p", "region": "b"}},
			map[string]any{"cloudRun": section{"project": "p", "region": "a"}},
			map[string]any{"cloudRun": section{"project": "p", "region": "b"}}},
		// The loader deep-merges an override, so the keys of the base section
		// that the environment lacks are removed with null.
		{"sections remove what they lack", map[string]any{"cloudRun": section{"project": "p", "targets": map[string]any{"c": "s"}}},
			map[string]any{"cloudRun": section{"project": "p", "region": "a", "targets": map[string]any{"a": "s", "b": "t"}}},
			map[string]any{"cloudRun": section{"project": "p", "region": nil, "targets": map[string]any{"a": nil, "b": nil, "c": "s"}}}},
		{"lists are replaced whole", map[string]any{"plugins": []any{"a", "b"}}, map[string]any{"plugins": []any{"a"}},
			map[string]any{"plugins": []any{"a", "b"}}},
	} {
		if got := difference(test.document, test.base); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: difference = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestDatabaseSection(t *testing.T) {
	complete := map[string]string{
		"db_main_type":             "pg",
		"db_main_host":             "127.0.0.1",
		"db_main_port":             "5001",
		"db_main_name":             "orders_dev",
		"db_main_default_username": "orders_dev",
	}

	with := func(name, value string) map[string]string {
		variables := maps.Clone(complete)
		variables[name] = value

		return variables
	}

	main := Database{
		Dialect: "postgres",
		Host:    "127.0.0.1",
		Port:    5001,
		Name:    "orders_dev",
		Roles:   DatabaseRoles{Default: DatabaseRole{User: "orders_dev"}},
	}
	proxied := main
	proxied.Proxy = &DatabaseProxy{Local: &LocalProxy{Port: 6000}}
	mysql := main
	mysql.Dialect = "mysql"
	user := main
	user.User, user.Roles = "orders_dev", DatabaseRoles{}
	enabled, disabled := true, false
	legacy := main
	legacy.Instance, legacy.RealPort, legacy.MasterPasswordHint = "common", 5432, "${hint}"
	legacy.Roles.App = DatabaseRole{
		User:   "orders_dev_app",
		Secret: "orders-dev-db-app.password",
		Suffix: "_app",
	}
	legacy.SSL = DatabaseSSL{Enabled: &disabled, Proxy: &enabled}
	settings := maps.Clone(complete)
	maps.Copy(
		settings,
		map[string]string{
			"db_main_instance":             "common",
			"db_main_real_port":            "5432",
			"db_main_master_password_hint": "${hint}",
			"db_main_app_username":         "orders_dev_app",
			"db_main_app_secret":           "orders-dev-db-app.password",
			"db_main_app_user_suffix":      "_app",
			"db_main_ssl_enabled":          "false",
			"db_main_proxy_ssl_enabled":    "true",
			"db_main_create":               "yes",
			"db_main_username_suffix":      "",
		},
	)

	for _, test := range []struct {
		name      string
		variables map[string]string
		want      Database
		problem   string
	}{
		{"complete", complete, main, ""},
		{"local proxy", with("db_main_external_port", "6000"), proxied, ""},
		{"mysql", with("db_main_type", "mysql"), mysql, ""},
		{"same user", with("db_main_username", "orders_dev"), user, ""},
		{"legacy plugin settings", settings, legacy, ""},
		{"unknown type", with("db_main_type", "mongo"), Database{}, "is not pg or mysql"},
		{"no host", with("db_main_host", ""), Database{}, "are required"},
		{"bad port", with("db_main_port", "x"), Database{}, "TCP ports"},
		{"bad real port", with("db_main_real_port", "70000"), Database{}, "TCP ports"},
	} {
		got, problem := databaseSection("main", test.variables)

		if !reflect.DeepEqual(got, test.want) || !strings.Contains(problem, test.problem) ||
			(test.problem == "") != (problem == "") {
			t.Errorf("%s: got %+v, %q", test.name, got, problem)
		}
	}
}

// TestDatabasesExportTheSame keeps the databases in legacy.variables when
// the section would export settings that taito-config.sh does not set, and
// the settings that the section does not export in any case.
func TestDatabasesExportTheSame(t *testing.T) {
	variables := map[string]string{
		"taito_databases":          " main ",
		"db_main_type":             "pg",
		"db_main_host":             "127.0.0.1",
		"db_main_port":             "5001",
		"db_main_name":             "orders",
		"db_main_username":         "orders",
		"db_main_default_username": "orders",
		"db_main_real_host":        "10.0.0.3",
		"db_main_username_suffix":  "",
		"db_main_create":           "yes",
	}

	for _, test := range []struct {
		name   string
		change func(map[string]string)
		mapped bool
	}{
		{"complete", func(map[string]string) {}, true},
		{"username unset", func(settings map[string]string) { delete(settings, "db_main_username") }, true},
		{"other default user", func(settings map[string]string) { settings["db_main_default_username"] = "app" }, true},
		{"default user unset", func(settings map[string]string) { delete(settings, "db_main_default_username") }, false},
		{"port unset", func(settings map[string]string) { delete(settings, "db_main_port") }, false},
	} {
		m := migrator{notes: map[[3]string]map[string]bool{}}
		settings := maps.Clone(variables)
		test.change(settings)

		databases := m.databases("dev", settings, settings, nil, secretMapping{})
		_, left := settings["db_main_name"]
		_, suffix := settings["db_main_username_suffix"]

		if (databases != nil) != test.mapped || left == test.mapped ||
			(settings["db_main_real_host"] == "") != test.mapped ||
			!suffix ||
			settings["db_main_create"] != "yes" {
			t.Errorf("%s: databases %v, left %v, notes %v", test.name, databases, settings, m.notes)
		}
	}
}

func TestCleanLegacySettings(t *testing.T) {
	m := migrator{
		directory: "/work/orders",
		home:      "/home/me",
		notes:     map[[3]string]map[string]bool{},
	}
	kept := m.clean("dev", LegacyRun{Variables: map[string]string{
		"taito_project":      "orders",
		"taito_zone":         "acme",
		"taito_host_uname":   "Darwin",
		"taito_db_password":  "secret1234",
		"slack_webhook_url":  "https://hooks.slack.com/services/T000/B000/XXXX",
		"bucket":             "assets",
		"SECONDS":            "3",
		"taito_state_path":   "/work/orders/state/dev",
		"taito_project_root": "/work/orders",
		"docker_volume":      "/work/orders:/service",
		"gcloud_config":      "/home/me/.config/gcloud",
	}})
	want := map[string]string{
		"taito_project":      "orders",
		"taito_zone":         "acme",
		"taito_state_path":   "state/dev",
		"taito_project_root": ".",
	}

	if !reflect.DeepEqual(kept, want) {
		t.Fatalf("kept %v, want %v", kept, want)
	}

	dropped := map[string]bool{}

	for key := range m.notes {
		if key[0] == NoteDropped {
			dropped[key[1]] = true
		}
	}

	for _, name := range []string{"taito_host_uname", "taito_db_password", "slack_webhook_url", "bucket", "docker_volume", "gcloud_config"} {
		if !dropped[name] {
			t.Errorf("%s was not reported as dropped: %v", name, m.notes)
		}
	}
}

func TestConvertLegacy(t *testing.T) {
	root := t.TempDir()
	runs := map[string]LegacyRun{}

	for _, environment := range []string{"dev", "prod", "local"} {
		runs[environment] = LegacyRun{Variables: map[string]string{
			"taito_project":          "orders",
			"taito_plugins":          "gcp-run docker",
			"taito_zone":             "acme-" + environment,
			"taito_provider_region":  "europe-west1",
			"gcp_run_service_server": "orders-" + environment + "-server",
			"link_urls":              "* app=https://" + environment + ".example.com",
		}}
	}

	runs["local"].Variables["taito_plugins"] = "docker-compose"
	runs["local"].Variables["taito_zone"] = ""

	migration, _, err := convertWithPatterns(
		migrator{directory: root, listed: []string{"dev", "prod"}},
		runs,
	)

	if err != nil || migration.Problem != nil {
		t.Fatalf("convert: %v, %v\n%s", err, migration.Problem, migration.YAML)
	}

	if err := os.WriteFile(filepath.Join(root, ConfigName), migration.YAML, 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := LoadFile(filepath.Join(root, ConfigName))

	if err != nil {
		t.Fatal(err)
	}

	for environment, want := range map[string]*CloudRun{
		"dev":   {Project: "acme-dev", Region: "europe-west1", Targets: map[string]string{"server": "orders-dev-server"}},
		"prod":  {Project: "acme-prod", Region: "europe-west1", Targets: map[string]string{"server": "orders-prod-server"}},
		"local": nil,
		"":      nil,
	} {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		if !reflect.DeepEqual(config.CloudRun, want) {
			t.Errorf("%s: cloudRun %+v, want %+v", environment, config.CloudRun, want)
		}
	}

	for _, note := range migration.Notes {
		if note.Kind == NoteReview && strings.Contains(note.Message, "exports a different") {
			t.Errorf("unexpected note %+v", note)
		}
	}
}

func TestLocalTurnsOffRemoteSections(t *testing.T) {
	convert := func(runs map[string]LegacyRun, listed ...string) Migration {
		t.Helper()

		migration, _, err := convertWithPatterns(
			migrator{directory: t.TempDir(), listed: listed},
			runs,
		)

		if err != nil || migration.Problem != nil {
			t.Fatalf("convert: %v, %v\n%s", err, migration.Problem, migration.YAML)
		}

		return migration
	}
	run := func(plugins string) LegacyRun {
		return LegacyRun{
			Variables: map[string]string{"taito_project": "orders", "taito_plugins": plugins},
		}
	}
	nulls := func(data []byte) []string {
		var found []string

		for _, name := range remoteSections {
			if strings.Contains(
				string(data),
				"    "+name+": null # local does not use the base "+name,
			) {
				found = append(found, name)
			}
		}

		return found
	}

	// The base is dev's: local turns off all three.
	migration := convert(
		map[string]LegacyRun{"dev": run("terraform:-local"), "local": run("docker-compose")},
		"dev",
	)

	if found := nulls(migration.YAML); !slices.Equal(found, remoteSections) {
		t.Errorf("nulls %v:\n%s", found, migration.YAML)
	}

	// 1.x uses Kubernetes in local, so local keeps the base kubernetes and
	// the review says so.
	migration = convert(
		map[string]LegacyRun{"dev": run("kubectl helm"), "local": run("kubectl helm:local")},
		"dev",
	)

	if found := nulls(migration.YAML); !slices.Equal(found, []string{"cloudRun", "deployments"}) {
		t.Errorf("nulls %v:\n%s", found, migration.YAML)
	}

	if !slices.ContainsFunc(migration.Notes, func(note MigrationNote) bool {
		return note.Subject == "kubernetes" &&
			slices.Equal(note.Environments, []string{LocalEnvironment}) &&
			strings.Contains(note.Message, "does not set kubernetes to null") &&
			strings.Contains(note.Message, "the cluster of dev")
	}) {
		t.Errorf("no kubernetes note for local: %+v", migration.Notes)
	}

	// A qualifier that excludes local does not count.
	migration = convert(
		map[string]LegacyRun{"dev": run("kubectl"), "local": run("kubectl:-local")},
		"dev",
	)

	if found := nulls(migration.YAML); !slices.Equal(found, remoteSections) {
		t.Errorf("nulls %v:\n%s", found, migration.YAML)
	}

	// A project whose only environment is local has its own base.
	migration = convert(map[string]LegacyRun{"local": run("docker-compose")})

	if strings.Contains(string(migration.YAML), "null") {
		t.Errorf("local-only project:\n%s", migration.YAML)
	}
}

// TestMigrateLegacyProject evaluates the fixture project, which is modelled
// on full-stack-template, and checks that taito.yaml exports what the
// shell produced for each environment.
func TestMigrateLegacyProject(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}

	root := t.TempDir()

	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", "legacy-project"))); err != nil {
		t.Fatal(err)
	}

	// The Dockerfile of a container of taito_containers gets an images draft.
	if err := os.MkdirAll(filepath.Join(root, "server"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(root, "server", "Dockerfile.build"),
		[]byte("FROM scratch\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	evaluator := LegacyEvaluator{
		File:       filepath.Join(root, LegacyConfigName),
		Home:       t.TempDir(),
		UserConfig: true,
		Path:       os.Getenv("PATH"),
		Timeout:    time.Minute,
	}
	migration, err := MigrateLegacy(context.Background(), evaluator, MigrateOptions{Hybrid: true})

	if err != nil || migration.Problem != nil {
		t.Fatalf("migrate: %v, %v\n%s", err, migration.Problem, migration.YAML)
	}

	if !slices.Equal(migration.Environments, []string{"dev", "local", "prod"}) {
		t.Fatalf("environments %v", migration.Environments)
	}

	// default_organization and default_domain_suffix only feed the
	// configuration, taito_cdn_domain and db_database_username_suffix are
	// empty, and helm.yaml refers to default_alert_email and
	// kubernetes_replicas; plugins tell an empty taito_functions from unset.
	// docs/notes.md, old-draft.yaml (an earlier migration) and
	// taito.yaml.previous name some of them, but read none.
	dropped := map[string]bool{}
	reviews := map[string]string{}

	for _, note := range migration.Notes {
		switch note.Kind {
		case NoteDropped:
			for _, name := range note.Names {
				dropped[name] = true
			}
		case NoteKept:
			if !slices.Equal(note.Names, []string{"default_alert_email", "kubernetes_replicas"}) ||
				!strings.HasSuffix(note.Message, "scripts/helm.yaml") {
				t.Errorf("unexpected note %+v", note)
			}
		case NoteReview:
			reviews[note.Subject] = note.Message
		}
	}

	if !reflect.DeepEqual(
		dropped,
		map[string]bool{
			"default_organization":        true,
			"default_domain_suffix":       true,
			"taito_cdn_domain":            true,
			"db_database_username_suffix": true,
		},
	) {
		t.Errorf("dropped %v", dropped)
	}

	// The configuration sets up pr-* environments by name, which become a
	// pattern; see below.
	for subject, want := range map[string]string{
		"kubernetes": "kubernetes.context", "environments": "a command without --env runs in local", "taito_state_path": "relative",
		"taito_default_password": "applies to every environment, as in 1.x",
		"sections": "add images (docker plugin or docker-bake.hcl; drafted as comments at the end of taito.yaml), " +
			"deployments (terraform or helm plugin), kubernetes (see the kubernetes note) by hand",
	} {
		if !strings.Contains(reviews[subject], want) {
			t.Errorf("review note %s = %q, want %q", subject, reviews[subject], want)
		}
	}

	if !strings.Contains(
		string(migration.YAML),
		"\n# images:\n#   server:\n#     # 1.x built ./server with server/Dockerfile.build",
	) {
		t.Errorf("taito.yaml lacks the images draft:\n%s", migration.YAML)
	}

	// The Go commands accept local only; the compatibility runtime also
	// accepts zone (definedEnvironment in internal/bridge).
	if want := "(such as pr-* for pr-123), other than local; the 1.x commands also accept zone, which a zone project (taito_type zone) runs them in"; !strings.Contains(
		reviews["environments"],
		want,
	) {
		t.Errorf("review note environments = %q, want %q", reviews["environments"], want)
	}

	for subject, want := range map[string]string{
		"environments": "environments.local sets cloudRun, deployments and kubernetes to null",
		"sections":     "that local refuses, even with --env local, so that local never uses those of dev: give local its own under environments.local",
	} {
		if !strings.Contains(reviews[subject], want) {
			t.Errorf("review note %s = %q, want %q", subject, reviews[subject], want)
		}
	}

	for _, subject := range []string{"kubernetes", "environments", "taito_state_path", "taito_default_password", "sections"} {
		delete(reviews, subject)
	}

	// local turns off the remote sections of the base configuration, which
	// is that of dev; images and secrets stay.
	for _, name := range []string{"cloudRun", "deployments", "kubernetes"} {
		if line := "    " + name + ": null # local does not use the base " + name +
			"; replace null with local settings to run it locally\n"; !strings.Contains(string(migration.YAML), line) {
			t.Errorf("taito.yaml lacks %q:\n%s", line, migration.YAML)
		}
	}

	for _, line := range []string{"images: null", "secrets: null"} {
		if strings.Contains(string(migration.YAML), line) {
			t.Errorf("taito.yaml has %q:\n%s", line, migration.YAML)
		}
	}

	if len(reviews) > 0 {
		t.Errorf("unexpected review notes %v", reviews)
	}

	if !slices.Equal(migration.Patterns, []string{"pr-*"}) || len(migration.Lost) > 0 {
		t.Errorf("patterns %v, lost %v", migration.Patterns, migration.Lost)
	}

	if !slices.ContainsFunc(migration.Notes, func(note MigrationNote) bool {
		return note.Kind == NoteMapped && note.Subject == "environments.pr-*" &&
			strings.Contains(note.Message, "checked against pr-73")
	}) {
		t.Errorf("no note on the pr-* pattern: %+v", migration.Notes)
	}

	// local gets the Compose file and services of the docker-compose plugin.
	if want := "    compose:\n      files:\n        - docker-compose.yaml\n      targets:\n        database: orders-database\n" +
		"        server: orders-server\n"; !strings.Contains(
		string(migration.YAML),
		want,
	) {
		t.Errorf("taito.yaml lacks %q:\n%s", want, migration.YAML)
	}

	// The pattern writes the name as a variable, and taito_env as
	// legacy.environment.
	for _, line := range []string{"  pr-*:\n", "      environment: dev\n", "        taito_domain: orders-${env.name}.example.com\n"} {
		if !strings.Contains(string(migration.YAML), line) {
			t.Errorf("taito.yaml lacks %q:\n%s", line, migration.YAML)
		}
	}

	// The secrets of each environment follow one pattern, which
	// secretDefaults writes once: Google Secret Manager in the base, files
	// in local, and pr-* keeps the names of dev. Prod names its secrets
	// after itself, so the template of the base fits it.
	for _, want := range []string{
		"secretDefaults:\n  store: google\n  google:\n" +
			"    name: orders-${env.name}_orders-${env.name}-${secret.group}_${secret.property}\n" +
			"    project: acme-secrets\n",
		"secrets:\n  db-app.password:\n    generate:\n",
		"    secretDefaults:\n      store: file\n      file:\n" +
			"        path: secrets/local/orders-local-${secret.name}\n      google: null\n",
		"  pr-*:\n    secretDefaults:\n      google:\n        name: orders-dev_orders-dev-${secret.group}_${secret.property}\n",
	} {
		if !strings.Contains(string(migration.YAML), want) {
			t.Errorf("taito.yaml lacks %q:\n%s", want, migration.YAML)
		}
	}

	if strings.Contains(string(migration.YAML), "orders-prod_orders-prod") {
		t.Errorf("prod names its secrets:\n%s", migration.YAML)
	}

	// taito_default_password is a literal local default of the project
	// files, so it stays; other credentials do not.
	for _, leak := range []string{"taito_host_uname", "Darwin", "Linux", root} {
		if strings.Contains(string(migration.YAML), leak) {
			t.Errorf("taito.yaml contains %q:\n%s", leak, migration.YAML)
		}
	}

	// The word lists lose the line breaks and indentation of
	// taito-config.sh: taito_secrets has a secret a line, and the bucket of
	// " bucket " stands on its own.
	for _, line := range []string{"    taito_buckets: bucket\n", "    taito_secrets: |\n      orders-dev-db-app.password:random\n" +
		"      orders-dev-db-mgr.password:random\n      orders-dev-session.secret:random\n"} {
		if !strings.Contains(string(migration.YAML), line) {
			t.Errorf("taito.yaml lacks %q:\n%s", line, migration.YAML)
		}
	}

	if !strings.Contains(string(migration.YAML), "taito_default_password: secret1234") {
		t.Errorf("taito.yaml lacks taito_default_password:\n%s", migration.YAML)
	}

	if err := os.WriteFile(filepath.Join(root, ConfigName), migration.YAML, 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := LoadFile(filepath.Join(root, ConfigName))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	// A command without --env exports what 1.x exported for local, which
	// the loop below compares with the shell.
	exports := map[string]map[string]string{}

	for _, environment := range []string{"", LocalEnvironment} {
		config, err := file.Resolve(environment)

		if err == nil {
			exports[environment], err = config.BashVariables(file.Environments())
		}

		if err != nil || config.Environment != LocalEnvironment ||
			config.Databases["database"].Name != "orders_local" {
			t.Fatalf(
				"%q: environment %q, databases %+v, error %v",
				environment,
				config.Environment,
				config.Databases,
				err,
			)
		}
	}

	if !maps.Equal(exports[""], exports[LocalEnvironment]) {
		t.Errorf("without --env %v, local %v", exports[""], exports[LocalEnvironment])
	}

	for _, environment := range migration.Environments {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		exported, err := config.BashVariables(file.Environments())

		if err != nil {
			t.Fatal(err)
		}

		run, err := evaluator.Evaluate(context.Background(), environment)

		if err != nil {
			t.Fatal(err)
		}

		for name, value := range run.Variables {
			switch {
			case !LegacyVariable(name) || credentialSetting(name) || name == "taito_host_uname" || dropped[name]:
			case name == "taito_plugins" || name == "taito_databases":
				plugins := slices.DeleteFunc(
					strings.Fields(value),
					func(plugin string) bool { return plugin == "audit" },
				)

				if !slices.Equal(plugins, strings.Fields(exported[name])) {
					t.Errorf("%s: %s = %q, shell %q", environment, name, exported[name], value)
				}
			case name == "link_urls":
				if !sameLinkURLs(exported[name], value) {
					t.Errorf("%s: %s = %q, shell %q", environment, name, exported[name], value)
				}
			case isWordList(name):
				// The migration writes word lists tidily: the runtime and the
				// handlers split them into the same words.
				if _, found := exported[name]; !found ||
					!slices.Equal(strings.Fields(exported[name]), strings.Fields(value)) {
					t.Errorf("%s: %s = %q, shell %q", environment, name, exported[name], value)
				}
			case name == "taito_state_path":
				if exported[name] != "state/"+environment {
					t.Errorf("%s: %s = %q", environment, name, exported[name])
				}
			case exported[name] != value:
				t.Errorf("%s: %s = %q, shell %q", environment, name, exported[name], value)
			}
		}

		if functions, found := exported["taito_functions"]; !found || functions != "" ||
			exported["default_alert_email"] != "ops@example.com" ||
			exported["taito_environments"] != "dev prod" {
			t.Errorf("%s: exported %v", environment, exported)
		}

		db := config.Databases["database"]

		if db.Name != "orders_"+environment || db.User != "" ||
			db.Roles.App.User != db.Name+"_app" ||
			db.SSL.Enabled == nil ||
			*db.SSL.Enabled != (environment == "prod") ||
			db.MasterPasswordHint != "${default_postgres_master_password_hint}" ||
			len(config.Plugins) != 1 ||
			config.Plugins[0].Name != "audit" {
			t.Errorf(
				"%s: databases %+v, plugins %+v",
				environment,
				config.Databases,
				config.Plugins,
			)
		}

		// The descriptions lose the (:ENV) placeholder; envSuffix keeps the
		// marker of the name.
		if len(config.Links) != 4+boolInt(environment == "prod") ||
			config.Links["admin"].Label != "administration" ||
			config.Links["logs"].EnvSuffix != "required" ||
			config.Links["git"].EnvSuffix != "" ||
			config.Links["app"].Description != "Application" ||
			config.Links["app"].EnvSuffix != "optional" {
			t.Errorf("%s: links %+v", environment, config.Links)
		}

		// local keeps its secrets in the files of 1.x, the others in Google
		// Secret Manager, named as the gcp-secrets plugin names them; the
		// database commands read the password of the manager, whom they
		// connect as, from its secret.
		session := config.Secrets["session.secret"]

		switch {
		case environment == LocalEnvironment:
			if session.File == nil ||
				session.File.Path != "secrets/local/orders-local-session.secret" ||
				session.Google != nil {
				t.Errorf("%s: secret %+v", environment, session)
			}
		case session.Google == nil || *session.Google != (GoogleSecret{Project: "acme-secrets", Name: "orders-" + environment + "_orders-" + environment + "-session_secret"}):
			t.Errorf("%s: secret %+v", environment, session)
		}

		// The application, whose user exists, gets the password of its
		// secret to connect with, not one that Taito would give it.
		if len(config.Secrets) != 3 || db.PasswordSecret != "db-mgr.password" ||
			db.Roles.App.PasswordSecret != "" ||
			db.Roles.App.ConnectPasswordSecret != "db-app.password" {
			t.Errorf(
				"%s: secrets %v, passwordSecret %q, app %+v",
				environment,
				config.Secrets,
				db.PasswordSecret,
				db.Roles.App,
			)
		}

		if master, found := exported["db_database_master_username"]; !found ||
			master != map[bool]string{true: "", false: "postgres"}[environment == "prod"] {
			t.Errorf("%s: master user %q, %v", environment, master, found)
		}
	}

	checkPatternEnvironment(t, file, evaluator, dropped)
	checkRemoteSectionsAddedLater(t, root, migration.YAML)
}

// isWordList tells whether the migration may write a setting tidily.
func isWordList(name string) bool {
	_, found := wordLists[name]
	return found
}

// checkPatternEnvironment compares what taito.yaml exports for pr-123, a
// name that neither sample of the migration used, with what the shell
// produces for it.
func checkPatternEnvironment(
	t *testing.T,
	file File,
	evaluator LegacyEvaluator,
	dropped map[string]bool,
) {
	t.Helper()

	config, err := file.Resolve("pr-123")

	if err != nil || config.Pattern != "pr-*" {
		t.Fatalf("pr-123: %+v, %v", config, err)
	}

	exported, err := config.BashVariables(file.Environments())

	if err != nil {
		t.Fatal(err)
	}

	run, err := evaluator.Evaluate(context.Background(), "pr-123")

	if err != nil {
		t.Fatal(err)
	}

	if run.Variables["taito_env"] != "dev" || exported["taito_env"] != "dev" ||
		exported["taito_domain"] != "orders-pr-123.example.com" {
		t.Errorf("pr-123: shell taito_env %q, exported %v", run.Variables["taito_env"], exported)
	}

	for name, value := range run.Variables {
		switch {
		case !LegacyVariable(name) || credentialSetting(name) || name == "taito_host_uname" || dropped[name]:
		case name == "taito_plugins":
			plugins := slices.DeleteFunc(
				strings.Fields(value),
				func(plugin string) bool { return plugin == "audit" },
			)

			if !slices.Equal(plugins, strings.Fields(exported[name])) {
				t.Errorf("pr-123: %s = %q, shell %q", name, exported[name], value)
			}
		case name == "taito_databases":
			if !slices.Equal(strings.Fields(value), strings.Fields(exported[name])) {
				t.Errorf("pr-123: %s = %q, shell %q", name, exported[name], value)
			}
		case name == "link_urls":
			if !sameLinkURLs(exported[name], value) {
				t.Errorf("pr-123: %s = %q, shell %q", name, exported[name], value)
			}
		case isWordList(name):
			if _, found := exported[name]; !found ||
				!slices.Equal(strings.Fields(exported[name]), strings.Fields(value)) {
				t.Errorf("pr-123: %s = %q, shell %q", name, exported[name], value)
			}
		case name == "taito_state_path":
			if exported[name] != "state/dev" {
				t.Errorf("pr-123: %s = %q", name, exported[name])
			}
		case exported[name] != value:
			t.Errorf("pr-123: %s = %q, shell %q", name, exported[name], value)
		}
	}
}

// checkRemoteSectionsAddedLater adds the remote sections to the base
// configuration of a migrated taito.yaml, as phase 3 of the migration guide
// does, and checks that they reach the other environments but not local,
// whose nulls validate although the base did not define the sections.
func checkRemoteSectionsAddedLater(t *testing.T, root string, data []byte) {
	t.Helper()

	added := "cloudRun:\n  project: acme-dev\n  region: europe-west1\n" +
		"kubernetes:\n  context: made-up-context\n  namespace: orders-dev\n" +
		"deployments:\n  helm:\n    app: {name: orders, chart: charts/app}\n  workflows:\n    app:\n      - helm: app\n"
	text := strings.Replace(string(data), "\nenvironments:\n", "\n"+added+"environments:\n", 1)

	if err := os.WriteFile(filepath.Join(root, ConfigName), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := LoadFile(filepath.Join(root, ConfigName))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatalf("validate: %v\n%s", err, text)
	}

	for _, environment := range []string{"", LocalEnvironment, "dev", "prod"} {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		present := boolInt(config.Kubernetes != nil) + boolInt(config.CloudRun != nil) +
			boolInt(len(config.Deployments.Workflows) > 0)
		local := environment == "" || environment == LocalEnvironment

		if want := map[bool]int{true: 0, false: 3}[local]; present != want {
			t.Errorf(
				"%q: kubernetes %+v, cloudRun %+v, deployments %+v",
				environment,
				config.Kubernetes,
				config.CloudRun,
				config.Deployments,
			)
		}
	}
}

func TestParseDumps(t *testing.T) {
	dumps, sources, err := parseDumps(
		[]byte("a=1\x00\x00a=1\x00\x00a=2\x00b=x=y\x00\x00/p/b.sh\x00/p/a.sh\x00/p/b.sh\x00\x00"),
	)

	if err != nil || len(dumps) != 3 || dumps[2]["b"] != "x=y" || dumps[0]["a"] != "1" ||
		!slices.Equal(sources, []string{"/p/a.sh", "/p/b.sh"}) {
		t.Fatalf("dumps %v, %v, %v", dumps, sources, err)
	}

	if _, _, err := parseDumps([]byte("a=1\x00\x00a=1\x00\x00a=2\x00\x00")); err == nil {
		t.Fatal("an unfinished configuration was accepted")
	}
}

func boolInt(value bool) int {
	if value {
		return 1
	}

	return 0
}

// TestDefaultPassword keeps taito_default_password, a local default that
// Compose files read, only when a sourced file sets it to a literal.
func TestDefaultPassword(t *testing.T) {
	source := filepath.Join(t.TempDir(), "main.sh")

	if err := os.WriteFile(
		source,
		[]byte("taito_default_password=secret1234\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		name, value string
		kept        bool
	}{
		{"literal", "secret1234", true},
		{"computed", "secret5678", false},
		{"secret looking", "Zx8kQ2mN4pR7sT1vW3yA5bC6dE9fG0hJ2kL4", false},
	} {
		m := migrator{directory: "/work/orders", notes: map[[3]string]map[string]bool{}}
		kept := m.clean(
			"dev",
			LegacyRun{
				Variables: map[string]string{"taito_default_password": test.value},
				Sources:   []string{source},
			},
		)

		if _, found := kept["taito_default_password"]; found != test.kept {
			t.Errorf("%s: kept %v, notes %v", test.name, kept, m.notes)
		}

		// The note does not call it a local setting: legacy.variables
		// applies it to every environment, as 1.x does.
		for key := range m.notes {
			if test.kept &&
				(key[1] != "taito_default_password" || !strings.Contains(key[2], "applies to every environment") ||
					!strings.Contains(key[2], "must never be a real password")) {
				t.Errorf("%s: note %q", test.name, key)
			}
		}
	}
}

// TestLinkPlaceholders converts link_urls without the (:ENV) placeholders
// of the descriptions, keeps envSuffix from the names, and the self-check
// accepts the result.
func TestLinkPlaceholders(t *testing.T) {
	text := "* app[:ENV]=https://app.example Application (:ENV)\n* logs:ENV=https://logs.example Logs ([:ENV])\n* git=https://git.example Git"
	links, problem := convertLinks(text)

	if problem != "" || !reflect.DeepEqual(links, map[string]Link{
		"app":  {URL: "https://app.example", Description: "Application", EnvSuffix: "optional"},
		"logs": {URL: "https://logs.example", Description: "Logs", EnvSuffix: "required"},
		"git":  {URL: "https://git.example", Description: "Git"},
	}) {
		t.Fatalf("links %+v, %q", links, problem)
	}

	if !sameLinkURLs(linkURLs(links), text) ||
		sameLinkURLs(linkURLs(links), strings.ReplaceAll(text, "Git", "Code")) {
		t.Error("sameLinkURLs does not ignore only the placeholders")
	}

	runs := map[string]LegacyRun{}

	for _, environment := range []string{"dev", "local"} {
		runs[environment] = LegacyRun{
			Variables: map[string]string{"taito_project": "orders", "link_urls": text},
		}
	}

	migration, _, err := convertWithPatterns(
		migrator{directory: t.TempDir(), listed: []string{"dev"}},
		runs,
	)

	if err != nil || migration.Problem != nil ||
		!strings.Contains(string(migration.YAML), "description: Application\n") {
		t.Fatalf("convert: %v, %v\n%s", err, migration.Problem, migration.YAML)
	}

	for _, note := range migration.Notes {
		if note.Kind == NoteReview && note.Subject != "environments" {
			t.Errorf("unexpected note %+v", note)
		}
	}
}

// TestNotesNameUntrackedFiles tells when only a file that Git does not
// track keeps a setting or the links.
func TestNotesNameUntrackedFiles(t *testing.T) {
	references := projectReferences{
		words: map[string]string{
			"link_urls": "notes.sh",
			"default_x": "new.sh",
			"default_y": "new.sh",
		},
		patterns:  map[string]string{},
		untracked: map[string]bool{"notes.sh": true, "new.sh": true},
	}
	m := migrator{
		references: &references,
		notes:      map[[3]string]map[string]bool{},
		referenced: map[string][]string{"new.sh": {"default_x", "default_y"}},
	}

	if links := m.links(
		"dev",
		map[string]string{"link_urls": "* app=https://app.example App"},
	); links != nil {
		t.Fatalf("links %v", links)
	}

	messages := map[string]string{}

	for _, note := range m.collect([]string{"dev"}) {
		messages[note.Subject] = note.Message
	}

	if !reflect.DeepEqual(messages, map[string]string{
		"2 settings": "only project files refer to them, such as new.sh, which Git does not track",
		"link_urls":  "not converted to links: notes.sh, which Git does not track, reads it",
	}) {
		t.Errorf("notes %q", messages)
	}
}

// TestCloudSQLProxy maps the Cloud SQL proxy that the gcp plugin of 1.x
// starts, and leaves the local proxy of local.
func TestCloudSQLProxy(t *testing.T) {
	root := t.TempDir()
	runs := map[string]LegacyRun{}

	for _, environment := range []string{"dev", "prod", "local"} {
		runs[environment] = LegacyRun{Variables: map[string]string{
			"taito_project":                "orders",
			"taito_plugins":                "gcp:-local postgres-db",
			"taito_provider":               "gcp",
			"taito_zone":                   "acme-" + environment,
			"taito_provider_region":        "europe-west1",
			"taito_databases":              "database",
			"db_database_type":             "pg",
			"db_database_host":             "127.0.0.1",
			"db_database_port":             "5001",
			"db_database_name":             "orders_" + environment,
			"db_database_instance":         "common-postgres",
			"db_database_default_username": "orders",
		}}
	}

	runs["local"].Variables["db_database_external_port"] = "6000"
	runs["prod"].Variables["db_database_external_port"] = "6001"

	migration, _, err := convertWithPatterns(
		migrator{directory: root, listed: []string{"dev", "prod"}},
		runs,
	)

	if err != nil || migration.Problem != nil {
		t.Fatalf("convert: %v, %v\n%s", err, migration.Problem, migration.YAML)
	}

	for _, note := range migration.Notes {
		if note.Kind == NoteReview && note.Subject != "environments" {
			t.Errorf("unexpected note %+v", note)
		}
	}

	// local overrides the Cloud SQL proxy of dev with null, which the
	// comment explains.
	if comment := "cloudSQL: null # turns off the Cloud SQL proxy of the base configuration; connections use proxy.local"; !strings.Contains(
		string(migration.YAML),
		comment,
	) {
		t.Errorf("taito.yaml lacks %q:\n%s", comment, migration.YAML)
	}

	if err := os.WriteFile(filepath.Join(root, ConfigName), migration.YAML, 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := LoadFile(filepath.Join(root, ConfigName))

	if err != nil {
		t.Fatal(err)
	}

	for environment, want := range map[string]*DatabaseProxy{
		"dev":   {CloudSQL: &CloudSQLProxy{Project: "acme-dev", Region: "europe-west1", Instance: "common-postgres"}},
		"prod":  {CloudSQL: &CloudSQLProxy{Project: "acme-prod", Region: "europe-west1", Instance: "common-postgres"}},
		"local": {Local: &LocalProxy{Port: 6000}},
	} {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		if got := config.Databases["database"].Proxy; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: proxy %+v, want %+v", environment, got, want)
		}
	}

	// The proxy is off when a setting turns it off, or the plugin is off.
	settings := runs["dev"].Variables

	for name, change := range map[string]func(map[string]string){
		"gcp_db_proxy_enabled":        func(s map[string]string) { s["gcp_db_proxy_enabled"] = "false" },
		"kubernetes_db_proxy_enabled": func(s map[string]string) { s["kubernetes_db_proxy_enabled"] = "true" },
		"container":                   func(s map[string]string) { s["taito_containers"] = "server database" },
		"provider":                    func(s map[string]string) { s["taito_provider"] = "aws" },
		"instance":                    func(s map[string]string) { delete(s, "db_database_instance") },
	} {
		changed := maps.Clone(settings)
		change(changed)

		if proxy := (&migrator{notes: map[[3]string]map[string]bool{}}).cloudSQL(
			"dev",
			"database",
			changed,
			[]any{"gcp"},
		); proxy != nil {
			t.Errorf("%s: proxy %+v", name, proxy)
		}
	}

	if proxy := (&migrator{notes: map[[3]string]map[string]bool{}}).cloudSQL(
		"dev",
		"database",
		settings,
		[]any{"gcp:-dev"},
	); proxy != nil {
		t.Errorf("disabled plugin: proxy %+v", proxy)
	}
}

// A 1.x plugin without an implementation stays in legacy.plugins, with a
// note to remove it.
func TestMigrateNotesPluginsWithoutSteps(t *testing.T) {
	runs := map[string]LegacyRun{
		"local": {
			Variables: map[string]string{
				"taito_project": "orders",
				"taito_plugins": "docker-compose gitlab-ci",
			},
		},
	}
	migration, _, err := convertWithPatterns(migrator{directory: t.TempDir()}, runs)

	if err != nil || migration.Problem != nil {
		t.Fatalf("convert: %v, %v", err, migration.Problem)
	}

	if !slices.ContainsFunc(migration.Notes, func(note MigrationNote) bool {
		return note.Kind == NoteReview && note.Subject == "gitlab-ci" &&
			strings.Contains(note.Message, "remove it there")
	}) || slices.ContainsFunc(migration.Notes, func(note MigrationNote) bool { return note.Subject == "docker-compose" }) {
		t.Errorf("notes %+v", migration.Notes)
	}

	if !strings.Contains(string(migration.YAML), "gitlab-ci") {
		t.Errorf("gitlab-ci left legacy.plugins:\n%s", migration.YAML)
	}
}

func TestSpaceSections(t *testing.T) {
	input := `version: 1
name: orders
databases:
  app:
    host: localhost
legacy:
  variables:
    taito_secrets: |
      a.secret
      b.secret
environments:
  dev: {}
  local:
    cloudRun: null # off
    links:
      app:
        url: http://localhost
  # a comment above prod
  prod:
    legacy:
      environment: prod
`
	want := `version: 1
name: orders

databases:
  app:
    host: localhost

legacy:
  variables:
    taito_secrets: |
      a.secret
      b.secret

environments:
  dev: {}

  local:
    cloudRun: null # off
    links:
      app:
        url: http://localhost

  # a comment above prod
  prod:
    legacy:
      environment: prod
`

	if got := string(SpaceSections([]byte(input))); got != want {
		t.Errorf("SpaceSections:\n%s\nwant:\n%s", got, want)
	}
}

// TestSectionOrder checks that sectionOrder names every key of taito.yaml,
// so that a new section has its place in a migrated file.
func TestSectionOrder(t *testing.T) {
	for key := range yamlFields(reflect.TypeFor[config]()) {
		if !slices.Contains(sectionOrder, key) {
			t.Errorf("sectionOrder lacks %s", key)
		}
	}

	got := sectionsInOrder(
		[]string{"legacy", "secrets", "unknown", "environments", "name", "version", "links"},
	)

	if want := []string{
		"version",
		"name",
		"secrets",
		"links",
		"legacy",
		"environments",
		"unknown",
	}; !slices.Equal(
		got,
		want,
	) {
		t.Errorf("sectionsInOrder = %v; want %v", got, want)
	}

	var node yaml.Node

	if err := yaml.Unmarshal(
		[]byte("links: {}\ncloudRun: null\nextends: dev\nsecrets: {}\nkubernetes: null\n"),
		&node,
	); err != nil {
		t.Fatal(err)
	}

	environment := node.Content[0]
	orderSections(environment)

	var keys []string

	for index := 0; index < len(environment.Content); index += 2 {
		keys = append(keys, environment.Content[index].Value)
	}

	if want := []string{
		"extends",
		"cloudRun",
		"kubernetes",
		"secrets",
		"links",
	}; !slices.Equal(
		keys,
		want,
	) {
		t.Errorf("orderSections = %v; want %v", keys, want)
	}
}

// TestSecretsForm finds the defaults of the secrets of an environment: the
// store of most of them, a shared project and a template of the names, and
// leaves a secret whose name does not fit, and one of another store, as
// they are.
func TestSecretsForm(t *testing.T) {
	google := func(name string) Secret {
		return Secret{Google: &GoogleSecret{Project: "acme", Name: name}}
	}
	secrets := map[string]Secret{
		"api.key":       google("shop-dev_shop-dev-api_key"),
		"db-app.secret": google("shop-dev_shop-dev-db-app_secret"),
		"odd":           google("something-else"),
		"local":         {File: &FileSecret{Path: "secrets/local"}},
	}
	form := secretsForm(secrets, "dev", EscapeVariables)

	if form.store != "google" ||
		form.settings["name"].general != "shop-${env.name}_shop-${env.name}-${secret.group}_${secret.property}" ||
		form.settings["name"].literal != "shop-dev_shop-dev-${secret.group}_${secret.property}" ||
		form.settings["project"].base != "acme" {
		t.Fatalf("form %+v", form)
	}

	for alias, want := range map[string]string{
		"api.key":       "map[]",
		"db-app.secret": "map[]",
		"odd":           "map[google:map[name:something-else project:acme]]",
		"local":         "map[file:map[path:secrets/local]]",
	} {
		if got := fmt.Sprint(form.entries[alias]); got != want {
			t.Errorf("%s: %s; want %s", alias, got, want)
		}
	}

	// One secret is no pattern.
	if form := secretsForm(
		map[string]Secret{"a": google("a")},
		"dev",
		EscapeVariables,
	); form.store != "" {
		t.Errorf("one secret: %+v", form)
	}
}

func TestReplaceEnvironmentName(t *testing.T) {
	for value, want := range map[string]string{
		"shop-dev_shop-dev-${secret.name}": "shop-${env.name}_shop-${env.name}-${secret.name}",
		"devops-dev2-dev":                  "devops-dev2-${env.name}",
		"dev":                              "${env.name}",
	} {
		if got := replaceEnvironmentName(value, "dev"); got != want {
			t.Errorf("replaceEnvironmentName(%q) = %q; want %q", value, got, want)
		}
	}
}
