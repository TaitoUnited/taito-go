//go:build e2e

package e2e

import (
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/test/testcert"
)

// databaseManifests are PostgreSQL in the namespace %[1]s, which accepts
// only TLS with a client certificate, and a TCP proxy pod in front of it
// in the namespace %[2]s, as the Bash version had in its namespace
// db-proxy. The proxy pod lacks the selector of the project. %[3]s is the
// base64 data of the secret of the server certificate.
const databaseManifests = `apiVersion: v1
kind: Secret
metadata:
  name: postgres-tls
  namespace: %[1]s
  labels: {taito-e2e: "true"}
data:
%[3]s
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: postgres
  namespace: %[1]s
  labels: {app: postgres, taito-e2e: "true"}
spec:
  selector:
    matchLabels: {app: postgres}
  template:
    metadata:
      labels: {app: postgres, taito-e2e: "true"}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: postgres
          image: postgres:17-alpine
          env:
            - {name: POSTGRES_USER, value: taito_app}
            - {name: POSTGRES_DB, value: taito_e2e}
            - {name: POSTGRES_HOST_AUTH_METHOD, value: trust}
          # PostgreSQL wants a key file of its own user that nobody else
          # can read, and here only TLS with a client certificate whose
          # name is the user.
          command:
            - sh
            - -c
            - >-
              cp /certs/* /tmp/ && chown postgres /tmp/server.key && chmod 600 /tmp/server.key &&
              printf 'local all all trust\nhostssl all all all cert\n' > /tmp/pg_hba.conf &&
              exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/server.crt
              -c ssl_key_file=/tmp/server.key -c ssl_ca_file=/tmp/ca.crt -c hba_file=/tmp/pg_hba.conf
          ports:
            - containerPort: 5432
          readinessProbe:
            exec:
              command: [pg_isready, --host, 127.0.0.1, --username, taito_app]
            periodSeconds: 2
          resources:
            requests: {cpu: 20m, memory: 64Mi}
          volumeMounts:
            - {name: tls, mountPath: /certs, readOnly: true}
      volumes:
        - name: tls
          secret: {secretName: postgres-tls}
---
apiVersion: v1
kind: Service
metadata:
  name: postgres
  namespace: %[1]s
  labels: {taito-e2e: "true"}
spec:
  selector: {app: postgres}
  ports:
    - port: 5432
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: db-proxy
  namespace: %[2]s
  labels: {app: db-proxy, taito-e2e: "true"}
spec:
  selector:
    matchLabels: {app: db-proxy}
  template:
    metadata:
      labels: {app: db-proxy, taito-e2e: "true"}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: proxy
          image: alpine/socat:1.8.0.3
          args:
            - TCP-LISTEN:5432,fork,reuseaddr
            - TCP:postgres.%[1]s.svc.cluster.local:5432
          ports:
            - containerPort: 5432
          # Ready when the service of the database answers, which takes a
          # moment after the database is ready.
          readinessProbe:
            exec:
              command:
                - socat
                - /dev/null
                - TCP:postgres.%[1]s.svc.cluster.local:5432,connect-timeout=2
            periodSeconds: 2
          resources:
            requests: {cpu: 10m, memory: 16Mi}
`

// secretManifest is the Secret %[1]s in the namespace %[2]s with the base64
// data %[3]s.
const secretManifest = `apiVersion: v1
kind: Secret
metadata:
  name: %[1]s
  namespace: %[2]s
  labels: {taito-e2e: "true"}
data:
%[3]s
`

// secretData returns the data lines of a Secret manifest.
func secretData(values map[string][]byte) string {
	keys := make([]string, 0, len(values))

	for key := range values {
		keys = append(keys, key)
	}

	slices.Sort(keys)

	var lines []string

	for _, key := range keys {
		lines = append(lines, "  "+key+": "+base64.StdEncoding.EncodeToString(values[key]))
	}

	return strings.Join(lines, "\n")
}

