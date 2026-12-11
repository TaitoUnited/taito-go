package project

import "testing"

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
