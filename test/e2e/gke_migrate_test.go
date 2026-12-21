//go:build e2e

package e2e

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/test/testcert"
)

// The namespaces of the migrated project of testdata/bash-gke: the names
// that its configuration and the migration give them, and one for the
// database server, which stands in for Cloud SQL.
const (
	bashGKENamespace = "e2e-gke-dev"
	bashGKECommon    = "common"
	bashGKEProxy     = "db-proxy"
	bashGKEDatabase  = "e2e-gke-db"
)

// bashGKEManifests are PostgreSQL in the namespace e2e-gke-db, which takes
// a password and a client certificate signed by the CA, and the TCP proxy
// pod of the namespace db-proxy in front of it, whose name contains the
// instance, as the kubectl plugin of the Bash version found it. %[1]s is
// the data of the secret of the server certificate and %[2]s that of the
// secret with the password of the master user.
const bashGKEManifests = `apiVersion: v1
kind: Secret
metadata:
  name: postgres-tls
  namespace: e2e-gke-db
  labels: {taito-e2e: "true"}
data:
%[1]s
---
apiVersion: v1
kind: Secret
metadata:
  name: postgres-master
  namespace: e2e-gke-db
  labels: {taito-e2e: "true"}
data:
%[2]s
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: postgres
  namespace: e2e-gke-db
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
            - name: POSTGRES_PASSWORD
              valueFrom:
                secretKeyRef: {name: postgres-master, key: password}
          command:
            - sh
            - -c
            - >-
              cp /certs/* /tmp/ && chown postgres /tmp/server.key && chmod 600 /tmp/server.key &&
              printf 'local all all trust\nhostssl all all all scram-sha-256 clientcert=verify-ca\n'
              > /tmp/pg_hba.conf &&
              exec docker-entrypoint.sh postgres -c ssl=on -c ssl_cert_file=/tmp/server.crt
              -c ssl_key_file=/tmp/server.key -c ssl_ca_file=/tmp/ca.crt -c hba_file=/tmp/pg_hba.conf
          ports:
            - containerPort: 5432
          readinessProbe:
            exec:
              command: [pg_isready, --host, 127.0.0.1, --username, postgres]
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
  namespace: e2e-gke-db
  labels: {taito-e2e: "true"}
spec:
  selector: {app: postgres}
  ports:
    - port: 5432
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: e2e-gke-postgres-db-proxy
  namespace: db-proxy
  labels: {app.kubernetes.io/name: e2e-gke-postgres-db-proxy, taito-e2e: "true"}
spec:
  selector:
    matchLabels: {app.kubernetes.io/name: e2e-gke-postgres-db-proxy}
  template:
    metadata:
      labels: {app.kubernetes.io/name: e2e-gke-postgres-db-proxy, taito-e2e: "true"}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: proxy
          image: alpine/socat:1.8.0.3
          args:
            - TCP-LISTEN:5432,fork,reuseaddr
            - TCP:postgres.e2e-gke-db.svc.cluster.local:5432
          readinessProbe:
            exec:
              command:
                - socat
                - /dev/null
                - TCP:postgres.e2e-gke-db.svc.cluster.local:5432,connect-timeout=2
            periodSeconds: 2
          resources:
            requests: {cpu: 10m, memory: 16Mi}
`

// bashGKEHandEdits are the changes that the checklist of the migration of
// testdata/bash-gke leaves to a person, as a person reads it:
//
//   - kubernetes-proxy-targets: the selector of the proxy pod, from
//     kubectl get pods --show-labels -n db-proxy;
//   - kubernetes-targets: the selector of the server;
//   - the database of dev: the migration writes the passwords that the
//     kubectl plugin kept in the namespace of the environment, with
//     secretDefaults; the roles get the passwords that create the users
//     in place of those that connect as them,
//     and the master user, who creates the database and its users, a
//     password: nothing on the checklist says so.
var bashGKEHandEdits = [][2]string{
	{
		"    proxy-database:\n      selector: app=e2e-gke-postgres\n",
		"    proxy-database:\n      selector: app.kubernetes.io/name=e2e-gke-postgres-db-proxy\n" +
			"    server:\n      selector: app=server\n",
	},
	{
		"  dev: {}\n",
		`  dev:
    databases:
      database:
        create: true
        masterPasswordSecret: pg-master
        roles:
          app:
            connectPasswordSecret: null
            passwordSecret: db-app.password
          manager:
            passwordSecret: db-mgr.password
    secrets:
      pg-master:
        kubernetes: {name: e2e-gke-postgres-master, key: password, namespace: common}
`,
	},
}

