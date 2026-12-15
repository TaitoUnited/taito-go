package project

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sharedConfig = `version: 1
kubernetes: {context: ctx, namespace: base}
databases:
  main: {dialect: postgres, host: db.example.com, name: shop}
  compose: {dialect: postgres, host: database, name: shop}
secrets:
  google: {google: {project: demo-dev, name: token}}
  kube: {kubernetes: {name: demo, key: TOKEN}}
  own: {google: {project: demo-dev, name: other}}
environments:
  local:
    secrets:
      own: {google: null, file: {path: secrets/own}}
  dev: {}
  prod:
    kubernetes: {context: ctx, namespace: prod}
    databases:
      main: {dialect: postgres, host: prod.example.com, name: shop}
    secrets:
      google: {google: {project: demo-prod, name: token}}
`

func TestMarkSharedFindsWhatLocalInherits(t *testing.T) {
	file, err := parseConfig([]byte(sharedConfig))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("local")

	if err != nil {
		t.Fatal(err)
	}

	file.MarkShared(&config)

	for alias, want := range map[string]struct {
		inherited bool
		shared    string
	}{
		"google": {true, "dev"},
		"kube":   {true, "dev"},
		"own":    {false, ""},
	} {
		if ref := config.Secrets[alias]; ref.Inherited != want.inherited ||
			ref.SharedWith != want.shared {
			t.Errorf(
				"secret %s: inherited %t, shared with %q",
				alias,
				ref.Inherited,
				ref.SharedWith,
			)
		}
	}

	if db := config.Databases["main"]; !db.Inherited || db.SharedWith != "dev" || !db.Remote() {
		t.Errorf("main: %+v", db)
	}

	if db := config.Databases["compose"]; db.Remote() {
		t.Errorf("a Compose service name is remote: %+v", db)
	}

	// prod shares only the Kubernetes secret's name, in another namespace.
	prod, err := file.Resolve("prod")

	if err != nil {
		t.Fatal(err)
	}

	file.MarkShared(&prod)

	if ref := prod.Secrets["google"]; ref.Inherited || ref.SharedWith != "" {
		t.Errorf("prod google: %+v", ref)
	}

	if ref := prod.Secrets["kube"]; !ref.Inherited || ref.SharedWith != "" {
		t.Errorf("prod kube: %+v", ref)
	}

	// The undefined base of local counts for an environment too.
	dev, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	file.MarkShared(&dev)

	if ref := dev.Secrets["own"]; ref.SharedWith != "prod" {
		t.Errorf("dev own: %+v", ref)
	}
}

func TestDatabaseRemote(t *testing.T) {
	for host, remote := range map[string]bool{
		"db.example.com": true, "10.0.0.5": true, "database": false, "localhost": false, "127.0.0.1": false,
		"::1": false, "app.localhost": false, "host.docker.internal": false,
	} {
		if got := (Database{Host: host}).Remote(); got != remote {
			t.Errorf("%s: remote %t", host, got)
		}
	}

	database := Database{
		Host:  "127.0.0.1",
		Proxy: &DatabaseProxy{SSH: &SSHProxy{Server: "bastion"}},
	}

	if !database.Remote() {
		t.Error("a database behind an SSH tunnel is local")
	}
}

