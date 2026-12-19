//go:build e2e

package e2e

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	gkeCluster = "taito-e2e-gke"
	gkeZone    = "europe-north1-a"
)

// cluster is the cluster of the sandbox, reached from a copy of a fixture
// project with a kubeconfig of its own.
type cluster struct {
	*sandbox

	image string
}

// newCluster copies the fixture project testdata/NAME into a temporary
// directory and points kubectl at the cluster of the sandbox, which is
// always on. The tools run in the taito-tools image, which has the
// credential plugin of kubectl for the cluster.
func newCluster(t *testing.T, fixture string) *cluster {
	t.Helper()

	box := newSandbox(t)

	image := os.Getenv("TAITO_TOOLS_IMAGE")

	if image == "" {
		image = "taito-tools:gcp"
	}

	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skipf("no %s image; build it with docker/tools/build gcp", image)
	}

	if out := box.tool(
		"gcloud", "container", "clusters", "list", "--format=value(name,status)",
	); !strings.Contains(out, gkeCluster+"\tRUNNING") {
		t.Fatalf("the cluster %s is not running (%q)", gkeCluster, strings.TrimSpace(out))
	}

	source, err := filepath.Abs(filepath.Join("testdata", fixture))

	if err != nil {
		t.Fatal(err)
	}

	// A copy, as Taito writes the rendered values into the project.
	box.directory = filepath.Join(t.TempDir(), "project")

	if err := os.CopyFS(box.directory, os.DirFS(source)); err != nil {
		t.Fatal(err)
	}

	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	box.env = append(
		box.env,
		"KUBECONFIG="+kubeconfig,
		"TAITO_TOOLS=container",
		"TAITO_TOOLS_IMAGE="+image,
	)

	// gcloud of this computer writes the kubeconfig; the plugin that it
	// names runs in the image.
	if out, err := box.run(
		"gcloud", "container", "clusters", "get-credentials", gkeCluster, "--zone", gkeZone,
	); err != nil {
		t.Fatalf("get the credentials of the cluster: %v\n%s", err, tail(out, 20))
	}

	return &cluster{sandbox: box, image: image}
}

// kubectl runs kubectl of the image with the kubeconfig and the
// credentials of the sandbox, for what no Taito command does.
func (c *cluster) kubectl(args ...string) (string, error) {
	return c.kubectlInput("", args...)
}

// kubectlInput is kubectl with input on stdin, such as a manifest for
// "apply --filename -".
func (c *cluster) kubectlInput(input string, args ...string) (string, error) {
	var mounts []string

	for _, entry := range c.env {
		name, value, _ := strings.Cut(entry, "=")

		switch name {
		case "CLOUDSDK_CONFIG", "GOOGLE_APPLICATION_CREDENTIALS", "KUBECONFIG":
			mounts = append(mounts, "--env", entry)

			if name != "GOOGLE_APPLICATION_CREDENTIALS" {
				mounts = append(mounts, "--volume", value+":"+value)
			}
		}
	}

	run := append([]string{
		"run", "--rm", "--interactive", "--env", "HOME=/tmp",
		"--user", strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()),
	}, mounts...)

	return c.runInput(input, "docker", append(append(run, c.image, "kubectl"), args...)...)
}

// namespace creates a namespace labelled taito-e2e, and deletes it when
// the test ends. It fails when the namespace exists.
func (c *cluster) namespace(t *testing.T, name string) {
	t.Helper()

	// A namespace that exists already is not the test's to delete.
	if out, err := c.kubectl("create", "namespace", name); err != nil {
		t.Fatalf("create the namespace %s: %v\n%s", name, err, tail(out, 20))
	}

	t.Cleanup(func() {
		if out, err := c.kubectl(
			"delete", "namespace", name, "--ignore-not-found", "--wait=false",
		); err != nil {
			t.Errorf("namespace %s may be left behind: %v\n%s", name, err, tail(out, 10))
		}
	})

	if out, err := c.kubectl("label", "namespace", name, "taito-e2e=true"); err != nil {
		t.Fatalf("label the namespace %s: %v\n%s", name, err, tail(out, 20))
	}
}

