package project

import (
	"fmt"
	"strings"
	"testing"
)

// An SSH proxy is reached on this computer at the local end of the tunnel,
// by default the port of the database; host and port stay the address of
// the database on the SSH server.
func TestSSHProxyEndpoint(t *testing.T) {
	tunnel := func(port int) *DatabaseProxy {
		return &DatabaseProxy{SSH: &SSHProxy{Server: "deploy@app1.example.com", Port: port}}
	}

	for _, test := range []struct {
		db   Database
		port int
	}{
		{Database{Dialect: "postgres", Host: "127.0.0.1", Proxy: tunnel(6432)}, 6432},
		{Database{Dialect: "postgres", Host: "db.internal", Port: 5433, Proxy: tunnel(0)}, 5433},
		{Database{Dialect: "mysql", Host: "127.0.0.1", Proxy: tunnel(0)}, 3306},
	} {
		if host, port := test.db.ClientEndpoint(); host != LocalAddress || port != test.port {
			t.Errorf("%+v: %s:%d", test.db, host, port)
		}

		if proxy := test.db.RemoteProxy(); proxy != "an SSH tunnel" {
			t.Errorf("remote proxy %q", proxy)
		}
	}
}

func TestSSHDestination(t *testing.T) {
	for server, valid := range map[string]bool{
		"deploy@app1.example.com": true,
		"app1":                    true,
		"prod-bastion_1":          true,
		"deploy@10.0.0.5":         true,
		"deploy@fd00::5":          true,
		"":                        false,
		"-oProxyCommand=evil":     false,
		"deploy@-app1":            false,
		"app1.example.com:2222":   false,
		"ssh://deploy@app1":       false,
		"deploy@app1 extra":       false,
		"@app1":                   false,
		"deploy@":                 false,
	} {
		if ValidSSHDestination(server) != valid {
			t.Errorf("%q: valid %v", server, !valid)
		}
	}
}

func TestSSHProxyValidation(t *testing.T) {
	const base = "version: 1\ndatabases:\n  db:\n    dialect: postgres\n    host: 127.0.0.1\n    name: app\n"

	for proxy, wantError := range map[string]string{
		"{ssh: {server: deploy@app1.example.com, port: 6432}}":                  "",
		"{ssh: {server: app1}}":                                                 "",
		"{ssh: {}}":                                                             "needs an SSH server as [USER@]HOST",
		"{ssh: {server: 'app1:2222'}}":                                          "needs an SSH server as [USER@]HOST",
		"{ssh: {server: '-oProxyCommand=x'}}":                                   "needs an SSH server as [USER@]HOST",
		"{ssh: {server: app1, port: 70000}}":                                    "invalid local port for its SSH proxy",
		"{ssh: {server: app1}, cloudSQL: {project: p, region: r, instance: i}}": "needs exactly one proxy provider",
		"{ssh: {server: app1}, local: {port: 6000}}":                            "needs exactly one proxy provider",
		"{ssh: {server: app1, user: deploy}}":                                   "field user is not allowed here",
	} {
		err := check(base + "    proxy: " + proxy + "\n")

		if wantError == "" && err != nil ||
			wantError != "" && (err == nil || !strings.Contains(err.Error(), wantError)) {
			t.Errorf("%s: error = %v; want %q", proxy, err, wantError)
		}
	}
}

// An environment turns the SSH proxy off with null, or replaces it with
// another provider, as it does a cloudSQL proxy.
func TestSSHProxyOverride(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
databases:
  db:
    dialect: postgres
    host: 127.0.0.1
    name: app
    proxy: {ssh: {server: deploy@app1.example.com, port: 6432}}
environments:
  prod: {}
  local:
    databases:
      db: {host: database, proxy: {ssh: null, local: {port: 6000}}}
  direct:
    databases:
      db: {host: db.example.com, proxy: null}
`))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	for environment, want := range map[string]string{"prod": "127.0.0.1:6432 an SSH tunnel", "local": "127.0.0.1:6000 ", "direct": "db.example.com:5432 "} {
		config, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		db := config.Databases["db"]
		host, port := db.ClientEndpoint()

		if got := fmt.Sprintf("%s:%d %s", host, port, db.RemoteProxy()); got != want {
			t.Errorf("%s: %q, want %q", environment, got, want)
		}
	}
}