func TestWhatEnumeratesTheEnvironmentsCoversThePatterns(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
environments:
  dev: {}
  pr-1: {}
  pr-*:
    compose: {files: [compose.pr.yaml]}
    secrets:
      token: {aws: {region: eu-west-1, name: "/demo/${env.name}/token"}}
`))

	if err != nil {
		t.Fatal(err)
	}

	// pr-1 is an environment of its own, so pr-2 stands for pr-*.
	if samples := file.Samples(
		"",
	); len(samples) != 3 ||
		samples[2] != (Sample{Name: "pr-2", Entry: "pr-*"}) {
		t.Errorf("samples %v", samples)
	}

	if uses := file.Clouds(); len(uses) != 1 || uses[0].Cloud != "aws" {
		t.Errorf("clouds %v", uses)
	}

	if warnings := file.ComposeWarnings(); len(warnings) != 1 ||
		!strings.HasPrefix(warnings[0], "environments.pr-*.compose has no effect") {
		t.Errorf("warnings %q", warnings)
	}
}

func TestMarkSharedNamesThePatternsThatShare(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
databases:
  main: {dialect: postgres, host: db.example.com, name: shop}
secrets:
  token: {google: {project: demo-dev, name: token}}
  own: {google: {project: demo-dev, name: dev-own}}
environments:
  dev: {}
  pr-*:
    extends: dev
    databases:
      main: {name: "shop_${env.suffix}"}
    secrets:
      own: {google: {project: demo-dev, name: "${env.name}-own"}}
`))

	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]map[string]string{
		// pr-1 is compared with pr-2, which shares only what dev does.
		"pr-1":  {"token": "dev, local, pr-*", "own": "", "main": ""},
		"dev":   {"token": "local, pr-*", "own": "local", "main": "local"},
		"local": {"token": "dev, pr-*", "own": "dev", "main": "dev"},
	} {
		config, err := file.Resolve(name)

		if err != nil {
			t.Fatal(err)
		}

		file.MarkShared(&config)

		got := map[string]string{
			"token": config.Secrets["token"].SharedWith,
			"own":   config.Secrets["own"].SharedWith,
			"main":  config.Databases["main"].SharedWith,
		}

		if !maps.Equal(got, want) {
			t.Errorf("%s: shared %v, want %v", name, got, want)
		}
	}
}

func markedConfig(t *testing.T, text, environment string) Effective {
	t.Helper()

	file, err := parseConfig([]byte(text))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve(environment)

	if err != nil {
		t.Fatal(err)
	}

	file.MarkShared(&config)

	return config
}

// An override of the user leaves local on the database of the base.
func TestMarkSharedReadsACredentialOverrideAsInherited(t *testing.T) {
	config := markedConfig(t, `version: 1
databases:
  app: {dialect: postgres, host: prod.example, name: demo}
environments:
  prod: {}
  local:
    databases:
      app: {user: localuser}
`, "local")

	if db := config.Databases["app"]; !db.Inherited || db.SharedWith != "prod" {
		t.Errorf("inherited %t, shared with %q", db.Inherited, db.SharedWith)
	}

	config = markedConfig(t, `version: 1
databases:
  app: {dialect: postgres, host: prod.example, name: demo}
environments:
  prod: {}
  local:
    databases:
      app: {host: localhost}
`, "local")

	if db := config.Databases["app"]; db.Inherited || db.SharedWith != "" {
		t.Errorf("own host: inherited %t, shared with %q", db.Inherited, db.SharedWith)
	}
}

// Two names of one secret or database are one secret or database.
func TestMarkSharedComparesLocationsAcrossAliases(t *testing.T) {
	config := markedConfig(t, `version: 1
environments:
  dev:
    secrets:
      old: {file: {path: shared}}
    databases:
      one: {dialect: postgres, host: db.example, name: shop}
  prod:
    secrets:
      live: {file: {path: shared}}
    databases:
      two: {dialect: postgres, host: db.example, name: shop}
`, "dev")

	if ref := config.Secrets["old"]; ref.SharedWith != "prod" {
		t.Errorf("secret shared with %q", ref.SharedWith)
	}

	if db := config.Databases["one"]; db.SharedWith != "prod" {
		t.Errorf("database shared with %q", db.SharedWith)
	}
}

// A pattern has a sample although environments by name take its first ones.
func TestSamplesPassNamedEnvironments(t *testing.T) {
	config := markedConfig(t, `version: 1
environments:
  pr-1: {}
  pr-2: {}
  pr-*:
    secrets:
      token: {file: {path: shared}}
`, "pr-3")

	if ref := config.Secrets["token"]; ref.SharedWith != "pr-*" {
		t.Errorf("shared with %q", ref.SharedWith)
	}
}