// TestMigratedKubernetesProject migrates testdata/bash-gke, a project of
// the Bash version on Kubernetes with Helm, Sqitch and a database behind a
// proxy pod with TLS client certificates, does its checklist by hand and
// runs it on the cluster of the sandbox: the proof that such a project
// works after the migration.
func TestMigratedKubernetesProject(t *testing.T) {
	box := newCluster(t, "bash-gke")
	git := func(args ...string) {
		t.Helper()
		box.tool("git", append([]string{
			"-c", "user.name=taito-e2e", "-c", "user.email=taito-e2e@example.com",
			"-c", "commit.gpgsign=false",
		}, args...)...)
	}

	git("init", "--quiet")
	git("add", "--all")
	git("commit", "--quiet", "--message", "A project of the Bash version")

	// scripts/ci.sh runs taito-go, as a CI/CD pipeline does.
	for i, entry := range box.env {
		if strings.HasPrefix(entry, "PATH=") {
			box.env[i] = "PATH=" + filepath.Dir(
				box.binary,
			) + ":" + strings.TrimPrefix(
				entry,
				"PATH=",
			)
		}
	}

	target := filepath.Join(box.directory, "taito.yaml")
	checklist := filepath.Join(box.directory, ".taito", "tmp", "migration-checklist.md")

	t.Run("the migration writes taito.yaml and its checklist", func(t *testing.T) {
		out := box.taito("config", "migrate", "--no-user-config", "--write")

		if !strings.Contains(out, "Compare with the Bash version") {
			t.Errorf("the migration did not print its next steps:\n%s", tail(out, 20))
		}

		data, err := os.ReadFile(target)

		if err != nil {
			t.Fatal(err)
		}

		for _, want := range []string{
			"context: gke_taito-teemu-sandbox_europe-north1-a_taito-e2e-gke\n",
			"migrationsDirectory: database\n",
			"    name: e2e-gke-${env.name}-${secret.group}\n",
			"namespace: db-proxy\n",
			"caSecret: e2e-gke-postgres-db-ssl.ca\n",
			"mode: require\n",
			// taito_env is dev in pr-*: the variable env, which the render
			// files and the names of its secrets follow.
			"  env: ${env.name}\n",
			"          - scripts/helm-${var.env}.yaml\n",
			"  pr-*:\n    variables:\n      env: dev\n",
			"        name: e2e-gke-dev-${secret.group}\n",
		} {
			if !strings.Contains(string(data), want) {
				t.Errorf("taito.yaml lacks %q:\n%s", want, data)
			}
		}

		script, err := os.ReadFile(filepath.Join(box.directory, "scripts", "ci.sh"))

		if err != nil || !strings.Contains(string(script),
			`taito-go deployment deploy:"$env" "$tag" --render scripts/helm-debug.yaml`) {
			t.Errorf("the label of the deploy in scripts/ci.sh: %v\n%s", err, script)
		}

		items, err := os.ReadFile(checklist)

		if err != nil {
			t.Fatal(err)
		}

		for _, want := range []string{
			"`kubernetes-proxy-targets`", "`kubernetes-targets`",
			"`kubernetes-credentials`", "`delete:bash-configuration`",
		} {
			if !strings.Contains(string(items), want) {
				t.Errorf("the checklist lacks %s:\n%s", want, items)
			}
		}

		// The migration writes the secrets of the kubectl plugin itself.
		if strings.Contains(string(items), "`secrets:dev`") {
			t.Errorf("the checklist asks for the secrets of dev:\n%s", items)
		}
	})

	t.Run("the checklist is done by hand and the check passes", func(t *testing.T) {
		data, err := os.ReadFile(target)

		if err != nil {
			t.Fatal(err)
		}

		config := string(data)

		for _, edit := range bashGKEHandEdits {
			if strings.Count(config, edit[0]) != 1 {
				t.Fatalf("taito.yaml does not have %q once:\n%s", edit[0], config)
			}

			config = strings.Replace(config, edit[0], edit[1], 1)
		}

		if err := os.WriteFile(target, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}

		// The decisions are made: mark them as done.
		items, err := os.ReadFile(checklist)

		if err != nil {
			t.Fatal(err)
		}

		done := string(items)

		for _, id := range []string{
			"config-parts", "helm-values", "kubernetes-credentials", "kubernetes-proxy-targets",
			"kubernetes-targets",
		} {
			done = strings.Replace(done, "- [ ] `"+id+"`", "- [x] `"+id+"`", 1)
		}

		if err := os.WriteFile(checklist, []byte(done), 0o600); err != nil {
			t.Fatal(err)
		}

		// The database is created by Taito now, with the password of the
		// master user, which the Bash version did not have.
		out := box.taito("config", "migrate", "--no-user-config", "--check",
			"--accept", "dev/databases/db_database_create", "--accept", "dev/secrets/pg-master")

		for _, want := range []string{"Differences   none, and 2 accepted", "1 open of"} {
			if !strings.Contains(out, want) {
				t.Errorf("the check does not print %q:\n%s", want, tail(out, 40))
			}
		}

		git("rm", "-r", "--quiet", "scripts/taito", "taito-config.sh")

		// The variables that name a secret of the Bash version, with its
		// prefix PROJECT-ENV-, are no credentials.
		if out := box.taito("config", "validate"); !strings.Contains(out, "Valid configuration") ||
			strings.Contains(out, "looks like a credential") {
			t.Errorf("config validate:\n%s", out)
		}
	})

	if t.Failed() {
		t.FailNow()
	}

	// The names are fixed, so the test waits for the namespaces to go, after
	// the cleanups of box.namespace, which run before this one.
	t.Cleanup(func() {
		if out, err := box.kubectl("wait", "--for=delete", "namespace/"+bashGKECommon,
			"namespace/"+bashGKEProxy, "namespace/"+bashGKEDatabase,
			"namespace/"+bashGKENamespace, "--timeout=180s"); err != nil &&
			!strings.Contains(out, "not found") {
			t.Logf("the namespaces are still terminating: %s", tail(out, 5))
		}
	})

	// The infrastructure that the project of the Bash version had: the
	// database server, its proxy and the shared certificates.
	for _, name := range []string{bashGKENamespace, bashGKECommon, bashGKEProxy, bashGKEDatabase} {
		box.namespace(t, name)
	}

	temporary, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	box.env = append(box.env, "TMPDIR="+temporary)

	ca := testcert.New(t, "taito-e2e-ca", nil)
	server := testcert.New(t, "postgres."+bashGKEDatabase+".svc", &ca)
	client := testcert.New(t, "taito-e2e-client", &ca)
	master := make([]byte, 24)

	if _, err := rand.Read(master); err != nil {
		t.Fatal(err)
	}

	password := []byte(hex.EncodeToString(master))

	apply := func(manifest string) {
		t.Helper()

		if out, err := box.kubectlInput(manifest, "apply", "--filename", "-"); err != nil {
			t.Fatalf("apply the manifests: %v\n%s", err, tail(out, 20))
		}
	}

	apply(fmt.Sprintf(secretManifest, "e2e-gke-postgres-db-ssl", bashGKECommon,
		secretData(map[string][]byte{"ca": ca.Cert, "cert": client.Cert, "key": client.Key})))
	apply(fmt.Sprintf(secretManifest, "e2e-gke-postgres-master", bashGKECommon,
		secretData(map[string][]byte{"password": password})))
	apply(fmt.Sprintf(bashGKEManifests,
		secretData(map[string][]byte{
			"ca.crt": ca.Cert, "server.crt": server.Cert, "server.key": server.Key,
		}),
		secretData(map[string][]byte{"password": password})))

	for _, rollout := range [][2]string{
		{bashGKEDatabase, "deployment/postgres"},
		{bashGKEProxy, "deployment/e2e-gke-postgres-db-proxy"},
	} {
		if out, err := box.kubectl(
			"rollout", "status", rollout[1], "--namespace", rollout[0], "--timeout", "5m",
		); err != nil {
			t.Fatalf("%s is not ready: %v\n%s", rollout[1], err, tail(out, 10))
		}
	}

	// Whatever happens, the environment goes with its database and users.
	t.Cleanup(func() {
		if out, err := box.run(box.binary, "env", "destroy:dev", "--yes",
			"--databases", "--database-users", "--secrets"); err != nil {
			t.Errorf("destroy dev: %v\n%s", err, tail(out, 30))
		}
	})

	t.Run("apply creates the secrets, the database and its users", func(t *testing.T) {
		out := box.taito("env", "apply:dev", "--yes")

		for _, want := range []string{
			`Stored a new value of secret "db-app.password"`,
			`Created database "e2e_gke_dev"`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("apply did not print %q:\n%s", want, tail(out, 40))
			}
		}
	})

	tag := fmt.Sprintf("e2e-%d", time.Now().Unix()%100000)

	t.Run("the CI script migrates the database and deploys with the label", func(t *testing.T) {
		out, err := box.run("bash", "scripts/ci.sh", "dev", tag)

		if err != nil {
			t.Fatalf("scripts/ci.sh: %v\n%s", err, tail(out, 40))
		}

		if !strings.Contains(out, "+ greeting") {
			t.Errorf("Sqitch did not deploy the change:\n%s", tail(out, 40))
		}

		// Both image tag paths of imageTagValue, and the global values of
		// scripts/helm-set.yaml, reach the pod.
		want := tag + "/" + tag + "/gcp/europe-north1-a/e2e-gke-dev" +
			"/beta/true/e2e-gke-dev/hello from dev/48"
		command := "echo $IMAGE_TAG/$GLOBAL_IMAGE_TAG/$ZONE" +
			"/$FEATURE_FLAGS/$DEBUG/$NAMESPACE/$GREETING/${#DATABASE_PASSWORD}"

		var got string

		for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); {
			out, err := box.run(box.binary, "kubernetes", "exec", "--env", "dev", "server",
				"sh", "-c", command)

			if got = strings.TrimSpace(out); err == nil && got == want {
				break
			}

			time.Sleep(2 * time.Second)
		}

		if got != want {
			t.Errorf("the pod has %q, want %q", tail(got, 5), want)
		}
	})

	t.Run(
		"connect reads the row through the proxy with a password and a certificate",
		func(t *testing.T) {
			query := "SELECT 'text=' || text || ',user=' || current_user || ',tls=' || ssl " +
				"FROM greeting, pg_stat_ssl WHERE pid = pg_backend_pid()"
			out := box.taito("db", "connect:dev", "--", "-c", query)

			if !regexp.MustCompile(`text=stored in the database,user=e2e_gke_dev,tls=t`).
				MatchString(out) {
				t.Errorf("connect:\n%s", tail(out, 20))
			}
		},
	)

	// A pull request environment runs beside dev in its namespace, with the
	// database and the secrets of dev, and reads scripts/helm-dev.yaml. The
	// chart is of apiVersion v1, so deploy fetches the subchart of its
	// requirements.yaml first.
	t.Run("a pull request environment runs beside dev with its objects", func(t *testing.T) {
		pr := fmt.Sprintf("pr-%d", time.Now().Unix()%100000)
		prTag := tag + "-pr"

		t.Cleanup(func() {
			if out, err := box.run(box.binary, "stop:"+pr, "--yes"); err != nil {
				t.Errorf("stop %s: %v\n%s", pr, err, tail(out, 20))
			}
		})

		box.taito("deploy", "--env", pr, "--image-tag", prTag, "--yes", "deploy")

		deployment := "deployment/e2e-gke-" + pr + "-server"

		if out, err := box.kubectl("rollout", "status", deployment, "--namespace",
			bashGKENamespace, "--timeout", "2m"); err != nil {
			t.Fatalf("the server of %s: %v\n%s", pr, err, tail(out, 10))
		}

		want := prTag + "/" + prTag + "/dev/hello from " + pr + "/48"
		command := "echo $IMAGE_TAG/$GLOBAL_IMAGE_TAG/$VALUES_OF/$GREETING/${#DATABASE_PASSWORD}"

		if out, err := box.kubectl("exec", deployment, "--namespace", bashGKENamespace, "--",
			"sh", "-c", command); err != nil || strings.TrimSpace(out) != want {
			t.Errorf("the pod of %s has %q, want %q: %v", pr, tail(out, 5), want, err)
		}

		// The password is the one of dev, from the secret of dev: their
		// digests match, and neither is printed.
		encoded, err := box.kubectl("get", "secret", "e2e-gke-dev-db-app", "--namespace",
			bashGKENamespace, "--output", "jsonpath={.data.password}")
		password, decodeErr := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))

		if err != nil || decodeErr != nil {
			t.Fatalf("read the secret of dev: %v %v", err, decodeErr)
		}

		digest := sha256.Sum256(password)

		if out, err := box.kubectl("exec", deployment, "--namespace", bashGKENamespace, "--",
			"sh", "-c", `printf %s "$DATABASE_PASSWORD" | sha256sum`); err != nil ||
			!strings.HasPrefix(strings.TrimSpace(out), hex.EncodeToString(digest[:])) {
			t.Errorf("%s does not use the password of dev: %v", pr, err)
		}

		if out, err := box.kubectl("get", "configmap", "e2e-gke-"+pr+"-common", "--namespace",
			bashGKENamespace, "--output", "jsonpath={.data.from}"); err != nil ||
			out != "the subchart of requirements.yaml" {
			t.Errorf("the subchart: %v\n%s", err, tail(out, 5))
		}

		// dev runs on.
		if out, err := box.kubectl("get", "deployment/e2e-gke-dev-server", "--namespace",
			bashGKENamespace, "--output", "name"); err != nil {
			t.Errorf("dev is gone: %v\n%s", err, out)
		}
	})

	t.Run("status shows the server", func(t *testing.T) {
		if out := box.taito("status:dev"); !strings.Contains(out, "e2e-gke-dev-server") {
			t.Errorf("status:\n%s", tail(out, 20))
		}
	})

	t.Run("stop removes the release", func(t *testing.T) {
		box.taito("stop:dev", "--yes")

		if out, err := box.kubectl("get", "deployments", "--namespace", bashGKENamespace,
			"--output", "name"); err != nil || strings.Contains(out, "server") {
			t.Errorf("left in the namespace: %v\n%s", err, out)
		}
	})
}
