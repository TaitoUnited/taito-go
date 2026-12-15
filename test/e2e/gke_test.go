//go:build e2e

package e2e

import (
	"fmt"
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

// TestKubernetesEnvironment runs a Helm release with rendered values and a
// secret of the Kubernetes store on the cluster of the sandbox, which is
// always on, in a namespace of its own. The tools run in the taito-tools
// image, which has the credential plugin of kubectl for the cluster.
func TestKubernetesEnvironment(t *testing.T) {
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

	fixture, err := filepath.Abs(filepath.Join("testdata", "gke"))

	if err != nil {
		t.Fatal(err)
	}

	// A copy, as Taito writes the rendered values into the project.
	box.directory = filepath.Join(t.TempDir(), "project")

	if err := os.CopyFS(box.directory, os.DirFS(fixture)); err != nil {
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

	// kubectl runs kubectl of the image with the kubeconfig and the
	// credentials of the sandbox, for what no Taito command does.
	kubectl := func(args ...string) (string, error) {
		var mounts []string

		for _, entry := range box.env {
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
			"run", "--rm", "--env", "HOME=/tmp",
			"--user", strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()),
		}, mounts...)

		return box.run("docker", append(append(run, image, "kubectl"), args...)...)
	}

	env := fmt.Sprintf("pr-%d", time.Now().Unix()%100000)
	namespace := "taito-e2e-" + env

	t.Logf("environment %s, namespace %s", env, namespace)

	t.Cleanup(func() {
		if out, err := kubectl(
			"delete", "namespace", namespace, "--ignore-not-found", "--wait=false",
		); err != nil {
			t.Errorf("namespace %s may be left behind: %v\n%s", namespace, err, tail(out, 10))
		}
	})

	if out, err := kubectl("create", "namespace", namespace); err != nil {
		t.Fatalf("create the namespace: %v\n%s", err, tail(out, 20))
	}

	if out, err := kubectl("label", "namespace", namespace, "taito-e2e=true"); err != nil {
		t.Fatalf("label the namespace: %v\n%s", err, tail(out, 20))
	}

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

	t.Run("deploy, restart and rollback change the pod", func(_ *testing.T) {
		box.taito("deploy", "--env", env, "--image-tag", "v2", "--yes", "provision")
		inPod("echo $RELEASE_TAG", "v2")

		box.taito("restart:web:" + env)
		inPod("echo $RELEASE_TAG", "v2")

		box.taito("helm", "rollback", "--env", env, "app", "1")
		inPod("echo $RELEASE_TAG", "v1")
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