// TestKubernetesDatabaseProxy reaches PostgreSQL that accepts only TLS
// with a client certificate through a TCP proxy pod in a namespace of its
// own, with the certificates in a Kubernetes secret of another namespace,
// which secretDefaults names: testdata/gke-database.
func TestKubernetesDatabaseProxy(t *testing.T) {
	box := newCluster(t, "gke-database")

	env := fmt.Sprintf("pr-%d", time.Now().Unix()%100000)
	namespace := "taito-e2e-" + env
	common, proxy, db := namespace+"-common", namespace+"-proxy", namespace+"-db"

	t.Logf("environment %s, namespaces %s, %s, %s and %s", env, namespace, common, proxy, db)

	for _, name := range []string{namespace, common, proxy, db} {
		box.namespace(t, name)
	}

	// Taito writes the certificates into the temporary directory, which
	// the tool containers get at the same path.
	temporary, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	box.env = append(box.env, "TMPDIR="+temporary)

	ca := testcert.New(t, "taito-e2e-ca", nil)
	server := testcert.New(t, "postgres."+db+".svc", &ca)
	client := testcert.New(t, "taito_app", &ca)

	apply := func(manifest string) {
		t.Helper()

		if out, err := box.kubectlInput(manifest, "apply", "--filename", "-"); err != nil {
			t.Fatalf("apply the manifests: %v\n%s", err, tail(out, 20))
		}
	}

	apply(fmt.Sprintf(secretManifest, "common-db-ssl", common, secretData(map[string][]byte{
		"ca": ca.Cert, "cert": client.Cert, "key": client.Key,
	})))
	apply(fmt.Sprintf(databaseManifests, db, proxy, secretData(map[string][]byte{
		"ca.crt": ca.Cert, "server.crt": server.Cert, "server.key": server.Key,
	})))

	started := time.Now()

	for _, rollout := range [][2]string{{db, "deployment/postgres"}, {proxy, "deployment/db-proxy"}} {
		if out, err := box.kubectl(
			"rollout", "status", rollout[1], "--namespace", rollout[0], "--timeout", "5m",
		); err != nil {
			pods, _ := box.kubectl("get", "pods", "--namespace", rollout[0], "--output", "wide")
			t.Fatalf("%s is not ready: %v\n%s\n%s", rollout[1], err, tail(out, 10), pods)
		}
	}

	t.Logf("the database and the proxy were ready in %s", time.Since(started).Round(time.Second))

	connect := func(alias, query string) (string, error) {
		return box.run(box.binary, "database", "connect", "--env", env, alias, "--", "-c", query)
	}

	t.Run("the plan reads no secret", func(t *testing.T) {
		// Without a kubeconfig, a command that reached the cluster fails.
		plan := *box.sandbox
		plan.env = append(slices.Clone(box.env), "KUBECONFIG="+filepath.Join(temporary, "none"))

		for _, args := range [][]string{
			{"database", "connect", "--env", env, "--plan", "app"},
			{"database", "migrate", "deploy", "--env", env, "--plan", "app"},
		} {
			out, err := plan.run(box.binary, args...)

			if err != nil {
				t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, tail(out, 20))
			}

			for _, want := range []string{
				"PGSSLROOTCERT=TEMPORARY_DIRECTORY/", "PGSSLKEY=***", "namespace " + proxy,
			} {
				if !strings.Contains(out, want) {
					t.Errorf("%s does not show %q:\n%s", strings.Join(args, " "), want, out)
				}
			}

			if strings.Contains(out, "PRIVATE KEY") || strings.Contains(out, "CERTIFICATE") {
				t.Errorf("%s printed a certificate", strings.Join(args, " "))
			}
		}
	})

	t.Run("connect uses the client certificate of the other namespace", func(t *testing.T) {
		query := "SELECT 'tls=' || ssl || ',dn=' || client_dn FROM pg_stat_ssl " +
			"WHERE pid = pg_backend_pid()"
		out, err := connect("app", query)

		if err != nil || !strings.Contains(out, "tls=t,dn=/CN=taito_app") &&
			!strings.Contains(out, "tls=true,dn=/CN=taito_app") {
			t.Errorf("connect: %v\n%s", err, tail(out, 20))
		}
	})

	t.Run("migrate deploy runs Sqitch through the proxy", func(t *testing.T) {
		out := box.taito("database", "migrate", "deploy", "--env", env, "app")

		if !strings.Contains(out, "+ greeting") || !strings.Contains(out, "ok") {
			t.Errorf("Sqitch did not deploy the change:\n%s", tail(out, 20))
		}

		if out, err := connect("app", "SELECT 'text=' || text FROM greeting"); err != nil ||
			!strings.Contains(out, "text=migrated through the proxy") {
			t.Errorf("the row of the migration: %v\n%s", err, tail(out, 20))
		}

		if out := box.taito(
			"database", "migrate", "status", "--env", env, "app",
		); !strings.Contains(out, "Nothing to deploy") {
			t.Errorf("status after the deploy:\n%s", tail(out, 20))
		}
	})

	t.Run("dump, import and restore go through the proxy", func(t *testing.T) {
		dump := filepath.Join(box.directory, "dump.sql")
		box.taito("database", "dump", "--env", env, "app", dump)

		if data, err := os.ReadFile(dump); err != nil ||
			!strings.Contains(string(data), "migrated through the proxy") {
			t.Fatalf("the dump lacks the row of the migration: %v", err)
		}

		archive := filepath.Join(box.directory, "greeting.dump")
		box.taito("database", "dump", "--env", env, "app", archive,
			"--", "--format=custom", "--table=greeting")

		drop := filepath.Join(box.directory, "drop.sql")

		if err := os.WriteFile(drop, []byte("DROP TABLE greeting;\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		if out := box.taito(
			"database",
			"import",
			"--env",
			env,
			"--yes",
			"app",
			drop,
		); !strings.Contains(
			out,
			"DROP TABLE",
		) {
			t.Errorf("import:\n%s", tail(out, 10))
		}

		if out, err := connect("app", "SELECT text FROM greeting"); err == nil {
			t.Fatalf("the table is still there:\n%s", tail(out, 10))
		}

		box.taito("database", "restore", "--env", env, "--yes", "app", archive)

		if out, err := connect("app", "SELECT 'text=' || text FROM greeting"); err != nil ||
			!strings.Contains(out, "text=migrated through the proxy") {
			t.Errorf("the restored row: %v\n%s", err, tail(out, 10))
		}
	})

	t.Run("status lists the sessions of the database", func(t *testing.T) {
		if out := box.taito("database", "status", "--env", env, "app"); !strings.Contains(
			out, "taito_app",
		) {
			t.Errorf("status:\n%s", tail(out, 20))
		}
	})

	t.Run("the server refuses a connection without the certificate", func(t *testing.T) {
		if out, err := connect("no-certificate", "SELECT 1"); err == nil ||
			!strings.Contains(out, "certificate") {
			t.Errorf("connected without a client certificate: %v\n%s", err, tail(out, 20))
		}
	})

	// The forward ends at 127.0.0.1, and the server certificate has the
	// name of the service: verify-ca checks the CA, and verify-full also the
	// name, which differs.
	t.Run("verify-ca works through the forward and verify-full does not", func(t *testing.T) {
		if out, err := connect("verify-ca", "SELECT 'verified'"); err != nil ||
			!strings.Contains(out, "verified") {
			t.Errorf("verify-ca: %v\n%s", err, tail(out, 20))
		}

		if out, err := connect("verify-full", "SELECT 'verified'"); err == nil ||
			!strings.Contains(out, "does not match host name") {
			t.Errorf("verify-full: %v\n%s", err, tail(out, 20))
		}
	})

	t.Run("secret commands refuse the secret of the other namespace", func(t *testing.T) {
		for _, args := range [][]string{
			{"secret", "write", "--env", env, "db-ca"},
			{"secret", "generate", "--env", env, "db-ca"},
			{"secret", "remove", "--env", env, "--yes", "db-ca"},
		} {
			out, err := box.runInput("changed", box.binary, args...)

			if err == nil || !strings.Contains(out, "which Taito only reads") {
				t.Errorf("%s: %v\n%s", strings.Join(args, " "), err, tail(out, 10))
			}
		}

		// Every secret of the environment, as environment destroy
		// --secrets removes them, leaves them out.
		if out, err := box.run(box.binary, "secret", "remove", "--env", env, "--all",
			"--yes"); err != nil || !strings.Contains(out, `Kept secret "db-ca"`) {
			t.Errorf("secret remove --all: %v\n%s", err, tail(out, 10))
		}

		out, err := box.kubectl("get", "secret", "common-db-ssl", "--namespace", common,
			"--output", "jsonpath={.data.ca}")

		if err != nil || strings.TrimSpace(out) != base64.StdEncoding.EncodeToString(ca.Cert) {
			t.Errorf("the secret changed or cannot be read: %v", err)
		}
	})

	t.Run("nothing is left behind", func(t *testing.T) {
		if entries, _ := os.ReadDir(temporary); len(entries) != 0 {
			var names []string

			for _, entry := range entries {
				names = append(names, entry.Name())
			}

			t.Errorf("left in the temporary directory: %v", names)
		}

		for _, port := range []string{"25432", "25433", "25434", "25435"} {
			if conn, err := net.DialTimeout(
				"tcp", "127.0.0.1:"+port, time.Second,
			); err == nil {
				_ = conn.Close()

				t.Errorf("port %s is still open", port)
			}
		}

		if out, _ := box.run(
			"docker", "ps", "--filter", "ancestor="+box.image, "--format", "{{.Command}}",
		); strings.Contains(out, "port-forward") {
			t.Errorf("a port-forward container is still running:\n%s", out)
		}
	})
}
