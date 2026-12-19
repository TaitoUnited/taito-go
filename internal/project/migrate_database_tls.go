package project

import (
	"cmp"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// The TLS certificates of the databases in the Bash version: the
// postgres-db and mysql-db plugins read the secrets INSTANCE-db-ssl.ca,
// INSTANCE-db-ssl.cert and INSTANCE-db-ssl.key of taito_secrets, where
// INSTANCE is db_ALIAS_instance, and pointed the client at them.
var databaseTLSFiles = []string{"ca", "cert", "key"}

// databaseTLSSettings are the db_ALIAS_ settings of the Bash version that
// the TLS settings of a database stand for. Only proxy_ssl_enabled and
// ssl_enabled changed what the plugins did; the client and server
// certificate settings and the secret names told the templates which
// secrets to list.
var databaseTLSSettings = []string{
	"ssl_enabled", "proxy_ssl_enabled", "ssl_client_cert_enabled", "ssl_server_cert_enabled",
	"ssl_ca_secret", "ssl_cert_secret", "ssl_key_secret",
}

// legacyDatabaseSetting reads a db_ALIAS_ setting like the Bash version, which
// fell back to that of the database called database.
func legacyDatabaseSetting(settings map[string]string, alias, name string) string {
	return cmp.Or(settings["db_"+alias+"_"+name], settings["db_database_"+name])
}

// databaseTLSSecretNames returns the names of the TLS secrets of the
// databases of taito_databases, those that the Bash version read.
func databaseTLSSecretNames(settings map[string]string) map[string]bool {
	names := map[string]bool{}

	for _, alias := range strings.Fields(settings["taito_databases"]) {
		if instance := legacyDatabaseSetting(settings, alias, "instance"); instance != "" {
			for _, file := range databaseTLSFiles {
				names[instance+"-db-ssl."+file] = true
			}
		}
	}

	return names
}

// otherSecretStore tells whether a secrets plugin of a cloud fetches the
// secrets of the environment besides the kubectl plugin: then the
// migration cannot tell which store holds a value.
func otherSecretStore(environment string, settings map[string]string, plugins []any) bool {
	if !ValidName(settings["taito_provider_secrets_location"]) ||
		settings["taito_provider_secrets_mode"] == "backup" {
		return false
	}

	return slices.ContainsFunc(
		[]string{"gcp-secrets", "aws-secrets", "aws-secrets-ssm", "azure-secrets"},
		func(name string) bool { return pluginEnabled(plugins, name, environment) },
	)
}

// sourceNamespace is the namespace that the Bash version read a secret
// from: NAMESPACE of a copy/NAMESPACE or read/NAMESPACE method, or the
// namespace of the secret.
func (secret legacySecret) sourceNamespace() string {
	for _, prefix := range []string{"copy/", "read/"} {
		if namespace, found := strings.CutPrefix(secret.method, prefix); found {
			return namespace
		}
	}

	return secret.namespace
}

// kubernetesSecret is the kubernetes store of a secret that the kubectl
// plugin of the Bash version kept: the Kubernetes secret is the name
// before the first dot and the key the rest, as the plugin split it, in
// the namespace that it read the secret from. The namespace is left out
// when it is that of the environment. The plugin stored the value of a
// file as the bytes of the file, which Kubernetes encodes in base64 once,
// so the kubernetes store reads it as it is.
func (secret legacySecret) kubernetesSecret(environmentNamespace string) section {
	group, property, ok := secret.split()
	namespace := secret.sourceNamespace()

	if !ok || !ValidName(group) || !ValidName(property) || !validDNSLabel(namespace, 63) {
		return nil
	}

	store := map[string]any{"name": group, "key": property}

	if namespace != environmentNamespace {
		store["namespace"] = namespace
	}

	return section{"kubernetes": store}
}

// databaseTLS sets postgresTLS or mysqlTLS of a database of a remote
// environment where the Bash version connected over TLS: the postgres-db
// plugin set PGSSLMODE=require and the mysql-db plugin passed --ssl-ca,
// --ssl-cert and --ssl-key, unless db_ALIAS_proxy_ssl_enabled was false.
// The plugins read that setting for the commands that ran on this
// computer, and ssl_enabled only in CI/CD with ci_disable_db_proxy. The
// certificates are the secrets INSTANCE-db-ssl.ca, .cert and .key that
// the environment maps. Behind the Cloud SQL proxy the migration writes
// no TLS settings: the proxy encrypts the connection itself.
func (m *migrator) databaseTLS(
	environment, alias string,
	db *Database,
	settings map[string]string,
	mapping secretMapping,
) {
	if environment == LocalEnvironment {
		return
	}

	if m.consumed != nil {
		for _, name := range databaseTLSSettings {
			m.consumed["db_"+alias+"_"+name] = true
		}
	}

	instance := legacyDatabaseSetting(settings, alias, "instance")
	listed := map[string]bool{}

	for _, secret := range legacySecrets(environment, settings) {
		listed[secret.name] = true
	}

	files := map[string]string{}

	var unmapped []string

	for _, file := range databaseTLSFiles {
		name := instance + "-db-ssl." + file

		switch {
		case instance == "" || !listed[name]:
		case mapping.aliases[name] != "":
			files[file] = mapping.aliases[name]
		default:
			unmapped = append(unmapped, name)
		}
	}

	proxyTLS := legacyDatabaseSetting(settings, alias, "proxy_ssl_enabled") != "false"

	if (legacyDatabaseSetting(settings, alias, "ssl_enabled") != "false") != proxyTLS {
		m.note(
			NoteReview,
			"databases."+alias,
			fmt.Sprintf(
				"db_%s_proxy_ssl_enabled and db_%s_ssl_enabled differ: the Bash version read "+
					"proxy_ssl_enabled on this computer and ssl_enabled only in CI/CD with "+
					"ci_disable_db_proxy=true; the TLS settings follow proxy_ssl_enabled",
				alias,
				alias,
			),
			environment,
		)
	}

	switch {
	case !proxyTLS:
		return
	case db.Proxy != nil && db.Proxy.CloudSQL != nil:
		if len(files)+len(unmapped) > 0 {
			m.note(
				NoteReview,
				"databases."+alias,
				"the database is behind the Cloud SQL proxy, which encrypts the connection itself, so "+
					"the migration writes no postgresTLS or mysqlTLS; add one with the certificates of "+
					instance+"-db-ssl if the instance needs them",
				environment,
			)
		}

		return
	}

	if len(unmapped) > 0 {
		m.note(
			NoteReview,
			"databases."+alias,
			"the migration cannot tell the store of "+joinAnd(unmapped)+", the TLS certificates "+
				"of the database: add them under secrets, and name them in caSecret, "+
				"certificateSecret and keySecret of postgresTLS or mysqlTLS",
			environment,
		)
	}

	tls := DatabaseTLS{CASecret: files["ca"]}

	if files["cert"] != "" && files["key"] != "" {
		tls.CertificateSecret, tls.KeySecret = files["cert"], files["key"]
	} else if files["cert"] != "" || files["key"] != "" {
		m.note(
			NoteReview,
			"databases."+alias,
			"taito_secrets lists only one of "+instance+"-db-ssl.cert and "+instance+
				"-db-ssl.key, and a client certificate needs both: the migration leaves it out",
			environment,
		)
	}

	var secrets []string

	for _, file := range tls.Files() {
		if file.Secret != "" {
			secrets = append(secrets, file.Secret)
		}
	}

	from := ""

	if len(secrets) > 0 {
		from = ", with the certificates of the secrets " + joinAnd(secrets)
	}

	switch db.Dialect {
	case "postgres":
		db.PostgresTLS = &PostgresTLS{Mode: "require", DatabaseTLS: tls}

		m.noteWith(
			noteDetail{summary: "mode require" + from, guide: guideDatabases},
			NoteMapped,
			"databases."+alias+".postgresTLS",
			"mode require, as the postgres-db plugin of the Bash version set PGSSLMODE=require outside "+
				"local unless db_"+alias+"_proxy_ssl_enabled was false"+from,
			environment,
		)
	case "mysql":
		if tls.CASecret == "" {
			m.note(
				NoteReview,
				"databases."+alias,
				"the mysql-db plugin of the Bash version connected with --ssl-ca, --ssl-cert and "+
					"--ssl-key, and taito_secrets lists no "+cmp.Or(instance, "INSTANCE")+
					"-db-ssl.ca: mysqlTLS needs a CA, so the migration writes none; add mysqlTLS if the "+
					"server requires TLS",
				environment,
			)

			return
		}

		db.MySQLTLS = &tls

		m.noteWith(
			noteDetail{summary: "from the secrets " + joinAnd(secrets), guide: guideDatabases},
			NoteMapped,
			"databases."+alias+".mysqlTLS",
			"from the secrets "+joinAnd(secrets)+", which the mysql-db plugin of the Bash version "+
				"passed as --ssl-ca, --ssl-cert and --ssl-key outside local unless db_"+alias+
				"_proxy_ssl_enabled was false",
			environment,
		)
	}
}

// databaseProxyTarget is the target of kubernetes.targets that the
// Kubernetes proxy of a database names.
func databaseProxyTarget(alias string) string { return "proxy-" + alias }

// databaseProxyNamespace is the namespace of the database proxies that
// the kubectl plugin of the Bash version forwarded.
const databaseProxyNamespace = "db-proxy"

// kubernetesProxy sets the Kubernetes proxy of a database of a remote
// environment with kubernetes_db_proxy_enabled=true: the kubectl plugin
// of the Bash version forwarded db_ALIAS_port to db_ALIAS_real_port, or
// 5432, of the first pod of the namespace db-proxy whose name contains
// db_ALIAS_instance. The Go version finds the pod by a label selector,
// which the migration guesses as app=INSTANCE; the target goes into
// kubernetes.targets with cleanDocument. A database that runs in a
// container of the project is left alone.
func (m *migrator) kubernetesProxy(
	environment, alias string,
	db *Database,
	settings map[string]string,
	plugins []any,
) {
	instance := legacyDatabaseSetting(settings, alias, "instance")

	if !m.cleanMode || environment == LocalEnvironment ||
		settings["kubernetes_db_proxy_enabled"] != "true" ||
		!pluginEnabled(plugins, "kubectl", environment) ||
		!validDNSLabel(settings["taito_namespace"], 63) ||
		slices.Contains(strings.Fields(settings["taito_containers"]), alias) || instance == "" {
		return
	}

	port, err := strconv.Atoi(cmp.Or(legacyDatabaseSetting(settings, alias, "real_port"), "5432"))

	if err != nil || port < 1 || port > 65535 || !ValidName(instance) {
		m.note(
			NoteReview,
			"databases."+alias,
			"db_"+alias+"_instance and db_"+alias+"_real_port cannot form a Kubernetes proxy; "+
				"add proxy.kubernetes by hand",
			environment,
		)

		return
	}

	db.Proxy = &DatabaseProxy{Kubernetes: &KubernetesProxy{
		Target:    databaseProxyTarget(alias),
		Port:      port,
		Namespace: databaseProxyNamespace,
	}}

	if m.consumed != nil {
		for _, name := range []string{"instance", "real_port"} {
			m.consumed["db_"+alias+"_"+name] = true
		}

		m.consumed["kubernetes_db_proxy_enabled"] = true
	}

	if m.proxyInstances == nil {
		m.proxyInstances = map[string]map[string]string{}
	}

	if m.proxyInstances[environment] == nil {
		m.proxyInstances[environment] = map[string]string{}
	}

	m.proxyInstances[environment][alias] = instance

	m.noteWith(
		noteDetail{
			summary: "the pods of namespace " + databaseProxyNamespace + ", by a guessed selector",
			guide:   guideDatabases,
		},
		NoteMapped,
		"databases."+alias+".proxy.kubernetes",
		fmt.Sprintf("from kubernetes_db_proxy_enabled, db_%s_instance and db_%s_real_port: "+
			"port %d of a pod in namespace %s, as the kubectl plugin forwarded it; the plugin "+
			"found the pod by the name %s, and kubernetes.targets.%s guesses its selector",
			alias, alias, port, databaseProxyNamespace, instance, databaseProxyTarget(alias)),
		environment,
	)

	if ip := net.ParseIP(db.Host); (ip == nil || !ip.IsLoopback()) && db.Host != "localhost" {
		m.note(
			NoteReview,
			"databases."+alias,
			"host "+db.Host+" is not this computer, so the database commands connect to it "+
				"without starting the Kubernetes proxy; set host to 127.0.0.1 to connect through the proxy",
			environment,
		)
	}
}

// proxyTargets adds the targets of the Kubernetes proxies of the
// databases to the kubernetes section of an environment, with a guessed
// selector, and the checklist item to check it. Without a kubernetes
// section the proxies cannot be written.
func (m *migrator) proxyTargets(environment string, document map[string]any) {
	instances := m.proxyInstances[environment]

	if len(instances) == 0 {
		return
	}

	kubernetes, _ := document["kubernetes"].(section)
	databases, _ := document["databases"].(map[string]any)

	if kubernetes == nil {
		for alias := range instances {
			if database, ok := databases[alias].(map[string]any); ok {
				delete(database, "proxy")
			}
		}

		m.note(
			NoteReview,
			"databases",
			"kubernetes_db_proxy_enabled is true, and the environment has no kubernetes section: "+
				"add kubernetes and proxy.kubernetes by hand",
			environment,
		)

		return
	}

	targets, _ := kubernetes["targets"].(map[string]any)

	if targets == nil {
		targets = map[string]any{}
		kubernetes["targets"] = targets
	}

	var names []string

	for _, alias := range slices.Sorted(maps.Keys(instances)) {
		target := databaseProxyTarget(alias)
		targets[target] = map[string]any{"selector": "app=" + instances[alias]}
		names = append(names, target)
	}

	m.checklist.add(ChecklistItem{
		ID:    "kubernetes-proxy-targets",
		Kind:  ItemDecide,
		Title: "Check the label selector of the database proxy targets",
		Why: "the kubectl plugin of the Bash version forwarded the first pod of the namespace " +
			databaseProxyNamespace + " whose name contained db_ALIAS_instance; the Go version " +
			"selects the pod by labels, which taito-config.sh does not have, so the migration " +
			"wrote kubernetes.targets." + strings.Join(names, ", kubernetes.targets.") +
			" with the guess app=INSTANCE",
		Do: "Run 'kubectl get pods --show-labels -n " + databaseProxyNamespace + "' and fix the " +
			"selector of each target so that it selects the proxy pod of the database, then run '" +
			cliname.Command + " database proxy --env ENV --plan'.",
		Guide: guideDatabases,
	})
}

// copiedSecrets puts on the checklist the TLS secrets that the Bash
// version copied into the namespace of the environment with a
// copy/NAMESPACE method, when a project file names them: the Go version
// reads them from NAMESPACE and copies nothing, so a pod that mounts the
// copy needs it copied in another way.
func (m *migrator) copiedSecrets(environment string, full map[string]string) {
	if environment == LocalEnvironment || m.usage == nil {
		return
	}

	tlsNames := databaseTLSSecretNames(full)

	var copied []string

	for _, secret := range legacySecrets(environment, full) {
		if tlsNames[secret.name] && strings.HasPrefix(secret.method, "copy/") &&
			m.secretAliases[environment][secret.name] != "" {
			copied = append(copied, secret.name)
		}
	}

	if len(copied) == 0 {
		return
	}

	var uses []Use

	seen := map[Use]bool{}
	add := func(found []Use) {
		for _, use := range found {
			if !seen[use] {
				seen[use] = true
				uses = append(uses, use)
			}
		}
	}

	for _, alias := range strings.Fields(full["taito_databases"]) {
		for _, file := range []string{"ca", "cert", "key"} {
			add(m.usage.reads("db_" + alias + "_ssl_" + file + "_secret"))
		}
	}

	groups := map[string]bool{}

	for _, name := range copied {
		group, _, _ := strings.Cut(name, ".")
		groups[group] = true
	}

	for _, file := range slices.Sorted(maps.Keys(m.usage.files)) {
		scanned := m.usage.files[file]

		if scanned.kind == kindProse {
			continue
		}

		for index, line := range scanned.lines {
			for group := range groups {
				if strings.Contains(line, group) && !scanned.comment[index] {
					add([]Use{{File: file, Line: index + 1, Text: strings.TrimSpace(line)}})
				}
			}
		}
	}

	if len(uses) == 0 {
		return
	}

	slices.SortFunc(uses, func(a, b Use) int {
		return cmp.Or(strings.Compare(a.File, b.File), a.Line-b.Line)
	})

	m.checklist.add(ChecklistItem{
		ID:    "copied-secrets",
		Kind:  ItemDecide,
		Title: "Copy the database certificates into the namespace of each environment",
		Uses:  uses,
		Why: "the Bash version copied " + joinAnd(copied) + " from another namespace into the " +
			"namespace of the environment (copy/NAMESPACE), and these lines name the copy. The Go " +
			"version reads the certificates from the other namespace itself and copies nothing, so " +
			"a pod that mounts the copy no longer gets a new one",
		Do: "If the pods use the copy, keep it up to date in another way, such as with a Terraform " +
			"module or a tool that syncs secrets between namespaces. If nothing uses it, mark this as done.",
		Guide: guideSecrets,
	})
}