// TestKubernetesEnvironment runs a Helm release with rendered values and a
// secret of the Kubernetes store on the cluster of the sandbox, in a
// namespace of its own.
func TestKubernetesEnvironment(t *testing.T) {
	box := newCluster(t, "gke")
	kubectl := box.kubectl

	env := fmt.Sprintf("pr-%d", time.Now().Unix()%100000)
	namespace := "taito-e2e-" + env

	t.Logf("environment %s, namespace %s", env, namespace)
	box.namespace(t, namespace)

	// inPod runs a command in the pod of the target until it prints
	// want: after a rollout the old pod answers for a moment, and after a
	// restart there is none.
	inPod := func(command, want string) {
		t.Helper()

		var got string

		for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); {
			out, err := box.run(
				box.binary, "kubernetes", "exec", "--env", env, "web", "sh", "-c", command,
			)

			if got = strings.TrimSpace(out); err == nil && got == want {
				return
			}

			time.Sleep(2 * time.Second)
		}

		t.Errorf("%s in the pod: %q, want %q", command, tail(got, 5), want)
	}

	t.Run("apply generates the secret and installs the release", func(t *testing.T) {
		box.taito("env", "apply:"+env, "--yes", "--image-tag", "v1")

		inPod("echo $RELEASE_TAG/$GREETING/${#SESSION_KEY}", "v1/hello from "+env+"/32")

		if out := box.taito("helm", "history", "--env", env, "app"); !strings.Contains(
			out, "deployed",
		) {
			t.Errorf("history:\n%s", tail(out, 10))
		}
	})

	t.Run("status and secret read reach the cluster", func(t *testing.T) {
		if out := box.taito("status:" + env); !strings.Contains(out, "web-") ||
			!strings.Contains(out, "Running") {
			t.Errorf("status:\n%s", tail(out, 20))
		}

		if got := strings.TrimSpace(
			box.taito("secret", "read", "--env", env, "session"),
		); len(got) != 32 {
			t.Errorf("the secret has %d characters", len(got))
		}
	})

	// Two environments of the pattern pr-* run side by side, each in its
	// namespace with its own secret, and destroying one leaves the other.
	t.Run("a second pull request environment runs beside the first", func(t *testing.T) {
		other := fmt.Sprintf("pr-%d", (time.Now().Unix()+1)%100000)
		box.namespace(t, "taito-e2e-"+other)

		box.taito("env", "apply:"+other, "--yes", "--image-tag", "v9")

		first := strings.TrimSpace(box.taito("secret", "read", "--env", env, "session"))
		second := strings.TrimSpace(box.taito("secret", "read", "--env", other, "session"))

		if first == second {
			t.Error("the environments share the value of the secret")
		}

		if out, err := box.run(box.binary, "kubernetes", "exec", "--env", other, "web", "sh",
			"-c", "echo $RELEASE_TAG/$GREETING"); err != nil ||
			strings.TrimSpace(out) != "v9/hello from "+other {
			t.Errorf("the second environment: %v\n%s", err, tail(out, 5))
		}

		box.taito("env", "destroy:"+other, "--yes", "--secrets")
		inPod("echo $RELEASE_TAG", "v1")
	})

	t.Run("deploy, restart and rollback change the pod", func(_ *testing.T) {
		box.taito("deploy", "--env", env, "--image-tag", "v2", "--yes", "provision")
		inPod("echo $RELEASE_TAG", "v2")

		box.taito("restart:web:" + env)
		inPod("echo $RELEASE_TAG", "v2")

		box.taito("helm", "rollback", "--env", env, "app", "1")
		inPod("echo $RELEASE_TAG", "v1")
	})

	// Helm reads the rendered file of render.files and --render, in which
	// the later file wins, and then the files of --values.
	t.Run("deploy adds the values files of --render and --values", func(t *testing.T) {
		box.taito("deploy", "--env", env, "--image-tag", "v3", "--yes",
			"--render", "scripts/helm-pr.yaml", "provision")
		inPod("echo $RELEASE_TAG/$GREETING", "v3/rendered for "+env)

		box.taito("deploy", "--env", env, "--image-tag", "v4", "--yes",
			"--render", "scripts/helm-pr.yaml", "--values", "helm/override.yaml", "provision")
		inPod("echo $RELEASE_TAG/$GREETING", "v4/from the values file")

		revisions := func() int {
			out := box.taito("helm", "history", "--env", env, "app")

			return strings.Count(out, "\n") - 1
		}
		before := revisions()

		unknown := filepath.Join(box.directory, "scripts", "helm-unknown.yaml")

		if err := os.WriteFile(unknown, []byte("greeting: ${NO_SUCH_NAME}\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		out, err := box.run(box.binary, "deploy", "--env", env, "--image-tag", "v5", "--yes",
			"--render", "scripts/helm-unknown.yaml", "provision")

		if err == nil || !strings.Contains(out, "NO_SUCH_NAME") {
			t.Errorf("deploy with an unknown name in --render: %v\n%s", err, tail(out, 20))
		}

		if strings.Contains(out, "helm") && strings.Contains(out, "upgrade --install") {
			t.Errorf("deploy ran Helm:\n%s", tail(out, 20))
		}

		if after := revisions(); after != before {
			t.Errorf(
				"the release has %d revisions after the failed deploy, %d before",
				after,
				before,
			)
		}

		inPod("echo $RELEASE_TAG/$GREETING", "v4/from the values file")
	})

	// A deployment that the cluster refuses fails, leaves the pod as it
	// was, and a rollback returns to the last good revision.
	t.Run("a failed deploy fails and rollback recovers", func(t *testing.T) {
		invalid := filepath.Join(box.directory, "helm", "invalid.yaml")

		if err := os.WriteFile(invalid, []byte("replicas: -1\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		out, err := box.run(box.binary, "deploy", "--env", env, "--image-tag", "bad", "--yes",
			"--values", "helm/invalid.yaml", "provision")

		if err == nil {
			t.Fatalf("the invalid deploy succeeded:\n%s", tail(out, 20))
		}

		history := box.taito("helm", "history", "--env", env, "app")

		if !strings.Contains(history, "failed") {
			t.Errorf("the history has no failed revision:\n%s", tail(history, 10))
		}

		inPod("echo $RELEASE_TAG", "v4")

		fields := strings.Fields(history[strings.LastIndex(strings.TrimSpace(history), "\n")+1:])

		if len(fields) == 0 {
			t.Fatalf("no revisions:\n%s", history)
		}

		last, _ := strconv.Atoi(fields[0])
		box.taito("helm", "rollback", "--env", env, "app", strconv.Itoa(last-1))

		after := strings.TrimSpace(box.taito("helm", "history", "--env", env, "app"))

		if latest := after[strings.LastIndex(after, "\n")+1:]; !strings.Contains(
			latest,
			"deployed",
		) ||
			!strings.Contains(latest, "Rollback to "+strconv.Itoa(last-1)) {
			t.Errorf("history after the rollback:\n%s", tail(after, 10))
		}

		inPod("echo $RELEASE_TAG/$GREETING", "v4/from the values file")
	})

	t.Run("kubernetes commands reach the pod", func(t *testing.T) {
		if out := box.taito("kubernetes", "show", "--env", env, "web"); !strings.Contains(
			out, "kind: Deployment",
		) {
			t.Errorf("show:\n%s", tail(out, 10))
		}

		box.taito("kubernetes", "wait", "--env", env, "web", "60s")

		// Logs follows the log until Ctrl-C.
		logs := box.start("logs:web:" + env)

		time.Sleep(8 * time.Second)

		if out := logs(); !strings.Contains(out, "started") {
			t.Errorf("logs:\n%s", tail(out, 20))
		}

		local := filepath.Join(box.directory, "note.txt")

		if err := os.WriteFile(local, []byte("copied in\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		box.taito("kubernetes", "copy-to", "--env", env, "web", local, "/tmp/note.txt")
		inPod("cat /tmp/note.txt", "copied in")

		copied := filepath.Join(box.directory, "index.html")
		box.taito("kubernetes", "copy-from", "--env", env, "web", "/www/index.html", copied)

		if data, err := os.ReadFile(copied); err != nil || string(data) != "served\n" {
			t.Errorf("copy-from: %q: %v", data, err)
		}

		// A forward serves the port of the pod on 127.0.0.1 until Ctrl-C,
		// and leaves no process or container behind.
		const port = "28080"

		forward := box.start("kubernetes", "forward", "--env", env, "web", port+":8080")
		body := ""

		for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
			if response, err := http.Get("http://127.0.0.1:" + port + "/"); err == nil {
				data, _ := io.ReadAll(response.Body)
				_ = response.Body.Close()
				body = string(data)

				break
			}

			time.Sleep(time.Second)
		}

		out := forward()

		if body != "served\n" {
			t.Errorf("the forwarded port served %q:\n%s", body, tail(out, 20))
		}

		if connection, err := net.DialTimeout(
			"tcp", "127.0.0.1:"+port, time.Second,
		); err == nil {
			_ = connection.Close()

			t.Errorf("port %s is still open after the forward ended", port)
		}

		if out, err := box.run("docker", "ps", "--quiet", "--filter",
			"ancestor="+box.image); err != nil || strings.TrimSpace(out) != "" {
			t.Errorf("containers of the tools image are left: %v\n%s", err, out)
		}

		// Scale sets the replicas until the next deployment.
		pods := func(want int) {
			t.Helper()

			var out string

			for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); {
				out, _ = kubectl("get", "pods", "--namespace", namespace, "--selector",
					"app=web", "--field-selector", "status.phase=Running", "--output", "name")

				if strings.Count(strings.TrimSpace(out), "pod/") == want {
					return
				}

				time.Sleep(2 * time.Second)
			}

			t.Errorf("want %d running pods:\n%s", want, out)
		}

		box.taito("kubernetes", "scale", "--env", env, "web", "2")
		box.taito("kubernetes", "wait", "--env", env, "web")
		pods(2)
		box.taito("kubernetes", "scale", "--env", env, "web", "1")
		pods(1)
	})

	// The secret commands round trip a value through the Kubernetes store.
	t.Run("secret write, read, generate and export round trip", func(t *testing.T) {
		box.taitoInput("written by the test", "secret", "write", "--env", env, "session")

		file := filepath.Join(t.TempDir(), "session")
		box.taito("secret", "read", "--env", env, "--file", file, "session")

		if data, err := os.ReadFile(file); err != nil || string(data) != "written by the test" {
			t.Errorf("read --file: %q: %v", data, err)
		}

		box.taito(
			"secret",
			"generate",
			"--env",
			env,
			"--replace",
			"--yes",
			"--length",
			"20",
			"session",
		)

		if got := strings.TrimSpace(
			box.taito("secret", "read", "--env", env, "session"),
		); len(got) != 20 || got == "written by the test" {
			t.Errorf("the generated secret has %d characters", len(got))
		}

		directory := filepath.Join(t.TempDir(), "secrets")
		box.taito("secret", "export", "--env", env, "--all", "--dir", directory)

		if data, err := os.ReadFile(filepath.Join(directory, "session")); err != nil ||
			len(data) != 20 {
			t.Errorf("export: %d bytes: %v", len(data), err)
		}

		// The pod reads the new value after a restart.
		box.taito("restart:web:" + env)
		inPod("echo ${#SESSION_KEY}", "20")
	})

	// stop:ENV, the short form of environment down, removes the release
	// and keeps the secret; deploy brings it back.
	t.Run("stop removes the release and deploy brings it back", func(t *testing.T) {
		box.taito("stop:"+env, "--yes")

		if out, err := kubectl(
			"get", "deployments", "--namespace", namespace, "--output", "name",
		); err != nil || strings.Contains(out, "web") {
			t.Errorf("left after stop: %v\n%s", err, out)
		}

		if got := strings.TrimSpace(
			box.taito("secret", "read", "--env", env, "session"),
		); len(got) != 20 {
			t.Errorf("stop changed the secret: %d characters", len(got))
		}

		box.taito("deploy", "--env", env, "--image-tag", "v6", "--yes", "provision")
		inPod("echo $RELEASE_TAG/${#SESSION_KEY}", "v6/20")
	})

	// Taito removes its key and leaves the Secret object, which may hold
	// keys of others.
	t.Run("destroy removes the release and the key of the secret", func(t *testing.T) {
		box.taito("env", "destroy:"+env, "--yes", "--secrets")

		if out, err := kubectl(
			"get", "deployments", "--namespace", namespace, "--output", "name",
		); err != nil || strings.Contains(out, "web") {
			t.Errorf("left in the namespace: %v\n%s", err, out)
		}

		if out, err := kubectl(
			"get", "secret", "web-secrets", "--namespace", namespace, "--ignore-not-found",
			"--output", "jsonpath={.data}",
		); err != nil || strings.Contains(out, "SESSION_KEY") {
			t.Errorf("the key is still in the secret: %v\n%s", err, tail(out, 3))
		}
	})
}

// TestAuth signs in for the environment of the GKE project with a
// kubeconfig that does not exist yet, in the tools image and with the
// tools of this computer. The sign-in of gcloud is in order already, so
// auth only adds the context of the cluster, and the next run skips both.
func TestAuth(t *testing.T) {
	for _, mode := range []string{"container", "host"} {
		t.Run(mode, func(t *testing.T) {
			box := newCluster(t, "gke")

			if mode == "host" {
				if _, err := exec.LookPath("kubectl"); err != nil {
					t.Skip("no kubectl on this computer")
				}
			}

			kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
			box.env = append(box.env, "KUBECONFIG="+kubeconfig, "TAITO_TOOLS="+mode)
			context := "gke_" + sandboxProject + "_" + gkeZone + "_" + gkeCluster

			out := box.taito("auth", "--env", "dev")

			for _, want := range []string{
				"Google Cloud: in order", "Kubernetes context " + context + ": done",
			} {
				if !strings.Contains(out, want) {
					t.Errorf("auth does not print %q:\n%s", want, tail(out, 20))
				}
			}

			if data, err := os.ReadFile(kubeconfig); err != nil ||
				!strings.Contains(string(data), "name: "+context) {
				t.Errorf("the kubeconfig lacks the context: %v", err)
			}

			if out := box.taito("auth", "--env", "dev"); !strings.Contains(
				out, "Kubernetes context "+context+": in order",
			) {
				t.Errorf("the second auth:\n%s", tail(out, 20))
			}
		})
	}
}
