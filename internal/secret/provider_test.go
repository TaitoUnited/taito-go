package secret

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

var ctx = context.Background()

func kubernetes(runner *processtest.Runner) Kubernetes {
	return Kubernetes{Scope: kube.Scope{Context: "ctx", Namespace: "ns", Runner: runner}}
}

func TestKubernetesRead(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "secret").
		Returns(`{"data": {"token": "` + base64.StdEncoding.EncodeToString([]byte("value")) + `"}}`)
	data, found, err := kubernetes(runner).Read(ctx, "app")

	if err != nil || !found || string(data["token"]) != "value" {
		t.Fatalf("Read = %q, %v, %v", data, found, err)
	}

	if got := runner.Text(); got != "kubectl --context ctx --namespace ns get secret --ignore-not-found -o json -- app" {
		t.Fatalf("command = %s", got)
	}
}

func TestKubernetesReadMissingAndForbidden(t *testing.T) {
	runner := &processtest.Runner{}
	_, found, err := kubernetes(runner).Read(ctx, "missing")

	if err != nil || found {
		t.Fatalf("missing secret: found=%v err=%v", found, err)
	}

	runner = &processtest.Runner{}
	runner.On("kubectl").Fails(1, `Error from server (Forbidden): secrets "app" is forbidden`)
	_, _, err = kubernetes(runner).Read(ctx, "app")

	if err == nil || !strings.HasSuffix(err.Error(), "permission denied") {
		t.Fatalf("error = %v", err)
	}
}

func TestKubernetesWriteCreatesMissingSecret(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "create", "namespace").
		Fails(1, "AlreadyExists")

	if err := kubernetes(
		runner,
	).Write(ctx, "app", map[string][]byte{"token": []byte("v")}, true); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kubectl --context ctx --namespace ns get secret --ignore-not-found -o json -- app",
		"kubectl --context ctx --namespace ns create namespace -- ns",
		"kubectl --context ctx --namespace ns create --filename=-",
	}

	if got := runner.Text(); got != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", got)
	}

	if input := runner.Inputs[2]; !strings.Contains(input, `"kind":"Secret"`) ||
		!strings.Contains(input, `"token":"dg=="`) {
		t.Fatalf("manifest = %s", input)
	}
}

func TestKubernetesWriteRestrictsTheServiceAccountOfANewNamespace(t *testing.T) {
	serviceAccountRetryDelay = time.Millisecond
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "patch", "serviceaccount").
		Fails(1, `Error from server (NotFound): serviceaccounts "default" not found`).
		Once()

	if err := kubernetes(
		runner,
	).Write(ctx, "app", map[string][]byte{"token": []byte("v")}, true); err != nil {
		t.Fatal(err)
	}

	if got := strings.Count(runner.Text(), "patch serviceaccount default"); got != 2 {
		t.Fatalf("commands:\n%s", runner.Text())
	}

	runner = &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "patch", "serviceaccount").
		Fails(1, "Error from server (Forbidden)")

	if err := kubernetes(
		runner,
	).Write(ctx, "app", nil, true); err == nil ||
		strings.Contains(runner.Text(), "create --filename") {
		t.Fatalf("error = %v, commands:\n%s", err, runner.Text())
	}
}

func TestKubernetesWritePatchesExistingSecret(t *testing.T) {
	runner := &processtest.Runner{}

	if err := kubernetes(
		runner,
	).Write(ctx, "app", map[string][]byte{"token": []byte("v")}, false); err != nil {
		t.Fatal(err)
	}

	if got := runner.Text(); got != "kubectl --context ctx --namespace ns patch secret --type=merge --patch-file=/dev/stdin -- app" {
		t.Fatalf("command = %s", got)
	}

	if got := runner.Inputs[0]; got != `{"data":{"token":"dg=="}}` {
		t.Fatalf("patch = %s", got)
	}
}

func google(runner *processtest.Runner) Google {
	return Google{Client: gcloud.Client{Runner: runner}, Project: "p"}
}

func TestGoogleRead(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud").Returns(base64.RawURLEncoding.EncodeToString([]byte("secret?")) + "\n")
	value, found, err := google(runner).Read(ctx, "db")

	if err != nil || !found || string(value) != "secret?" {
		t.Fatalf("Read = %q, %v, %v", value, found, err)
	}

	runner = &processtest.Runner{}
	runner.On("gcloud").Fails(1, "ERROR: NOT_FOUND: Secret [db] not found")

	if _, found, err := google(runner).Read(ctx, "db"); err != nil || found {
		t.Fatalf("missing secret: found=%v err=%v", found, err)
	}
}

func TestGoogleWriteCreatesMissingSecret(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud", "--project=p", "secrets", "versions", "add").
		Fails(1, "NOT_FOUND: no secret")

	if err := google(runner).Write(ctx, "db", []byte("v"), true); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"gcloud --project=p secrets versions add db --data-file=-",
		"gcloud --project=p secrets create db --replication-policy=automatic --data-file=-",
	}

	if got := runner.Text(); got != strings.Join(want, "\n") {
		t.Fatalf("commands:\n%s", got)
	}

	if runner.Inputs[1] != "v" {
		t.Fatalf("create input = %q", runner.Inputs[1])
	}
}

func TestGoogleWriteReportsPermissionDenied(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud").Fails(1, "PERMISSION_DENIED: no")
	err := google(runner).Write(ctx, "db", []byte("v"), true)

	if err == nil || !strings.HasSuffix(err.Error(), "permission denied") {
		t.Fatalf("error = %v", err)
	}
}
