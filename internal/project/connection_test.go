package project

import (
	"strings"
	"testing"
)

// A database with a local proxy is reached on this computer at its
// published port, by default the port of the database; host stays the
// address inside the network of the database.
func TestClientEndpoint(t *testing.T) {
	for _, test := range []struct {
		db   Database
		host string
		port int
	}{
		{Database{Dialect: "postgres", Host: "db"}, "db", 5432},
		{Database{Dialect: "mysql", Host: "db", Port: 3307}, "db", 3307},
		{Database{Dialect: "postgres", Host: "db", Port: 5433, Proxy: &DatabaseProxy{Local: &LocalProxy{Port: 7680}}}, LocalAddress, 7680},
		{Database{Dialect: "postgres", Host: "db", Port: 5433, Proxy: &DatabaseProxy{Local: &LocalProxy{}}}, LocalAddress, 5433},
		{Database{Dialect: "postgres", Host: "127.0.0.1", Port: 5001, Proxy: &DatabaseProxy{Kubernetes: &KubernetesProxy{Target: "db", Port: 5432}}}, "127.0.0.1", 5001},
	} {
		if host, port := test.db.ClientEndpoint(); host != test.host || port != test.port {
			t.Errorf("%+v: %s:%d", test.db, host, port)
		}
	}
}

// The lifecycle commands run as user, then the manager, then the user of
// the other commands. In local, a manager without a password setting gives
// way to the user of the other commands.
func TestLifecycleUser(t *testing.T) {
	managed := DatabaseRole{User: "mgr", PasswordSecret: "db-mgr.password"}

	for _, test := range []struct {
		db          Database
		remote      string
		local       string
		description string
	}{
		{Database{Name: "n", User: "u", Roles: DatabaseRoles{Manager: DatabaseRole{User: "mgr"}}}, "u", "u", "explicit user"},
		{Database{Name: "n", Roles: DatabaseRoles{Default: DatabaseRole{User: "app"}, Manager: DatabaseRole{User: "mgr"}}}, "mgr", "app", "unmanaged manager"},
		{Database{Name: "n", Roles: DatabaseRoles{Default: DatabaseRole{User: "app"}, Manager: managed}}, "mgr", "mgr", "managed manager"},
		{Database{Name: "n", Roles: DatabaseRoles{Default: DatabaseRole{User: "app"}, Manager: DatabaseRole{User: "mgr", ConnectPasswordEnv: "MGR"}}}, "mgr", "mgr", "manager with a connect password"},
		{Database{Name: "n", Roles: DatabaseRoles{Manager: DatabaseRole{User: "mgr"}}}, "mgr", "mgr", "manager only"},
		{Database{Name: "n", Roles: DatabaseRoles{Default: DatabaseRole{User: "app"}}}, "app", "app", "default only"},
		{Database{Name: "n"}, "n", "n", "no users"},
	} {
		if user := test.db.LifecycleUser("dev"); user != test.remote {
			t.Errorf("%s in dev: %s, want %s", test.description, user, test.remote)
		}

		if user := test.db.LifecycleUser(LocalEnvironment); user != test.local {
			t.Errorf("%s in local: %s, want %s", test.description, user, test.local)
		}
	}
}

func TestConnectPasswordSettings(t *testing.T) {
	secrets := map[string]Secret{"mgr": {File: &FileSecret{Path: "secrets/mgr"}}}
	db := Database{Dialect: "postgres", Host: "db", Name: "n"}

	for setting, roles := range map[string]DatabaseRoles{
		"":                                 {Manager: DatabaseRole{User: "mgr", ConnectPasswordSecret: "mgr"}},
		"sets both a password and":         {Manager: DatabaseRole{User: "mgr", PasswordEnv: "A", ConnectPasswordEnv: "B"}},
		"needs a configured roles.manager": {Manager: DatabaseRole{User: "mgr", ConnectPasswordSecret: "missing"}},
		"needs roles.viewer.user with its": {Viewer: DatabaseRole{ConnectPasswordEnv: "V"}},
	} {
		db.Roles = roles
		err := db.validate("app", secrets)

		if setting == "" && err != nil ||
			setting != "" && (err == nil || !strings.Contains(err.Error(), setting)) {
			t.Errorf("%+v: %v", roles, err)
		}
	}

	role, found := Database{
		Roles: DatabaseRoles{Viewer: DatabaseRole{User: "v", ConnectPasswordEnv: "V"}},
	}.Role(
		"v",
	)

	if env, _ := role.Password(); !found || env != "V" {
		t.Errorf("role: %+v %t", role, found)
	}
}

func TestDatabaseLocale(t *testing.T) {
	for _, test := range []struct {
		dialect, locale, want string
	}{
		{"postgres", "", ""},
		{"postgres", "fi_FI.UTF-8", ""},
		{"postgres", "de_DE@euro", ""},
		{"postgres", "C' TEMPLATE template1", `invalid locale "C' TEMPLATE template1"`},
		{"postgres", "fi_FI UTF-8", "invalid locale"},
		{"mysql", "fi_FI.UTF-8", "can only set locale for PostgreSQL"},
	} {
		err := Database{
			Dialect: test.dialect, Host: "db", Name: "n", Locale: test.locale,
		}.validate("app", nil)

		if test.want == "" && err != nil ||
			test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)) {
			t.Errorf("%s %q: %v", test.dialect, test.locale, err)
		}
	}
}
