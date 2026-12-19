package project

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseLinkURLs(t *testing.T) {
	entries := ParseLinkURLs(
		"\n  \n  * app[:ENV]=https://a.example Web  app (:ENV)\n* logs:ENV#log=https://l.example * git=git@x:y\nnoise\n",
	)
	want := []LinkEntry{
		{
			Prototype:   "app[:ENV]",
			Label:       "app[:ENV]",
			URL:         "https://a.example",
			Description: "Web app (:ENV)",
		},
		{Prototype: "logs:ENV", Label: "log", URL: "https://l.example"},
		{Prototype: "git", Label: "git", URL: "git@x:y"},
		{Prototype: "noise", Label: "noise"},
	}

	if !reflect.DeepEqual(entries, want) {
		t.Fatalf("entries %+v", entries)
	}

	for prototype, command := range map[string]string{"app[:ENV]": "app", "logs:ENV": "logs", "git": "git", "app-admin": "app-admin"} {
		if got := (LinkEntry{Prototype: prototype}).Command(); got != command {
			t.Errorf("%s: command %q", prototype, got)
		}
	}
}

// TestLinksFromURLs converts link_urls to links and back, which gives the
// same entries in name order, an entry a line.
func TestLinksFromURLs(t *testing.T) {
	text := "\n    \n  * client[:ENV]=https://c.example/x?a=1&b=2 Web  GUI (:ENV)\n\n      * logs:ENV=https://l.example Logs\n" +
		"  * admin[:ENV]#administration=https://c.example/admin\n  * git=https://github.com/acme/orders Git repository\n    "
	links, problem := linksFromURLs(text)
	want := map[string]Link{
		"client": {
			URL:         "https://c.example/x?a=1&b=2",
			Description: "Web GUI (:ENV)",
		},
		"logs":  {URL: "https://l.example", Description: "Logs", EnvSuffix: "required"},
		"admin": {URL: "https://c.example/admin"},
		"git":   {URL: "https://github.com/acme/orders", Description: "Git repository"},
	}

	if problem != "" || !reflect.DeepEqual(links, want) {
		t.Fatalf("links %+v, %q", links, problem)
	}

	exported := linkURLs(links)

	// The label and the [:ENV] of the Bash version, which no command reads,
	// are not kept.
	if exported != "* admin=https://c.example/admin\n* client=https://c.example/x?a=1&b=2 Web GUI (:ENV)\n"+
		"* git=https://github.com/acme/orders Git repository\n* logs:ENV=https://l.example Logs" {
		t.Errorf("link_urls %q", exported)
	}

	// The comparison is with the original after the same conversion, which
	// also drops the placeholder of a description.
	exported = strings.Replace(exported, " (:ENV)", "", 1)

	if !sameLinkURLs(exported, text) ||
		sameLinkURLs(strings.Replace(exported, "Logs", "Log", 1), text) ||
		sameLinkURLs(strings.Replace(exported, "logs:ENV", "logs", 1), text) {
		t.Error("sameLinkURLs does not compare the entries")
	}

	for value, want := range map[string]string{
		"* a=https://a.example\n* a[:ENV]=https://b.example": "more than one",
		"* a[x]=https://a.example":                           "is not NAME",
		"* git=git@example.com:repo":                         "not a link of taito.yaml",
		"* a=https://a.example *":                            "",
		"words without equals":                               "not a link of taito.yaml",
		" \n ":                                               "no entries",
	} {
		if _, problem := linksFromURLs(
			value,
		); !strings.Contains(problem, want) ||
			(want == "") != (problem == "") {
			t.Errorf("%q: problem %q, want %q", value, problem, want)
		}
	}
}

func TestLinkValidation(t *testing.T) {
	for config, want := range map[string]string{
		"links: {a: {url: 'https://a.example', envSuffix: always}}":    "set envSuffix to required",
		"links: {a: {url: 'https://a.example', envSuffix: optional}}":  "set envSuffix to required",
		"links: {a: {url: 'https://a.example/x y'}}":                   "absolute HTTP or HTTPS URL",
		"links: {a: {url: 'https://a.example', description: 'a * b'}}": "",
	} {
		err := check("version: 1\n" + config)

		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", config, err, want)
		}
	}
}