// One location has one identity, however taito.yaml spells it.
func TestMarkSharedReadsSpellingsOfOneLocationAsOne(t *testing.T) {
	config := markedConfig(t, `version: 1
databases:
  app: {dialect: postgres, host: DB.example., name: demo}
secretDefaults:
  store: file
  file: {path: ".secrets/${secret.name}"}
secrets:
  item: {}
environments:
  dev:
    secrets:
      old: {plugin: {store: vault, name: live}}
      first: {plugin: {store: vault}}
  prod:
    databases:
      app: {host: db.example, port: 5432}
    secrets:
      copy: {file: {path: ./.secrets/item}}
      live: {plugin: {store: vault}}
      second: {plugin: {store: vault}}
`, "dev")

	if db := config.Databases["app"]; !strings.Contains(db.SharedWith, "prod") {
		t.Errorf("database shared with %q", db.SharedWith)
	}

	for alias, want := range map[string]string{
		"item": "prod", "old": "prod",
		// Another alias without a name is another secret of the store.
		"first": "",
	} {
		if ref := config.Secrets[alias]; !strings.Contains(ref.SharedWith, want) ||
			want == "" && ref.SharedWith != "" {
			t.Errorf("secret %s shared with %q; want %q", alias, ref.SharedWith, want)
		}
	}
}

// shared resolves the environment name of config and marks what it shares.
func shared(t *testing.T, config, name string) Effective {
	t.Helper()

	file, err := parseConfig([]byte(config))

	if err != nil {
		t.Fatal(err)
	}

	resolved, err := file.Resolve(name)

	if err != nil {
		t.Fatal(err)
	}

	file.MarkShared(&resolved)

	return resolved
}

// One Cloud SQL database that two environments forward to different local
// ports is one database.
func TestMarkSharedIgnoresTheLocalEndOfAProxy(t *testing.T) {
	const config = `version: 1
databases:
  main:
    dialect: postgres
    host: 127.0.0.1
    port: 6543
    name: shared
    proxy: {cloudSQL: {project: p, region: r, instance: i}}
environments:
  dev: {}
  stage:
    databases:
      main: {port: 6544}
  prod:
    databases:
      main: {port: 6544, proxy: {cloudSQL: {instance: other}}}
`

	if db := shared(t, config, "stage").Databases["main"]; db.SharedWith != "dev, local" {
		t.Errorf("stage shares the database with %q", db.SharedWith)
	}

	if db := shared(t, config, "prod").Databases["main"]; db.SharedWith != "" {
		t.Errorf("prod has its own instance, shared with %q", db.SharedWith)
	}
}

