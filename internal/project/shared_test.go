package project

import "testing"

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
		if ref := config.Secrets[alias]; ref.Inherited != want.inherited || ref.SharedWith != want.shared {
			t.Errorf("secret %s: inherited %t, shared with %q", alias, ref.Inherited, ref.SharedWith)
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

	if !(Database{Host: "127.0.0.1", Proxy: &DatabaseProxy{SSH: &SSHProxy{Server: "bastion"}}}).Remote() {
		t.Error("a database behind an SSH tunnel is local")
	}
}