func TestDatabaseValidation(t *testing.T) {
	base := "version: 1\ndatabases: {main: {dialect: postgres, host: h, name: n, "

	for fields, want := range map[string]string{
		"roles: {app: {user: a}}}}":            "",
		"roles: {app: {user: a, secret: s}}}}": "field secret is not allowed here",
		"ssl: {enabled: true}}}":               "field ssl is not allowed here",
		"realHost: 10.0.0.3}}":                 "field realHost is not allowed here",
		"roles: {owner: {user: a}}}}":          "field owner is not allowed here",
		"roles: {app: {user: 'a b'}}}}":        "without whitespace",
		"port: 70000}}":                        "TCP ports",
		"roles: {manager: {user: m, passwordEnv: M}, app: {user: a, passwordEnv: A}}, masterUser: root, masterPasswordEnv: R}}": "",
		"roles: {manager: {passwordEnv: M}}}}":                                          "needs roles.manager.user",
		"roles: {manager: {user: m, passwordEnv: 1M}}}}":                                "invalid roles.manager.passwordEnv variable",
		"roles: {manager: {user: m, passwordSecret: none}}}}":                           "needs a configured roles.manager.passwordSecret",
		"roles: {app: {user: a, passwordEnv: A}}}}":                                     "needs a password for roles.manager",
		"roles: {manager: {user: m, passwordEnv: M}, app: {user: m, passwordEnv: A}}}}": "a user of its own for roles.app",
		"roles: {manager: {user: m, passwordEnv: M}}, masterUser: m}}":                  "a user of its own for roles.manager",
		"roles: {default: {user: d, passwordEnv: D}}}}":                                 "cannot set a password for roles.default",
		"masterPasswordEnv: R}}":                                                        "needs masterUser",
		"masterUser: root, masterPasswordSecret: none}}":                                "needs a configured masterPasswordSecret",
	} {
		err := check(base + fields)

		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", fields, err, want)
		}
	}
}

// TestDatabaseTLSValidation takes each TLS file from a path or a secret
// of secrets, never both.
func TestDatabaseTLSValidation(t *testing.T) {
	const secrets = "secrets: {ca: {file: {path: s/ca}}, cert: {file: {path: s/cert}}, key: {file: {path: s/key}}}\n"

	postgres := func(tls string) string {
		return "version: 1\n" + secrets +
			"databases: {main: {dialect: postgres, host: h, name: n, postgresTLS: {mode: verify-ca, " + tls + "}}}\n"
	}
	mysql := func(tls string) string {
		return "version: 1\n" + secrets +
			"databases: {main: {dialect: mysql, host: h, name: n, mysqlTLS: {" + tls + "}}}\n"
	}

	for config, want := range map[string]string{
		postgres("caSecret: ca, certificateSecret: cert, keySecret: key"):   "",
		postgres("ca: ca.pem, certificateSecret: cert, key: key.pem"):       "",
		postgres("ca: ca.pem, caSecret: ca"):                                "sets both postgresTLS.ca and postgresTLS.caSecret",
		postgres("certificate: c.pem, certificateSecret: cert, key: k.pem"): "sets both postgresTLS.certificate and postgresTLS.certificateSecret",
		postgres("certificateSecret: cert, key: k.pem, keySecret: key"):     "sets both postgresTLS.key and postgresTLS.keySecret",
		postgres("caSecret: missing"):                                       `names secret "missing" in postgresTLS.caSecret, which secrets does not configure`,
		postgres("certificateSecret: cert"):                                 "needs valid PostgreSQL TLS paths",
		postgres("keySecret: key"):                                          "needs valid PostgreSQL TLS paths",
		mysql("caSecret: ca"):                                               "",
		mysql("caSecret: ca, certificateSecret: cert, keySecret: key"):      "",
		mysql("certificateSecret: cert, keySecret: key"):                    "needs a relative CA path or a caSecret",
		mysql("caSecret: ca, keySecret: nope, certificate: c.pem"):          `names secret "nope" in mysqlTLS.keySecret`,
	} {
		err := check(config)

		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", config, err, want)
		}
	}
}

