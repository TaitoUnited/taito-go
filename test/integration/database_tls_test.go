//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/test/testcert"
)

// TestPostgresTLSCertificatesFromSecrets connects to a PostgreSQL server
// that accepts only TLS connections with a client certificate, with the
// CA, the certificate and the key in file secrets of the project.
func TestPostgresTLSCertificatesFromSecrets(t *testing.T) {
	t.Parallel()

	ca := testcert.New(t, "integration-ca", nil)
	server := testcert.New(t, backendHost, &ca)
	client := testcert.New(t, "postgres", &ca)

	certs, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string][]byte{
		"ca.crt":     ca.Cert,
		"server.crt": server.Cert,
		"server.key": server.Key,
		// Only TLS with a client certificate whose name is the user.
		"pg_hba.conf": []byte("local all all trust\nhostssl all all all cert\n"),
	} {
		if err := os.WriteFile(filepath.Join(certs, name), content, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// PostgreSQL wants a key file of its own user that nobody else can read.
	setup := "cp /certs/server.crt /certs/server.key /certs/ca.crt /tmp/ && " +
		"chown postgres /tmp/server.key && chmod 600 /tmp/server.key && " +
		"exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/server.crt " +
		"-c ssl_key_file=/tmp/server.key -c ssl_ca_file=/tmp/ca.crt -c hba_file=/certs/pg_hba.conf"

	network, _ := startBackend(
		t,
		postgresImage,
		[]string{
			"--env", "POSTGRES_PASSWORD=" + databasePassword,
			"--volume", certs + ":/certs:ro",
			"--entrypoint", "sh",
		},
		[]string{"-c", setup},
		"pg_isready",
		"--host",
		"127.0.0.1",
		"--username",
		"postgres",
	)

	p := newProject(t, `version: 1
secrets:
  db-ca: {file: {path: secrets/ca.pem}}
  db-cert: {file: {path: secrets/client.pem}}
  db-key: {file: {path: secrets/client-key.pem}}
databases:
  app:
    dialect: postgres
    host: backend
    name: postgres
    user: postgres
    postgresTLS:
      mode: verify-full
      caSecret: db-ca
      certificateSecret: db-cert
      keySecret: db-key
  plain:
    dialect: postgres
    host: backend
    name: postgres
    user: postgres
`)
	p.write("secrets/ca.pem", string(ca.Cert))
	p.write("secrets/client.pem", string(client.Cert))
	p.write("secrets/client-key.pem", string(client.Key))

	// The temporary directory of taito is in the project, which the tool
	// containers mount.
	temporary := filepath.Join(p.root, "tmp")

	if err := os.MkdirAll(temporary, 0o755); err != nil {
		t.Fatal(err)
	}

	p.setenv("TMPDIR", temporary)
	p.tool("psql", postgresImage, network, "PGSSLMODE", "PGSSLROOTCERT", "PGSSLCERT", "PGSSLKEY")

	got := p.ok("SELECT 'tls=' || ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid();",
		"database", "connect", "app")

	if !strings.Contains(got, "tls=true") {
		t.Fatalf("connection without TLS: %q", got)
	}

	if entries, _ := os.ReadDir(temporary); len(entries) != 0 {
		t.Errorf("left behind in the temporary directory: %v", entries)
	}

	// The server refuses a connection without the certificate.
	if out := p.taito("SELECT 1;", "database", "connect", "plain"); out.code == 0 {
		t.Fatalf("connected without a client certificate: %s", out.stdout)
	}
}
