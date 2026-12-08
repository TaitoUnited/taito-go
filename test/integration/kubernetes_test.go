//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const kubernetesNamespace = "demo"

// The chart runs one busybox container that does nothing, labelled as the
// target of the tests. The image tag of the release shows in RELEASE_TAG.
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
      labels: {app: demo}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: main
          image: busybox:1.37
          command: [sleep, infinity]
          env:
            - name: RELEASE_TAG
              value: {{ .Values.image.tag | quote }}
`,
	"values.yaml": "replicas: 1\n",
}

func TestKubernetesAndHelmCommands(t *testing.T) {
	t.Parallel()

	network, cluster := startBackend(t, k3sImage,
		[]string{"--privileged", "--tmpfs", "/run", "--tmpfs", "/var/run"},
		[]string{"server", "--tls-san", backendHost, "--disable", "traefik,metrics-server,servicelb,local-storage"},
		"kubectl", "get", "serviceaccount", "default", "--namespace", "default")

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
  selector: app=demo
  targets:
    web:
      selector: app=demo
      container: main
      controller: deployment/demo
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
`

	p := newProject(t, strings.Replace(config, "__NAMESPACE__", kubernetesNamespace, 1))

	for name, content := range chartFiles {
		p.write(name, content)
	}

	// The kubeconfig of k3s, with the cluster at its name in the network.
	kubeconfig := filepath.Join(p.root, "kubeconfig")
	access := strings.ReplaceAll(docker(t, "exec", cluster, "cat", "/etc/rancher/k3s/k3s.yaml"), "127.0.0.1", backendHost)

	if err := os.WriteFile(kubeconfig, []byte(access), 0o600); err != nil {
		t.Fatal(err)
	}

	p.setenv("KUBECONFIG", kubeconfig)
	p.tool("kubectl", kubectlImage, network, "KUBECONFIG")
	p.tool("helm", helmImage, network, "KUBECONFIG")

	inCluster("create", "namespace", kubernetesNamespace)
	inCluster("create", "secret", "generic", "demo-server", "--namespace", kubernetesNamespace, "--from-literal=JWT_SECRET=old-value")

	t.Run("a dry run installs nothing", func(t *testing.T) {
		if out := p.ok("", "helm", "upgrade", "--dry-run", "app"); !strings.Contains(out, "kind: Deployment") {
			t.Fatalf("dry run: %s", out)
		}

		if out := p.taito("", "helm", "history", "app"); out.code == 0 {
			t.Fatalf("a dry run installed the release: %s", out.stdout)
		}
	})

	t.Run("apply", func(t *testing.T) {
		p.ok("", "environment", "apply", "--image-tag", "v1")

		if got := p.ok("", "kubernetes", "exec", "web", "printenv", "RELEASE_TAG"); strings.TrimSpace(got) != "v1" {
			t.Fatalf("RELEASE_TAG in the pod: %q", got)
		}
	})

	t.Run("status and show", func(t *testing.T) {
		if out := p.ok("", "kubernetes", "status"); !strings.Contains(out, "demo-") {
			t.Fatalf("status: %s", out)
		}

		if out := p.ok("", "kubernetes", "show", "web"); !strings.Contains(out, "kind: Deployment") {
			t.Fatalf("show: %s", out)
		}
	})

	t.Run("info", func(t *testing.T) {
		if out := p.ok("", "environment", "info"); !strings.Contains(out, "STATUS: deployed") {
			t.Fatalf("info: %s", out)
		}

		text := p.ok("", "environment", "info", "--output", "json")

		var results struct {
			Steps []struct {
				Helm, Action string
				Result       struct {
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

		if step.Helm != "app" || step.Action != "status" || step.Result.Name != "demo" || step.Result.Namespace != kubernetesNamespace ||
			step.Result.Version != 1 || step.Result.Info.Status != "deployed" || step.Result.Manifest != "" || step.Result.Config != nil {
			t.Fatalf("info --output json: %+v\n%s", step, text)
		}
	})

	t.Run("copy files", func(t *testing.T) {
		p.write("seed.txt", "copied by taito\n")
		p.ok("", "kubernetes", "copy-to", "web", "seed.txt", "/tmp/seed.txt")

		if got := p.ok("", "kubernetes", "exec", "web", "cat", "/tmp/seed.txt"); got != "copied by taito\n" {
			t.Fatalf("file in the pod: %q", got)
		}

		p.ok("", "kubernetes", "copy-from", "web", "/tmp/seed.txt", "back.txt")

		if got := p.read("back.txt"); got != "copied by taito\n" {
			t.Fatalf("file copied back: %q", got)
		}
	})

	t.Run("scale, wait and restart", func(t *testing.T) {
		p.ok("", "kubernetes", "scale", "web", "2")
		p.ok("", "kubernetes", "wait", "web")

		first := strings.TrimSpace(p.ok("", "kubernetes", "exec", "web", "0", "hostname"))
		second := strings.TrimSpace(p.ok("", "kubernetes", "exec", "web", "1", "hostname"))

		if first == "" || second == "" || first >= second {
			t.Fatalf("pods are not in name order: %q, %q", first, second)
		}

		p.ok("", "kubernetes", "restart", "web", "1")
		p.ok("", "kubernetes", "wait", "web")

		if pods := inCluster("get", "pods", "--namespace", kubernetesNamespace, "--output", "name"); strings.Contains(pods, second) {
			t.Fatalf("pod %s is still there after restart:\n%s", second, pods)
		}
	})

	t.Run("upgrade after scale", func(t *testing.T) {
		// Helm 4 does not take replicas back from kubectl by itself.
		out := p.taito("", "helm", "upgrade", "app")

		if out.code == 0 || !strings.Contains(out.stderr, ".spec.replicas") || !strings.Contains(out.stderr, "forceConflicts: true") {
			t.Fatalf("upgrade after scale: exit status %d\n%s", out.code, out.stderr)
		}

		forced := strings.Replace(config, "install: true", "install: true\n      forceConflicts: true", 1)
		p.write("taito.yaml", strings.Replace(forced, "__NAMESPACE__", kubernetesNamespace, 1))
		p.ok("", "helm", "upgrade", "app")

		replicas := inCluster("get", "deployment", "demo", "--namespace", kubernetesNamespace, "--output", "jsonpath={.spec.replicas}")

		if replicas != "1" {
			t.Fatalf("replicas after a forced upgrade: %q", replicas)
		}
	})

	t.Run("history and rollback", func(t *testing.T) {
		p.ok("", "helm", "upgrade", "app")

		// Without --image-tag the release has the tag of its values again.
		if got := p.ok("", "kubernetes", "exec", "web", "printenv", "RELEASE_TAG"); strings.TrimSpace(got) != "none" {
			t.Fatalf("RELEASE_TAG after upgrade: %q", got)
		}

		if out := p.ok("", "helm", "history", "app"); !strings.Contains(out, "superseded") || !strings.Contains(out, "deployed") {
			t.Fatalf("history: %s", out)
		}

		p.ok("", "helm", "rollback", "app", "1")
		p.ok("", "kubernetes", "wait", "web")

		if got := p.ok("", "kubernetes", "exec", "web", "printenv", "RELEASE_TAG"); strings.TrimSpace(got) != "v1" {
			t.Fatalf("RELEASE_TAG after rollback: %q", got)
		}
	})

	t.Run("secrets", func(t *testing.T) {
		if got := p.ok("", "secret", "read", "jwt"); got != "old-value" {
			t.Fatalf("secret: %q", got)
		}

		// The value is stored as it is, with its line break.
		p.ok("new value\n", "secret", "write", "jwt")

		if got := p.ok("", "secret", "read", "jwt"); got != "new value\n" {
			t.Fatalf("secret after write: %q", got)
		}

		p.ok("", "secret", "read", "--file", "tmp/jwt", "jwt")

		if got := p.read("tmp/jwt"); got != "new value\n" {
			t.Fatalf("secret file: %q", got)
		}
	})

	t.Run("destroy", func(t *testing.T) {
		p.ok("", "environment", "destroy", "--yes")

		if out := p.taito("", "helm", "history", "app"); out.code == 0 {
			t.Fatalf("the release is still there: %s", out.stdout)
		}
	})
}