// TestKubernetesNamespaceValidation checks the namespace of a Kubernetes
// secret and of a Kubernetes database proxy.
func TestKubernetesNamespaceValidation(t *testing.T) {
	const kubernetes = "version: 1\nkubernetes: {context: c, namespace: ns, targets: {proxy: {selector: app=proxy}}}\n"

	for config, want := range map[string]string{
		kubernetes + "secrets: {s: {kubernetes: {name: n, key: k, namespace: db-proxy}}}\n":                                                                   "",
		kubernetes + "secrets: {s: {kubernetes: {name: n, key: k, namespace: Db_Proxy}}}\n":                                                                   "namespace",
		kubernetes + "secretDefaults: {store: kubernetes, kubernetes: {name: n, key: '${secret.name}', namespace: db-proxy}}\nsecrets: {s: {}}\n":             "",
		kubernetes + "databases: {d: {dialect: postgres, host: 127.0.0.1, name: n, proxy: {kubernetes: {target: proxy, port: 5432, namespace: db-proxy}}}}\n": "",
		kubernetes + "databases: {d: {dialect: postgres, host: 127.0.0.1, name: n, proxy: {kubernetes: {target: proxy, port: 5432, namespace: -x}}}}\n":       "namespace",
	} {
		err := check(config)

		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", config, err, want)
		}
	}
}

// TestLinkURLsLeaveOutStars leaves the links that link_urls cannot hold
// out of it; taito.yaml without a legacy section may have them.
func TestLinkURLsLeaveOutStars(t *testing.T) {
	links := map[string]Link{
		"a": {URL: "https://a.example", Description: "a * b"},
		"b": {URL: "https://b.example/*"},
		"c": {URL: "https://c.example"},
	}

	if got := linkURLs(links); got != "* c=https://c.example" {
		t.Errorf("link_urls %q", got)
	}
}

// TestBashVariablesOfDatabasesAndLinks exports the optional database
// settings only when they are set, and the links as link_urls in place of
// legacy.variables.
func TestBashVariablesOfDatabasesAndLinks(t *testing.T) {
	enabled := true
	config := Effective{
		Version: 1,
		bash: &bashSettings{
			Variables: map[string]string{
				"link_urls":           "* old=https://old.example",
				"db_main_ssl_enabled": "yes",
			},
		},
		Databases: map[string]Database{
			"main": {Dialect: "postgres", Host: "h", Name: "n", User: "u"},
			"roles": {
				Dialect: "mysql",
				Host:    "h",
				Port:    3307,
				Name:    "r",
				Create:  &enabled,
				Roles:   DatabaseRoles{Default: DatabaseRole{User: "d"}},
			},
		},
		Links: map[string]Link{
			"b": {URL: "https://b.example", Description: "B\n  link", EnvSuffix: "required"},
			"a": {URL: "https://a.example"},
		},
	}
	variables, err := config.bashVariables(nil)

	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"db_main_type": "pg", "db_main_port": "5432", "db_main_username": "u", "db_main_default_username": "u", "db_main_ssl_enabled": "yes",
		"db_roles_type": "mysql", "db_roles_port": "3307",
		"db_roles_create": "true", "db_roles_default_username": "d",
		"taito_databases": "main roles", "link_urls": "* a=https://a.example\n* b:ENV=https://b.example B link",
	} {
		if variables[name] != want {
			t.Errorf("%s = %q, want %q", name, variables[name], want)
		}
	}

	for _, name := range []string{"db_roles_username", "db_roles_ssl_enabled", "db_roles_real_host", "db_roles_app_username", "db_main_instance", "db_roles_external_port"} {
		if value, found := variables[name]; found {
			t.Errorf("%s = %q is exported", name, value)
		}
	}
}

// TestDatabaseAliasesOfBash rejects a database alias that no db_ALIAS_
// setting can name with a legacy section, and leaves the database out of
// the settings of the Bash runtime without one.
func TestDatabaseAliasesOfBash(t *testing.T) {
	databases := "databases:\n  main-db: {dialect: postgres, host: h, name: n}\n  main: {dialect: postgres, host: h, name: m}\n"

	if err := checkDraft(
		"version: 1\nlegacy: {}\n" + databases,
	); err == nil ||
		!strings.Contains(
			err.Error(),
			`taito.yaml:4:3: database alias "main-db" cannot contain - or .`,
		) {
		t.Errorf("with a legacy section: error %v", err)
	}

	file, err := parseConfig([]byte("version: 1\n" + databases))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	variables, err := config.bashVariables(nil)

	if err != nil {
		t.Fatal(err)
	}

	if variables["taito_databases"] != "main" || variables["db_main_name"] != "m" {
		t.Errorf("variables %v", variables)
	}
}
