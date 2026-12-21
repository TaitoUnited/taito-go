package project

import (
	"maps"
	"reflect"
	"testing"
)

// tlsSettings are the settings of an environment of a project of the Bash
// version whose database reads its certificates from Kubernetes secrets.
func tlsSettings(changes map[string]string) map[string]string {
	settings := map[string]string{
		"taito_project":         "orders",
		"taito_env":             "dev",
		"taito_namespace":       "orders-dev",
		"taito_databases":       "database",
		"db_database_type":      "pg",
		"db_database_instance":  "common-postgres",
		"db_database_host":      "127.0.0.1",
		"db_database_port":      "5001",
		"db_database_real_port": "6432",
		"taito_secrets":         "orders-dev-session.secret:random",
		"taito_remote_secrets": "common-postgres-db-ssl.ca:copy/common " +
			"common-postgres-db-ssl.cert:read/common common-postgres-db-ssl.key:file",
	}

	maps.Copy(settings, changes)

	return settings
}

func newTestMigrator() *migrator {
	return &migrator{notes: map[[3]string]map[string]bool{}}
}

func TestDatabaseTLSSecretsInKubernetes(t *testing.T) {
	clean := newTestMigrator()
	clean.cleanMode = true
	mapping := clean.secrets("dev", tlsSettings(nil), []any{"kubectl", "gcp-secrets"})

	want := map[string]any{
		// The kubectl plugin kept the group of the name as the secret
		// and the property as its key, in the namespace of the environment.
		"session.secret": section{
			"kubernetes": map[string]any{"name": "orders-dev-session", "key": "secret"},
			"generate":   map[string]any{"type": "string", "length": 48},
		},
		"common-postgres-db-ssl.ca": section{"kubernetes": map[string]any{
			"name": "common-postgres-db-ssl", "key": "ca", "namespace": "common",
		}},
		"common-postgres-db-ssl.cert": section{"kubernetes": map[string]any{
			"name": "common-postgres-db-ssl", "key": "cert", "namespace": "common",
		}},
		// A secret of the namespace of the environment leaves the
		// namespace out, and keeps the generate setting of its method.
		"common-postgres-db-ssl.key": section{
			"kubernetes": map[string]any{"name": "common-postgres-db-ssl", "key": "key"},
			"generate":   map[string]any{"type": "file"},
		},
	}

	if !reflect.DeepEqual(mapping.sections, want) {
		t.Errorf("sections:\n%#v\nwant\n%#v", mapping.sections, want)
	}

	// A taito.yaml with a legacy section has no kubernetes section, which
	// the store needs.
	if legacy := newTestMigrator().secrets(
		"dev", tlsSettings(nil), []any{"kubectl"},
	); len(legacy.sections) > 0 {
		t.Errorf("with a legacy section: %v", legacy.sections)
	}

	stores := BashSecretStores("dev", map[string]string(tlsSettings(map[string]string{
		"taito_plugins": "kubectl",
	})))

	if stores["common-postgres-db-ssl.ca"] != "kubernetes:common/common-postgres-db-ssl/ca" ||
		stores["common-postgres-db-ssl.key"] != "kubernetes:common-postgres-db-ssl/key" ||
		stores["session.secret"] != "kubernetes:orders-dev-session/secret" {
		t.Errorf("stores: %v", stores)
	}

	if store := SecretStore(Secret{Kubernetes: &KubernetesSecret{
		Name: "common-postgres-db-ssl", Key: "ca", Namespace: "common",
	}}); store != stores["common-postgres-db-ssl.ca"] {
		t.Errorf("SecretStore: %s", store)
	}

	for name, test := range map[string]struct {
		environment string
		plugins     []any
		settings    map[string]string
	}{
		"no kubectl": {"dev", []any{"helm"}, nil},
		"another store": {"dev", []any{"kubectl", "gcp-secrets"}, map[string]string{
			"taito_provider_secrets_location": "acme",
		}},
	} {
		other := newTestMigrator()
		other.cleanMode = true
		mapping := other.secrets(test.environment, tlsSettings(test.settings), test.plugins)

		if mapping.sections["common-postgres-db-ssl.ca"] != nil {
			t.Errorf("%s: %v", name, mapping.sections)
		}
	}
}

