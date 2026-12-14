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
			EnvSuffix:   "optional",
		},
		"logs":  {URL: "https://l.example", Description: "Logs", EnvSuffix: "required"},
		"admin": {URL: "https://c.example/admin", Label: "administration", EnvSuffix: "optional"},
		"git":   {URL: "https://github.com/acme/orders", Description: "Git repository"},
	}

	if problem != "" || !reflect.DeepEqual(links, want) {
		t.Fatalf("links %+v, %q", links, problem)
	}

	exported := linkURLs(links)

	if exported != "* admin[:ENV]#administration=https://c.example/admin\n* client[:ENV]=https://c.example/x?a=1&b=2 Web GUI (:ENV)\n"+
		"* git=https://github.com/acme/orders Git repository\n* logs:ENV=https://l.example Logs" {
		t.Errorf("link_urls %q", exported)
	}

	if !SameLinkURLs(text, exported) ||
		SameLinkURLs(text, strings.Replace(exported, "Logs", "Log", 1)) {
		t.Error("SameLinkURLs does not compare the entries")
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
		"links: {a: {url: 'https://a.example', envSuffix: always}}":                "set envSuffix to optional or required",
		"links: {a: {url: 'https://a.example', label: 'two words'}}":               "use a label without whitespace",
		"links: {a: {url: 'https://a.example/x y'}}":                               "absolute HTTP or HTTPS URL",
		"links: {a: {url: 'https://a.example', description: 'a * b'}}":             "",
		"links: {a: {url: 'https://a.example', description: 'a * b'}}\nlegacy: {}": "cannot contain *",
	} {
		err := check("version: 1\n" + config)

		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", config, err, want)
		}
	}
}

// TestBashVariablesOfDatabasesAndLinks exports the optional database
// settings only when they are set, and the links as link_urls in place of
// legacy.variables.
func TestBashVariablesOfDatabasesAndLinks(t *testing.T) {
	enabled := true
	config := Effective{
		Version: 1,
		Legacy: &LegacyConfig{
			Variables: map[string]string{
				"link_urls":           "* old=https://old.example",
				"db_main_ssl_enabled": "yes",
			},
		},
		Databases: map[string]Database{
			"main": {Dialect: "postgres", Host: "h", Name: "n", User: "u"},
			"roles": {
				Dialect:            "mysql",
				Host:               "h",
				Port:               3307,
				Name:               "r",
				RealHost:           "10.0.0.3",
				RealPort:           3306,
				MasterPasswordHint: "${hint}",
				Create:             &enabled,
				Roles: DatabaseRoles{
					Default: DatabaseRole{User: "d", Secret: "r-db-mgr.password"},
					Viewer:  DatabaseRole{Suffix: "_v"},
				},
				SSL: DatabaseSSL{Proxy: &enabled},
			},
		},
		Links: map[string]Link{
			"b": {URL: "https://b.example", Description: "B\n  link", EnvSuffix: "required"},
			"a": {URL: "https://a.example", Label: "A"},
		},
	}
	variables, err := config.BashVariables(nil)

	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{
		"db_main_type": "pg", "db_main_port": "5432", "db_main_username": "u", "db_main_default_username": "u", "db_main_ssl_enabled": "yes",
		"db_roles_type": "mysql", "db_roles_port": "3307", "db_roles_real_host": "10.0.0.3", "db_roles_real_port": "3306",
		"db_roles_master_password_hint": "${hint}", "db_roles_create": "true", "db_roles_default_username": "d",
		"db_roles_default_secret": "r-db-mgr.password", "db_roles_viewer_user_suffix": "_v", "db_roles_proxy_ssl_enabled": "true",
		"taito_databases": "main roles", "link_urls": "* a#A=https://a.example\n* b:ENV=https://b.example B link",
	} {
		if variables[name] != want {
			t.Errorf("%s = %q, want %q", name, variables[name], want)
		}
	}

	for _, name := range []string{"db_roles_username", "db_roles_ssl_enabled", "db_roles_app_username", "db_main_instance", "db_roles_external_port"} {
		if value, found := variables[name]; found {
			t.Errorf("%s = %q is exported", name, value)
		}
	}
}

func TestDatabaseValidation(t *testing.T) {
	base := "version: 1\ndatabases: {main: {dialect: postgres, host: h, name: n, "

	for fields, want := range map[string]string{
		"roles: {app: {user: a, secret: s, suffix: _a}}, ssl: {enabled: true}}}": "",
		"roles: {owner: {user: a}}}}":                                            "field owner is not allowed here",
		"roles: {app: {user: 'a b'}}}}":                                          "without whitespace",
		"realPort: 70000}}":                                                      "TCP ports",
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
		"ssl: {enabled: maybe}}}":                                                       "cannot unmarshal",
	} {
		err := check(base + fields)

		if (want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %q", fields, err, want)
		}
	}
}

// TestDatabaseAliasesOfBash rejects a database alias that no db_ALIAS_
// setting can name with a legacy section, and leaves the database out of
// the settings of the Bash runtime without one.
func TestDatabaseAliasesOfBash(t *testing.T) {
	databases := "databases:\n  main-db: {dialect: postgres, host: h, name: n}\n  main: {dialect: postgres, host: h, name: m}\n"

	if err := check(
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

	config.Legacy = &LegacyConfig{}
	variables, err := config.BashVariables(nil)

	if err != nil {
		t.Fatal(err)
	}

	if variables["taito_databases"] != "main" || variables["db_main_name"] != "m" {
		t.Errorf("variables %v", variables)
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
