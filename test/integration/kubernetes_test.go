//go:build integration

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const kubernetesNamespace = "demo"

// The chart runs one busybox container, labelled as a pod of the project
// and as the target of the tests, that logs a line and serves a page on port 8080. The image tag of the release shows in RELEASE_TAG.
// The chart sets replicas, which "kubectl scale" changes too.
var chartFiles = map[string]string{
	"charts/app/Chart.yaml":  "apiVersion: v2\nname: app\nversion: 0.1.0\n",
	"charts/app/values.yaml": "image:\n  tag: none\n",
	"charts/app/templates/deployment.yaml": `apiVersion: apps/v1
kind: Deployment
metadata:
  name: demo
  labels: {app: demo}
spec:
  replicas: {{ .Values.replicas }}
  selector:
    matchLabels: {app: demo}
  template:
    metadata:
      labels: {app: demo, project: demo}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: main
          image: busybox:1.37
          command:
            - sh
            - -c
            - mkdir /www && echo forwarded > /www/index.html && echo started && exec httpd -f -p 8080 -h /www
          env:
            - name: RELEASE_TAG
              value: {{ .Values.image.tag | quote }}
`,
	"values.yaml": "replicas: 1\n",
}

func TestKubernetesAndHelmCommands(t *testing.T) {
	t.Parallel()

	network, cluster := startBackend(
		t,
		k3sImage,
		// The API server is also published at a port of this computer, for
		// the tools of container mode on the host network.
		[]string{
			"--privileged",
			"--tmpfs",
			"/run",
			"--tmpfs",
			"/var/run",
			"--publish",
			"127.0.0.1::6443",
		},
		[]string{
			"server",
			"--tls-san",
			backendHost,
			"--disable",
			"traefik,metrics-server,servicelb,local-storage",
		},
		"kubectl",
		"get",
		"serviceaccount",
		"default",
		"--namespace",
		"default",
	)

	// kubectl in the cluster container sets up what the tests need but do
	// not create themselves.
	inCluster := func(args ...string) string {
		t.Helper()

		return docker(t, append([]string{"exec", cluster, "kubectl"}, args...)...)
	}

	const config = `version: 1
kubernetes:
  context: default
  namespace: __NAMESPACE__
  selector: project=demo
  targets:
    web:
      selector: app=demo
      container: main
      controller: deployment/demo
    db:
      selector: app=db
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 6432
    name: postgres
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
    proxy:
      kubernetes:
        target: db
        port: 5432
deployments:
  helm:
    app:
      name: demo
      chart: charts/app
      install: true
      wait: true
      values: [values.yaml]
      imageTagValue: image.tag
  workflows:
    provision:
      - helm: app
    inspect:
      - helm: app
        action: status
    teardown:
      - helm: app
        action: uninstall
  lifecycle:
    apply: provision
    info: inspect
    destroy: teardown
secrets:
  jwt:
    kubernetes:
      name: demo-server
      key: JWT_SECRET
  session:
    kubernetes:
      name: demo-generated
      key: SESSION_KEY
  api-key:
    kubernetes:
      name: demo-generated
      key: API_KEY
tasks:
  show-key:
    command: [sh, -c, 'printf "%s/%s" "$API_KEY" "$CALLER_TOKEN"']
    secretRefs:
      API_KEY: api-key
    secretEnv: [CALLER_TOKEN]
  boxed-key:
    image: busybox:1.37
    command: [sh, -c, 'printf "%s" "$API_KEY"']
    secretRefs:
      API_KEY: api-key
`

	p := newProject(t, strings.Replace(config, "__NAMESPACE__", kubernetesNamespace, 1))

	for name, content := range chartFiles {
		p.write(name, content)
	}

	// The kubeconfig of k3s, with the cluster at its name in the network.
	kubeconfig := filepath.Join(p.root, "kubeconfig")
	access := strings.ReplaceAll(
		docker(t, "exec", cluster, "cat", "/etc/rancher/k3s/k3s.yaml"),
		"127.0.0.1",
		backendHost,
	)

	if err := os.WriteFile(kubeconfig, []byte(access), 0o600); err != nil {
		t.Fatal(err)
	}

	p.setenv("KUBECONFIG", kubeconfig)
	p.tool("kubectl", kubectlImage, network, "KUBECONFIG", "KUBE_EDITOR", "SHELL")
	p.tool("helm", helmImage, network, "KUBECONFIG")

	// The container of a port-forward gets this name, and clients of the
	// forwarded port join its network: kubectl listens on its own loopback
	// address.
	forward := cluster + "-forward"
	p.setenv(forwardVariable, forward)
	p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)
	p.tool("psql", postgresImage, "container:"+forward, "PGPASSWORD")

	forwardStopped := func() {
		t.Helper()

		for deadline := time.Now().Add(30 * time.Second); exec.Command("docker", "inspect", forward).Run() == nil; {
			if time.Now().After(deadline) {
				t.Fatalf("the port-forward container %s is still there", forward)
			}

			time.Sleep(200 * time.Millisecond)
		}
	}

	inCluster("create", "namespace", kubernetesNamespace)
	// The database of the proxy test; its image is pulled while the other
	// tests run.
	inCluster(
		"run",
		"db",
		"--namespace",
		kubernetesNamespace,
		"--image",
		postgresImage,
		"--labels",
		"project=demo,app=db",
		"--env",
		"POSTGRES_PASSWORD="+databasePassword,
	)
	inCluster(
		"create",
		"secret",
		"generic",
		"demo-server",
		"--namespace",
		kubernetesNamespace,
		"--from-literal=JWT_SECRET=old-value",
	)

	t.Run("a dry run installs nothing", func(t *testing.T) {
		out := p.ok("", "helm", "upgrade", "--env", "local", "--dry-run", "app")

		if !strings.Contains(out, "kind: Deployment") {
			t.Fatalf("dry run: %s", out)
		}

		if out := p.taito("", "helm", "history", "--env", "local", "app"); out.code == 0 {
			t.Fatalf("a dry run installed the release: %s", out.stdout)
		}
	})

	t.Run("apply", func(t *testing.T) {
		p.ok("", "environment", "apply", "--env", "local", "--image-tag", "v1")

		got := p.ok("", "kubernetes", "exec", "--env", "local", "web", "printenv", "RELEASE_TAG")

		if strings.TrimSpace(got) != "v1" {
			t.Fatalf("RELEASE_TAG in the pod: %q", got)
		}
	})

	t.Run("status and show", func(t *testing.T) {
		out := p.ok("", "kubernetes", "status", "--env", "local")

		if !strings.Contains(out, "demo-") {
			t.Fatalf("status: %s", out)
		}

		if out := p.ok(
			"", "kubernetes", "show", "--env", "local", "web",
		); !strings.Contains(out, "kind: Deployment") {
			t.Fatalf("show: %s", out)
		}
	})

	t.Run("info", func(t *testing.T) {
		out := p.ok("", "environment", "info", "--env", "local")

		if !strings.Contains(out, "STATUS: deployed") {
			t.Fatalf("info: %s", out)
		}

		text := p.ok("", "environment", "info", "--env", "local", "--output", "json")

		var results struct {
			Steps []struct {
				Helm, Action string

				Result struct {
					Name, Namespace string
					Version         int
					Info            struct{ Status string }
					Manifest        string
					Config          map[string]any
				}
			}
		}

		if err := json.Unmarshal([]byte(text), &results); err != nil || len(results.Steps) != 1 {
			t.Fatalf("info --output json: %v\n%s", err, text)
		}

		step := results.Steps[0]

		if step.Helm != "app" || step.Action != "status" || step.Result.Name != "demo" ||
			step.Result.Namespace != kubernetesNamespace ||
			step.Result.Version != 1 ||
			step.Result.Info.Status != "deployed" ||
			step.Result.Manifest != "" ||
			step.Result.Config != nil {
			t.Fatalf("info --output json: %+v\n%s", step, text)
		}
	})

	t.Run("copy files", func(t *testing.T) {
		p.write("seed.txt", "copied by taito\n")
		p.ok("", "kubernetes", "copy-to", "--env", "local", "web", "seed.txt", "/tmp/seed.txt")

		got := p.ok("", "kubernetes", "exec", "--env", "local", "web", "cat", "/tmp/seed.txt")

		if got != "copied by taito\n" {
			t.Fatalf("file in the pod: %q", got)
		}

		p.ok("", "kubernetes", "copy-from", "--env", "local", "web", "/tmp/seed.txt", "back.txt")

		if got := p.read("back.txt"); got != "copied by taito\n" {
			t.Fatalf("file copied back: %q", got)
		}
	})

	t.Run("scale, wait and restart", func(t *testing.T) {
		p.ok("", "kubernetes", "scale", "--env", "local", "web", "2")
		p.ok("", "kubernetes", "wait", "--env", "local", "web")

		first := strings.TrimSpace(
			p.ok("", "kubernetes", "exec", "--env", "local", "web", "0", "hostname"),
		)
		second := strings.TrimSpace(
			p.ok("", "kubernetes", "exec", "--env", "local", "web", "1", "hostname"),
		)

		if first == "" || second == "" || first >= second {
			t.Fatalf("pods are not in name order: %q, %q", first, second)
		}

		p.ok("", "kubernetes", "restart", "--env", "local", "web", "1")
		p.ok("", "kubernetes", "wait", "--env", "local", "web")

		if pods := inCluster(
			"get", "pods", "--namespace", kubernetesNamespace, "--output", "name",
		); strings.Contains(pods, second) {
			t.Fatalf("pod %s is still there after restart:\n%s", second, pods)
		}
	})

	t.Run("upgrade after scale", func(t *testing.T) {
		// Helm 4 does not take replicas back from kubectl by itself.
		out := p.taito("", "helm", "upgrade", "--env", "local", "app")

		if out.code == 0 || !strings.Contains(out.stderr, ".spec.replicas") ||
			!strings.Contains(out.stderr, "forceConflicts: true") {
			t.Fatalf("upgrade after scale: exit status %d\n%s", out.code, out.stderr)
		}

		forced := strings.Replace(
			config,
			"install: true",
			"install: true\n      forceConflicts: true",
			1,
		)
		p.write("taito.yaml", strings.Replace(forced, "__NAMESPACE__", kubernetesNamespace, 1))
		p.ok("", "helm", "upgrade", "--env", "local", "app")

		replicas := inCluster(
			"get",
			"deployment",
			"demo",
			"--namespace",
			kubernetesNamespace,
			"--output",
			"jsonpath={.spec.replicas}",
		)

		if replicas != "1" {
			t.Fatalf("replicas after a forced upgrade: %q", replicas)
		}
	})

	t.Run("history and rollback", func(t *testing.T) {
		p.ok("", "helm", "upgrade", "--env", "local", "app")

		// Without --image-tag the release has the tag of its values again.
		got := p.ok("", "kubernetes", "exec", "--env", "local", "web", "printenv", "RELEASE_TAG")

		if strings.TrimSpace(got) != "none" {
			t.Fatalf("RELEASE_TAG after upgrade: %q", got)
		}

		out := p.ok("", "helm", "history", "--env", "local", "app")

		if !strings.Contains(out, "superseded") || !strings.Contains(out, "deployed") {
			t.Fatalf("history: %s", out)
		}

		p.ok("", "helm", "rollback", "--env", "local", "app", "1")
		p.ok("", "kubernetes", "wait", "--env", "local", "web")

		if got := p.ok(
			"", "kubernetes", "exec", "--env", "local", "web", "printenv", "RELEASE_TAG",
		); strings.TrimSpace(got) != "v1" {
			t.Fatalf("RELEASE_TAG after rollback: %q", got)
		}
	})

	t.Run("status of everything", func(t *testing.T) {
		out := p.ok("", "kubernetes", "status", "--env", "local", "--all")

		// The project has a selector, so the nodes are left out.
		for _, want := range []string{"Ingress\n", "Jobs\n", "NOMINATED NODE", "demo-"} {
			if !strings.Contains(out, want) {
				t.Fatalf("status --all has no %q: %s", want, out)
			}
		}
	})

	t.Run("status of every namespace", func(t *testing.T) {
		out := p.ok("", "kubernetes", "status", "--env", "local", "--all-namespaces")

		// The pods are listed with their namespace.
		if !strings.Contains(out, "NAMESPACE") || !strings.Contains(out, "demo-") {
			t.Fatalf("status --all-namespaces: %s", out)
		}
	})

	// A project without kubernetes.selector sees its whole namespace, and
	// the nodes with --all. Its pods are a failing one next to a healthy
	// one, and one with two containers.
	t.Run("without a selector", func(t *testing.T) {
		const namespace = "others"

		other := newProject(t, `version: 1
name: others
kubernetes:
  context: default
  namespace: `+namespace+`
  targets:
    job:
      selector: app=job
    pair:
      selector: app=pair
      container: main
`)
		other.write("kubeconfig", access)
		other.setenv("KUBECONFIG", filepath.Join(other.root, "kubeconfig"))
		other.tool("kubectl", kubectlImage, network, "KUBECONFIG")

		inCluster("create", "namespace", namespace)
		inCluster(
			"run", "job-a-healthy", "--namespace", namespace, "--image", "busybox:1.37",
			"--labels", "app=job", "--", "sh", "-c", "echo healthy-line; exec sleep 3600",
		)
		inCluster(
			"run", "job-z-failing", "--namespace", namespace, "--image", "busybox:1.37",
			"--labels", "app=job", "--", "sh", "-c", "echo failing-line; exit 1",
		)
		inCluster(
			"run", "pair", "--namespace", namespace, "--image", "busybox:1.37",
			"--labels", "app=pair", "--overrides", `{"spec": {"containers": [
				{"name": "main", "image": "busybox:1.37",
				 "command": ["sh", "-c", "echo main-line; exec sleep 3600"]},
				{"name": "sidecar", "image": "busybox:1.37",
				 "command": ["sh", "-c", "echo sidecar-line; exec sleep 3600"]}]}}`,
		)
		inCluster(
			"wait", "--namespace", namespace, "--for=condition=Ready", "--timeout=120s",
			"pod/job-a-healthy", "pod/pair",
		)
		inCluster(
			"wait", "--namespace", namespace, "--timeout=120s", "pod/job-z-failing",
			"--for=jsonpath={.status.containerStatuses[0].state.waiting.reason}=CrashLoopBackOff",
		)

		out := other.ok("", "kubernetes", "status", "--env", "local", "--all")

		for _, want := range []string{"Node details\n", "job-a-healthy", "job-z-failing", "pair"} {
			if !strings.Contains(out, want) {
				t.Fatalf("status --all without a selector has no %q: %s", want, out)
			}
		}

		// Every namespace needs a selector to search with.
		if out := other.taito(
			"", "kubernetes", "status", "--env", "local", "--all-namespaces",
		); out.code == 0 || !strings.Contains(out.stderr, "kubernetes.selector") {
			t.Fatalf("status --all-namespaces without a selector: %d\n%s", out.code, out.stderr)
		}

		// Without an index, logs shows the pod that is not running. Its
		// container has exited, so following its logs usually ends by
		// itself; the test does not wait for that, because a container that
		// restarts at that moment keeps the command open.
		logs := other.start("kubernetes", "logs", "--env", "local", "job")
		logs.waitFor("failing-line\n")

		if failing := logs.stop(); !strings.Contains(failing, "job-z-failing") ||
			strings.Contains(failing, "\nhealthy-line\n") {
			t.Fatalf("logs of the failing pod: %s", failing)
		}

		logs = other.start("kubernetes", "logs", "--env", "local", "pair", "0", "sidecar")
		logs.waitFor("sidecar-line\n")

		if out := logs.interrupt(); out.code != 130 ||
			strings.Contains(out.stdout, "\nmain-line\n") {
			t.Fatalf(
				"logs of another container: exit status %d\nstdout: %s\nstderr: %s",
				out.code, out.stdout, out.stderr,
			)
		}
	})

	t.Run("shell", func(t *testing.T) {
		out := p.ok("echo shell-in-$RELEASE_TAG\n", "kubernetes", "shell", "--env", "local", "web")

		if !strings.Contains(out, "shell-in-v1") {
			t.Fatalf("shell: %s", out)
		}
	})

	t.Run("logs follow until interrupted", func(t *testing.T) {
		logs := p.start("kubernetes", "logs", "--env", "local", "web")
		logs.waitFor("started\n")

		out := logs.interrupt()

		// The pod is described before its logs.
		if out.code != 130 || !strings.Contains(out.stdout, "Namespace:") ||
			strings.Contains(out.stderr, "rror") {
			t.Fatalf(
				"logs: exit status %d\nstdout: %s\nstderr: %s",
				out.code,
				out.stdout,
				out.stderr,
			)
		}
	})

	t.Run("forward", func(t *testing.T) {
		forwarding := p.start("kubernetes", "forward", "--env", "local", "web", "9000:8080")
		forwarding.waitFor("Forwarding from 127.0.0.1:9000")

		page := docker(
			t,
			"run",
			"--rm",
			"--network",
			"container:"+forward,
			"busybox:1.37",
			"wget",
			"-q",
			"-O",
			"-",
			"http://127.0.0.1:9000/",
		)

		if strings.TrimSpace(page) != "forwarded" {
			t.Fatalf("page through the forwarded port: %q", page)
		}

		if out := forwarding.interrupt(); out.code != 130 {
			t.Fatalf("forward: exit status %d\nstderr: %s", out.code, out.stderr)
		}

		forwardStopped()
	})

	t.Run("database through a Kubernetes proxy", func(t *testing.T) {
		// The server accepts TCP connections only after its first start.
		for deadline := time.Now().Add(3 * time.Minute); ; time.Sleep(time.Second) {
			ready := exec.Command(
				"docker",
				"exec",
				cluster,
				"kubectl",
				"exec",
				"db",
				"--namespace",
				kubernetesNamespace,
				"--",
				"pg_isready",
				"--host",
				"127.0.0.1",
			)

			if ready.Run() == nil {
				break
			}

			if time.Now().After(deadline) {
				t.Fatalf(
					"the database pod is not ready:\n%s",
					inCluster("describe", "pod", "db", "--namespace", kubernetesNamespace),
				)
			}
		}

		// A database command starts the proxy itself, and stops it.
		got := p.ok(
			"SELECT 'started=' || current_database();",
			"database",
			"connect",
			"--env",
			"local",
			"app",
		)

		if !strings.Contains(got, "started=postgres") {
			t.Fatalf("query through a proxy of its own: %q", got)
		}

		forwardStopped()

		// Under a proxy that runs already, it starts none.
		got = p.ok(
			"SELECT 'through=' || current_database();",
			"database",
			"proxy",
			"--env",
			"local",
			"app",
			"--",
			taitoBinary,
			"database",
			"connect",
			"--env",
			"local",
			"app",
		)

		if !strings.Contains(got, "through=postgres") {
			t.Fatalf("query through the proxy: %q", got)
		}

		forwardStopped()

		// Any command runs while the proxy is up, and the port can differ.
		got = p.ok(
			"",
			"database",
			"proxy",
			"--env",
			"local",
			"app",
			"6000",
			"--",
			"psql",
			"--host",
			"127.0.0.1",
			"--port",
			"6000",
			"--username",
			"postgres",
			"--tuples-only",
			"--command",
			"SELECT 'command=' || 6 * 7",
		)

		if !strings.Contains(got, "command=42") {
			t.Fatalf("command through the proxy: %q", got)
		}

		forwardStopped()
	})

	// In container mode on the host network, the ports that the tools
	// listen on are ports of this computer, as they are with tools on PATH.
	t.Run("container mode", func(t *testing.T) {
		p := newProject(t, strings.Replace(config, "__NAMESPACE__", kubernetesNamespace, 1))

		if hostNetwork, reason := p.containerMode(toolsImage()); !hostNetwork {
			t.Skip(reason)
		}

		local := strings.ReplaceAll(
			access,
			backendHost+":6443",
			"127.0.0.1:"+publishedPort(t, cluster, "6443"),
		)
		p.write("kubeconfig", local)
		p.setenv("KUBECONFIG", filepath.Join(p.root, "kubeconfig"))
		p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)

		if got := p.ok(
			"", "kubernetes", "exec", "--env", "local", "web", "printenv", "RELEASE_TAG",
		); strings.TrimSpace(got) != "v1" {
			t.Fatalf("RELEASE_TAG in the pod: %q", got)
		}

		// Helm of the image reads the chart of the project and the
		// release in the cluster.
		for name, content := range chartFiles {
			p.write(name, content)
		}

		if out := p.ok(
			"", "helm", "upgrade", "--env", "local", "--dry-run", "app",
		); !strings.Contains(out, "kind: Deployment") {
			t.Fatalf("dry run in the tools image:\n%s", out)
		}

		if out := p.ok("", "helm", "history", "--env", "local", "app"); !strings.Contains(
			out, "deployed",
		) {
			t.Fatalf("history in the tools image:\n%s", out)
		}

		// On a terminal the tool container gets one too: a shell in the
		// pod and psql at its prompt answer what is typed.
		shown := p.terminal(t, [][2]string{
			{"", "echo shell-$((6 * 7))"},
			{"shell-42", "exit"},
		}, "kubernetes", "shell", "--env", "local", "web")

		if !strings.Contains(shown, "shell-42") {
			t.Fatalf("shell on a terminal:\n%s", shown)
		}

		shown = p.terminal(t, [][2]string{
			// The pager would take what is typed next.
			{"", `\pset pager off`},
			{"Pager usage is off", "SELECT 'tty=' || 6 * 7;"},
			{"tty=42", `\q`},
		}, "database", "connect", "--env", "local", "app")

		if !strings.Contains(shown, "tty=42") {
			t.Fatalf("psql on a terminal:\n%s", shown)
		}

		port := freePort(t)
		forwarding := p.start("kubernetes", "forward", "--env", "local", "web", port+":8080")
		forwarding.waitFor("Forwarding from 127.0.0.1:" + port)

		// Docker on macOS brings a port of the host network to this
		// computer a moment after the tool starts to listen.
		response, err := http.Get("http://127.0.0.1:" + port + "/")

		for deadline := time.Now().Add(15 * time.Second); err != nil && time.Now().Before(deadline); {
			time.Sleep(200 * time.Millisecond)

			response, err = http.Get("http://127.0.0.1:" + port + "/")
		}

		if err != nil {
			t.Fatalf("page through the forwarded port: %v\n%s", err, forwarding.report())
		}

		page, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if strings.TrimSpace(string(page)) != "forwarded" {
			t.Fatalf("page through the forwarded port: %q", page)
		}

		if out := forwarding.interrupt(); out.code != 130 {
			t.Fatalf("forward: exit status %d\nstderr: %s", out.code, out.stderr)
		}

		// The proxy and the client run in containers of their own, and
		// meet at the port of this computer.
		port = freePort(t)
		got := p.ok(
			"",
			"database",
			"proxy",
			"--env",
			"local",
			"app",
			port,
			"--",
			"psql",
			"--host",
			"127.0.0.1",
			"--port",
			port,
			"--username",
			"postgres",
			"--tuples-only",
			"--command",
			"SELECT 'container=' || 6 * 7",
		)

		if !strings.Contains(got, "container=42") {
			t.Fatalf("command through the proxy: %q", got)
		}
	})

	// Without the host network, here in the network of the cluster, taito
	// publishes the ports that the tools listen on, and names this computer
	// to the tools that connect to them.
	t.Run("container mode without the host network", func(t *testing.T) {
		// On Linux the name of the host is the gateway of the Docker
		// network, where a port published at 127.0.0.1 does not listen.
		if runtime.GOOS == "linux" {
			t.Skip("a bridge network on Linux does not reach ports published at 127.0.0.1")
		}

		image := needToolsImage(t)

		p := newProject(t, strings.Replace(config, "__NAMESPACE__", kubernetesNamespace, 1))
		p.containerMode(image)
		p.write("kubeconfig", access)
		p.setenv("KUBECONFIG", filepath.Join(p.root, "kubeconfig"))
		p.setenv("TAITO_TOOLS_NETWORK", network)
		p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)

		port := freePort(t)
		forwarding := p.start("kubernetes", "forward", "--env", "local", "web", port+":8080")
		forwarding.waitFor("Forwarding from 0.0.0.0:" + port)

		response, err := http.Get("http://127.0.0.1:" + port + "/")

		for deadline := time.Now().Add(15 * time.Second); err != nil && time.Now().Before(deadline); {
			time.Sleep(200 * time.Millisecond)

			response, err = http.Get("http://127.0.0.1:" + port + "/")
		}

		if err != nil {
			t.Fatalf("page through the published port: %v\n%s", err, forwarding.report())
		}

		page, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()

		if strings.TrimSpace(string(page)) != "forwarded" {
			t.Fatalf("page through the published port: %q", page)
		}

		if out := forwarding.interrupt(); out.code != 130 {
			t.Fatalf("forward: exit status %d\nstderr: %s", out.code, out.stderr)
		}

		port = freePort(t)
		got := p.ok(
			"",
			"database",
			"proxy",
			"--env",
			"local",
			"app",
			port,
			"--",
			"psql",
			"--host",
			"127.0.0.1",
			"--port",
			port,
			"--username",
			"postgres",
			"--tuples-only",
			"--command",
			"SELECT 'published=' || 6 * 7",
		)

		if !strings.Contains(got, "published=42") {
			t.Fatalf("command through the proxy: %q", got)
		}
	})

	t.Run("edit", func(t *testing.T) {
		// kubectl runs the editor in its own container, which has no shell:
		// busybox, copied into the project, is both the shell and the editor.
		holder := strings.TrimSpace(docker(t, "create", "busybox:1.37-musl"))

		defer docker(t, "rm", holder)

		if err := os.Mkdir(filepath.Join(p.root, "editor"), 0o755); err != nil {
			t.Fatal(err)
		}

		for _, applet := range []string{"sh", "sed"} {
			docker(t, "cp", holder+":/bin/busybox", filepath.Join(p.root, "editor", applet))
		}

		p.setenv("SHELL", filepath.Join(p.root, "editor", "sh"))
		p.setenv(
			"KUBE_EDITOR",
			filepath.Join(
				p.root,
				"editor",
				"sed",
			)+" -i 's/terminationGracePeriodSeconds: 1$/terminationGracePeriodSeconds: 2/'",
		)
		p.ok("", "kubernetes", "edit", "--env", "local", "web")

		grace := inCluster(
			"get",
			"deployment",
			"demo",
			"--namespace",
			kubernetesNamespace,
			"--output",
			"jsonpath={.spec.template.spec.terminationGracePeriodSeconds}",
		)

		if grace != "2" {
			t.Fatalf("terminationGracePeriodSeconds after edit: %q", grace)
		}
	})

	t.Run("secrets", func(t *testing.T) {
		// Without --env a command runs in local, and never reaches the
		// cluster, also when it is the one of local.
		for _, args := range [][]string{{"secret", "read", "jwt"}, {"kubernetes", "status"}, {"helm", "history", "app"}} {
			if out := p.taito(
				"",
				args...); out.code != 2 ||
				!strings.Contains(out.stderr, "pass --env") {
				t.Fatalf("%v without --env: %d\n%s", args, out.code, out.stderr)
			}
		}

		if got := p.ok("", "secret", "read", "--env", "local", "jwt"); got != "old-value" {
			t.Fatalf("secret: %q", got)
		}

		// The value is stored as it is, with its line break.
		p.ok("new value\n", "secret", "write", "--env", "local", "jwt")

		if got := p.ok("", "secret", "read", "--env", "local", "jwt"); got != "new value\n" {
			t.Fatalf("secret after write: %q", got)
		}

		p.ok("", "secret", "read", "--env", "local", "--file", "tmp/jwt", "jwt")

		if got := p.read("tmp/jwt"); got != "new value\n" {
			t.Fatalf("secret file: %q", got)
		}

		// A missing secret is created only when asked.
		if out := p.taito("value", "secret", "write", "--env", "local", "api-key"); out.code == 0 {
			t.Fatal("wrote a secret that does not exist")
		}

		p.ok("value", "secret", "write", "--env", "local", "--create", "api-key")

		if got := p.ok("", "secret", "read", "--env", "local", "api-key"); got != "value" {
			t.Fatalf("created secret: %q", got)
		}

		// Generate adds a key to that secret, and keeps a value unless
		// told to replace it.
		p.ok("", "secret", "generate", "--env", "local", "session")

		first := p.ok("", "secret", "read", "--env", "local", "session")

		if len(first) != 40 {
			t.Fatalf("generated secret: %q", first)
		}

		if out := p.taito("", "secret", "generate", "--env", "local", "session"); out.code == 0 {
			t.Fatal("replaced a secret without --replace")
		}

		p.ok("", "secret", "generate", "--env", "local", "--replace", "--type", "uuid", "session")

		got := p.ok("", "secret", "read", "--env", "local", "session")

		if len(got) != 36 || got == first {
			t.Fatalf("replaced secret: %q", got)
		}

		if got := p.ok("", "secret", "read", "--env", "local", "api-key"); got != "value" {
			t.Fatalf("other key after generate: %q", got)
		}
	})

	// A task gets the secrets of secretRefs from their store, also in a
	// container, and needs the variables of secretEnv from its caller.
	t.Run("tasks with secrets", func(t *testing.T) {
		out := p.taito("", "task", "run", "--env", "local", "show-key")

		if out.code == 0 ||
			!strings.Contains(out.stderr, "requires environment variable CALLER_TOKEN") {
			t.Fatalf("task without its variable: %d\n%s", out.code, out.stderr)
		}

		p.setenv("CALLER_TOKEN", "from-the-caller")

		got := p.ok("", "task", "run", "--env", "local", "show-key")

		if got != "value/from-the-caller" {
			t.Fatalf("task with secrets: %q", got)
		}

		p.dockerClient()

		if got := p.ok("", "task", "run", "--env", "local", "boxed-key"); got != "value" {
			t.Fatalf("container task with a secret: %q", got)
		}

		// A plan names the bindings and reads nothing.
		if out := p.ok(
			"", "--plan", "--verbose", "task", "run", "--env", "local", "show-key",
		); !strings.Contains(out, "API_KEY") || strings.Contains(out, "value/") {
			t.Fatalf("plan of a task with secrets: %s", out)
		}
	})

	t.Run("destroy", func(t *testing.T) {
		p.ok("", "environment", "destroy", "--env", "local", "--yes")

		if out := p.taito("", "helm", "history", "--env", "local", "app"); out.code == 0 {
			t.Fatalf("the release is still there: %s", out.stdout)
		}
	})

	// The values of the release come from files that Taito renders with
	// the variables of taito.yaml and its own values.
	t.Run("rendered values", func(t *testing.T) {
		const namespace = "rendered"

		rendered := strings.Replace(
			config,
			"      values: [values.yaml]\n",
			"      render:\n        files: [scripts/helm.yaml, \"scripts/helm-${env.name}.yaml\"]\n",
			1,
		)
		rendered = strings.Replace(
			rendered,
			"version: 1\n",
			"version: 1\nvariables:\n  REPLICAS: 1\n  RELEASE: from-variables\n",
			1,
		)

		p := newProject(t, strings.Replace(rendered, "__NAMESPACE__", namespace, 1))

		for name, content := range chartFiles {
			p.write(name, content)
		}

		p.write("scripts/helm.yaml", "replicas: 3\nimage:\n  tag: ${RELEASE}-${TAITO_NAMESPACE}\n")
		p.write("scripts/helm-local.yaml", "replicas: ${REPLICAS}\n")
		p.write("kubeconfig", access)
		p.setenv("KUBECONFIG", filepath.Join(p.root, "kubeconfig"))
		p.tool("kubectl", kubectlImage, network, "KUBECONFIG")
		p.tool("helm", helmImage, network, "KUBECONFIG")
		inCluster("create", "namespace", namespace)

		plan := p.ok("", "helm", "upgrade", "--env", "local", "--plan", "app")

		if !strings.Contains(
			plan,
			"--values "+filepath.Join(p.root, ".taito", "tmp", "rendered", "helm-app-local.yaml"),
		) {
			t.Fatalf("plan: %s", plan)
		}

		p.ok("", "helm", "upgrade", "--env", "local", "app")

		if _, err := os.Stat(filepath.Join(p.root, ".taito")); !os.IsNotExist(err) {
			t.Fatalf("the rendered values are left behind: %v", err)
		}

		got := strings.TrimSpace(
			p.ok("", "kubernetes", "exec", "--env", "local", "web", "printenv", "RELEASE_TAG"),
		)

		if got != "from-variables-rendered" {
			t.Fatalf("RELEASE_TAG in the pod: %q", got)
		}

		replicas := inCluster(
			"get",
			"deployment",
			"demo",
			"--namespace",
			namespace,
			"--output",
			"jsonpath={.spec.replicas}",
		)

		if replicas != "1" {
			t.Fatalf("replicas from the rendered values: %q", replicas)
		}

		p.ok("", "environment", "destroy", "--env", "local", "--yes")
	})

	// A chart of apiVersion v1 lists its dependencies in requirements.yaml
	// and locks them in requirements.lock. Its charts/ directory is not
	// committed, so the upgrade fetches the dependencies first.
	t.Run("v1 chart with requirements", func(t *testing.T) {
		const namespace = "legacy"

		p := newProject(t, `version: 1
kubernetes:
  context: default
  namespace: `+namespace+`
deployments:
  helm:
    app:
      name: legacy
      chart: charts/legacy
      install: true
`)

		p.write("charts/legacy/Chart.yaml", "apiVersion: v1\nname: legacy\nversion: 0.1.0\n")
		p.write(
			"charts/legacy/requirements.yaml",
			"dependencies:\n  - name: common\n    version: 0.1.0\n    repository: file://../common\n",
		)
		p.write(
			"charts/legacy/templates/configmap.yaml",
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-legacy\n",
		)
		p.write("charts/common/Chart.yaml", "apiVersion: v1\nname: common\nversion: 0.1.0\n")
		p.write(
			"charts/common/templates/configmap.yaml",
			"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: {{ .Release.Name }}-common\n",
		)
		p.write("kubeconfig", access)
		p.setenv("KUBECONFIG", filepath.Join(p.root, "kubeconfig"))
		p.tool("helm", helmImage, network, "KUBECONFIG")
		inCluster("create", "namespace", namespace)

		chart := filepath.Join(p.root, "charts", "legacy")

		if plan := p.ok(
			"",
			"helm",
			"upgrade",
			"--env",
			"local",
			"--plan",
			"app",
		); !strings.Contains(
			plan,
			"helm dependency update "+chart,
		) {
			t.Fatalf("plan without requirements.lock: %s", plan)
		}

		p.ok("", "helm", "upgrade", "--env", "local", "app")

		if _, err := os.Stat(filepath.Join(chart, "requirements.lock")); err != nil {
			t.Fatalf("the update wrote no requirements.lock: %v", err)
		}

		inCluster("get", "configmap", "legacy-common", "--namespace", namespace)

		// With the lock, the next upgrade builds the locked versions.
		if err := os.RemoveAll(filepath.Join(chart, "charts")); err != nil {
			t.Fatal(err)
		}

		if plan := p.ok(
			"",
			"helm",
			"upgrade",
			"--env",
			"local",
			"--plan",
			"app",
		); !strings.Contains(
			plan,
			"helm dependency build "+chart,
		) {
			t.Fatalf("plan with requirements.lock: %s", plan)
		}

		p.ok("", "helm", "upgrade", "--env", "local", "app")
		inCluster("delete", "namespace", namespace, "--wait=false")
	})

	// Helm 3 patches the release from the client, so it has no field
	// owners, no conflicts and no --force-conflicts option.
	t.Run("Helm 3", func(t *testing.T) {
		const namespace = "helm3"

		p := newProject(t, strings.Replace(config, "__NAMESPACE__", namespace, 1))

		for name, content := range chartFiles {
			p.write(name, content)
		}

		// The tool containers mount only the directory of their project.
		p.write("kubeconfig", access)
		p.setenv("KUBECONFIG", filepath.Join(p.root, "kubeconfig"))
		p.tool("kubectl", kubectlImage, network, "KUBECONFIG")
		p.tool("helm", helm3Image, network, "KUBECONFIG")
		inCluster("create", "namespace", namespace)

		tag := func() string {
			t.Helper()

			return strings.TrimSpace(
				p.ok("", "kubernetes", "exec", "--env", "local", "web", "printenv", "RELEASE_TAG"),
			)
		}

		if out := p.ok(
			"", "helm", "upgrade", "--env", "local", "--dry-run", "app",
		); !strings.Contains(out, "kind: Deployment") {
			t.Fatalf("dry run: %s", out)
		}

		if out := p.taito("", "helm", "history", "--env", "local", "app"); out.code == 0 {
			t.Fatalf("a dry run installed the release: %s", out.stdout)
		}

		p.ok("", "environment", "apply", "--env", "local", "--image-tag", "v1")

		if got := tag(); got != "v1" {
			t.Fatalf("RELEASE_TAG in the pod: %q", got)
		}

		var results struct {
			Steps []struct {
				Result struct {
					Name string
					Info struct{ Status string }
				}
			}
		}

		text := p.ok("", "environment", "info", "--env", "local", "--output", "json")

		if err := json.Unmarshal([]byte(text), &results); err != nil || len(results.Steps) != 1 ||
			results.Steps[0].Result.Name != "demo" || results.Steps[0].Result.Info.Status != "deployed" {
			t.Fatalf("info --output json: %v\n%s", err, text)
		}

		// The upgrade takes replicas back from kubectl without a conflict.
		p.ok("", "kubernetes", "scale", "--env", "local", "web", "2")
		p.ok("", "kubernetes", "wait", "--env", "local", "web")
		p.ok("", "helm", "upgrade", "--env", "local", "app")

		replicas := inCluster(
			"get",
			"deployment",
			"demo",
			"--namespace",
			namespace,
			"--output",
			"jsonpath={.spec.replicas}",
		)

		if replicas != "1" {
			t.Fatalf("replicas after an upgrade: %q", replicas)
		}

		if got := tag(); got != "none" {
			t.Fatalf("RELEASE_TAG after upgrade: %q", got)
		}

		p.ok("", "helm", "rollback", "--env", "local", "app", "1")
		p.ok("", "kubernetes", "wait", "--env", "local", "web")

		if got := tag(); got != "v1" {
			t.Fatalf("RELEASE_TAG after rollback: %q", got)
		}

		out := p.ok("", "helm", "history", "--env", "local", "app")

		if !strings.Contains(out, "superseded") || !strings.Contains(out, "Rollback to 1") {
			t.Fatalf("history: %s", out)
		}

		forced := strings.Replace(
			config,
			"install: true",
			"install: true\n      forceConflicts: true",
			1,
		)
		p.write("taito.yaml", strings.Replace(forced, "__NAMESPACE__", namespace, 1))

		if out := p.taito(
			"", "helm", "upgrade", "--env", "local", "app",
		); out.code == 0 || !strings.Contains(out.stderr, "unknown flag: --force-conflicts") {
			t.Fatalf("upgrade with forceConflicts: exit status %d\n%s", out.code, out.stderr)
		}

		p.ok("", "environment", "destroy", "--env", "local", "--yes")

		if out := p.taito("", "helm", "history", "--env", "local", "app"); out.code == 0 {
			t.Fatalf("the release is still there: %s", out.stdout)
		}
	})
}