func TestDatabaseTLS(t *testing.T) {
	mapped := secretMapping{aliases: map[string]string{
		"common-postgres-db-ssl.ca":   "common-postgres-db-ssl.ca",
		"common-postgres-db-ssl.cert": "common-postgres-db-ssl.cert",
		"common-postgres-db-ssl.key":  "common-postgres-db-ssl.key",
	}}
	full := DatabaseTLS{
		CASecret:          "common-postgres-db-ssl.ca",
		CertificateSecret: "common-postgres-db-ssl.cert",
		KeySecret:         "common-postgres-db-ssl.key",
	}

	for name, test := range map[string]struct {
		environment string
		dialect     string
		settings    map[string]string
		mapping     secretMapping
		cloudSQL    bool
		postgres    *PostgresTLS
		mysql       *DatabaseTLS
	}{
		"certificates": {
			environment: "dev", dialect: "postgres", mapping: mapped,
			postgres: &PostgresTLS{Mode: "require", DatabaseTLS: full},
		},
		"no secrets listed": {
			environment: "dev", dialect: "postgres",
			settings: map[string]string{"taito_remote_secrets": ""},
			postgres: &PostgresTLS{Mode: "require"},
		},
		"unmapped secrets": {
			environment: "dev", dialect: "postgres",
			postgres: &PostgresTLS{Mode: "require"},
		},
		"no key": {
			environment: "dev", dialect: "postgres",
			mapping: secretMapping{aliases: map[string]string{
				"common-postgres-db-ssl.ca":   "ca",
				"common-postgres-db-ssl.cert": "cert",
			}},
			postgres: &PostgresTLS{Mode: "require", DatabaseTLS: DatabaseTLS{CASecret: "ca"}},
		},
		"proxy TLS off": {
			environment: "dev", dialect: "postgres", mapping: mapped,
			settings: map[string]string{"db_database_proxy_ssl_enabled": "false"},
		},
		"only ssl_enabled off": {
			environment: "dev", dialect: "postgres", mapping: mapped,
			settings: map[string]string{"db_database_ssl_enabled": "false"},
			postgres: &PostgresTLS{Mode: "require", DatabaseTLS: full},
		},
		"local": {environment: "local", dialect: "postgres", mapping: mapped},
		"cloud SQL": {
			environment: "dev", dialect: "postgres", mapping: mapped, cloudSQL: true,
		},
		"mysql": {
			environment: "dev", dialect: "mysql", mapping: mapped, mysql: &full,
		},
		"mysql without a CA": {
			environment: "dev", dialect: "mysql",
			settings: map[string]string{"taito_remote_secrets": ""},
		},
	} {
		db := Database{Dialect: test.dialect}

		if test.cloudSQL {
			db.Proxy = &DatabaseProxy{CloudSQL: &CloudSQLProxy{}}
		}

		mapping := test.mapping

		if mapping.aliases == nil {
			mapping.aliases = map[string]string{}
		}

		newTestMigrator().databaseTLS(test.environment, "database", &db, tlsSettings(test.settings), mapping)

		if !reflect.DeepEqual(db.PostgresTLS, test.postgres) ||
			!reflect.DeepEqual(db.MySQLTLS, test.mysql) {
			t.Errorf("%s: postgresTLS %+v, mysqlTLS %+v", name, db.PostgresTLS, db.MySQLTLS)
		}
	}
}

// TestDatabaseTLSFallsBack checks that a database other than database
// takes the TLS settings of database, as the Bash version did.
func TestDatabaseTLSFallsBack(t *testing.T) {
	db := Database{Dialect: "postgres"}
	settings := tlsSettings(map[string]string{
		"taito_databases":               "database reports",
		"db_database_proxy_ssl_enabled": "false",
	})

	newTestMigrator().databaseTLS("dev", "reports", &db, settings, secretMapping{})

	if db.PostgresTLS != nil {
		t.Errorf("postgresTLS %+v", db.PostgresTLS)
	}
}