// A pattern environment whose name gives it the database and the secret of
// another environment shares them, whatever a sample name of the pattern
// has. An environment of the pattern keeps what its own name gives it.
func TestMarkSharedFindsTheEnvironmentOfAPattern(t *testing.T) {
	const config = `version: 1
databases:
  main: {dialect: postgres, host: db.example.com, name: shop_42}
secrets:
  token: {google: {project: demo, name: token-42}}
  fixed: {google: {project: demo, name: fixed}}
environments:
  dev: {}
  prod:
    databases:
      main: {name: shop_prod}
    secrets:
      token: {google: {name: token-prod}}
      fixed: {google: {name: fixed-prod}}
  "pr-*":
    databases:
      main: {name: 'shop_${env.suffix}'}
    secrets:
      token: {google: {name: 'token-${env.suffix}'}}
`

	dev := shared(t, config, "dev")

	if db := dev.Databases["main"]; db.SharedWith != "local, pr-42" {
		t.Errorf("dev shares the database with %q", db.SharedWith)
	}

	if ref := dev.Secrets["token"]; ref.SharedWith != "local, pr-42" {
		t.Errorf("dev shares the secret with %q", ref.SharedWith)
	}

	if ref := dev.Secrets["fixed"]; ref.SharedWith != "local, pr-*" {
		t.Errorf("dev shares the fixed secret with %q", ref.SharedWith)
	}

	pr := shared(t, config, "pr-7")

	if db := pr.Databases["main"]; db.SharedWith != "" {
		t.Errorf("pr-7 shares its own database with %q", db.SharedWith)
	}

	if ref := pr.Secrets["token"]; ref.SharedWith != "" {
		t.Errorf("pr-7 shares its own secret with %q", ref.SharedWith)
	}

	if ref := pr.Secrets["fixed"]; ref.SharedWith != "dev, local, pr-*" {
		t.Errorf("pr-7 shares the fixed secret with %q", ref.SharedWith)
	}

	if db := shared(t, config, "pr-42").Databases["main"]; db.SharedWith != "dev, local" {
		t.Errorf("pr-42 shares the database with %q", db.SharedWith)
	}

	// prod has names that pr-prod would have: a name of the pattern.
	if db := shared(t, config, "prod").Databases["main"]; db.SharedWith != "pr-prod" {
		t.Errorf("prod shares the database with %q", db.SharedWith)
	}
}

// A pull request environment with a database of its own and the users of
// dev shares the users, not the database.
func TestMarkSharedFindsTheUsersOfAnotherEnvironment(t *testing.T) {
	const config = `version: 1
databases:
  main:
    dialect: postgres
    host: db.example.com
    name: shop_dev
    roles:
      manager: {user: shop_dev, passwordEnv: MANAGER_PASSWORD}
      app: {user: shop_dev_app, passwordEnv: APP_PASSWORD}
environments:
  dev: {}
  stage:
    databases:
      main:
        name: shop_stage
        roles:
          manager: {user: shop_stage}
          app: {user: shop_stage_app}
  other:
    databases:
      main: {host: other.example.com}
  "pr-*":
    databases:
      main: {name: 'shop_${env.suffix}'}
`

	if db := shared(t, config, "pr-43").Databases["main"]; db.SharedWith != "" ||
		db.UsersSharedWith != "dev, local, other, pr-*" &&
			db.UsersSharedWith != "dev, local, pr-*" {
		t.Errorf("pr-43: database with %q, users with %q", db.SharedWith, db.UsersSharedWith)
	}

	if db := shared(t, config, "stage").Databases["main"]; db.UsersSharedWith != "" {
		t.Errorf("stage has users of its own, shared with %q", db.UsersSharedWith)
	}

	// The same names on another server are other users.
	if db := shared(t, config, "other").Databases["main"]; db.UsersSharedWith != "" {
		t.Errorf("other has a server of its own, users shared with %q", db.UsersSharedWith)
	}
}

// Two paths to one file through a linked directory are one secret.
func TestMarkSharedFollowsLinkedDirectories(t *testing.T) {
	directory := t.TempDir()

	if err := os.Mkdir(filepath.Join(directory, "shared"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("shared", filepath.Join(directory, "dev")); err != nil {
		t.Skip(err)
	}

	path := filepath.Join(directory, "taito.yaml")

	if err := os.WriteFile(path, []byte(`version: 1
secrets:
  token: {file: {path: shared/token}}
  own: {file: {path: shared/own}}
environments:
  stage: {}
  dev:
    secrets:
      token: {file: {path: dev/token}}
      own: {file: {path: other/own}}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	file, err := LoadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	file.MarkShared(&config)

	if ref := config.Secrets["token"]; ref.SharedWith != "local, stage" {
		t.Errorf("the linked file is shared with %q", ref.SharedWith)
	}

	if ref := config.Secrets["own"]; ref.SharedWith != "" {
		t.Errorf("the own file is shared with %q", ref.SharedWith)
	}
}