func TestKubernetesDatabaseProxy(t *testing.T) {
	proxy := func(environment string, changes map[string]string, plugins ...any) (*migrator, Database) {
		m := newTestMigrator()
		m.cleanMode = true
		db := Database{Dialect: "postgres", Host: "127.0.0.1", Port: 5001}
		settings := tlsSettings(map[string]string{"kubernetes_db_proxy_enabled": "true"})
		maps.Copy(settings, changes)
		m.kubernetesProxy(environment, "database", &db, settings, plugins)

		return m, db
	}

	m, db := proxy("dev", nil, "kubectl")
	want := &KubernetesProxy{Target: "proxy-database", Port: 6432, Namespace: "db-proxy"}

	if db.Proxy == nil || !reflect.DeepEqual(db.Proxy.Kubernetes, want) {
		t.Fatalf("proxy %+v", db.Proxy)
	}

	document := map[string]any{
		"kubernetes": section{"context": "dev", "namespace": "orders-dev"},
		"databases":  map[string]any{"database": databaseYAML(db)},
	}
	m.proxyTargets("dev", document)

	targets := document["kubernetes"].(section)["targets"]

	if !reflect.DeepEqual(
		targets,
		map[string]any{"proxy-database": map[string]any{"selector": "app=common-postgres"}},
	) {
		t.Errorf("targets %v", targets)
	}

	if _, found := m.checklist.items["kubernetes-proxy-targets"]; !found {
		t.Error("no checklist item for the guessed selector")
	}

	// Without a kubernetes section, the proxy goes.
	document = map[string]any{"databases": map[string]any{"database": databaseYAML(db)}}
	m.proxyTargets("dev", document)

	if _, found := document["databases"].(map[string]any)["database"].(map[string]any)["proxy"]; found {
		t.Error("a proxy without a kubernetes section")
	}

	if _, db := proxy(
		"dev",
		map[string]string{"db_database_real_port": ""},
		"kubectl",
	); db.Proxy == nil ||
		db.Proxy.Kubernetes.Port != 5432 {
		t.Errorf("default port: %+v", db.Proxy)
	}

	for name, test := range map[string]struct {
		environment string
		changes     map[string]string
		plugins     []any
	}{
		"off":         {"dev", map[string]string{"kubernetes_db_proxy_enabled": "false"}, []any{"kubectl"}},
		"local":       {"local", nil, []any{"kubectl"}},
		"no kubectl":  {"dev", nil, []any{"helm"}},
		"container":   {"dev", map[string]string{"taito_containers": "server database"}, []any{"kubectl"}},
		"no instance": {"dev", map[string]string{"db_database_instance": ""}, []any{"kubectl"}},
	} {
		if _, db := proxy(test.environment, test.changes, test.plugins...); db.Proxy != nil {
			t.Errorf("%s: proxy %+v", name, db.Proxy)
		}
	}
}

// TestKubernetesContext checks the kube context of a GKE cluster:
// kubernetes_cluster is the whole context, as full-stack-template sets it
// from kubernetes_cluster_prefix and kubernetes_name, or the prefix alone.
func TestKubernetesContext(t *testing.T) {
	for cluster, want := range map[string]string{
		"gke_acme-zone_europe-west1_common-kube": "gke_acme-zone_europe-west1_common-kube",
		"gke_acme-zone_europe-west1_":            "gke_acme-zone_europe-west1_common-kube",
	} {
		m := newTestMigrator()
		m.consumed = map[string]bool{}
		m.checklist = checklist{}

		got := m.kubernetesSection("dev", map[string]string{
			"taito_namespace":    "orders-dev",
			"kubernetes_cluster": cluster,
			"kubernetes_name":    "common-kube",
		}, []any{"kubectl"})

		if got["context"] != want {
			t.Errorf("%s: context %v, want %s", cluster, got["context"], want)
		}
	}
}
