package secret

import (
	"context"
	"errors"
	"github.com/TaitoUnited/taito-go/internal/process"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/aws"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// The stores are interchangeable.
var (
	_ Store = KubernetesStore{}
	_ Store = GoogleStore{}
	_ Store = AWSStore{}
	_ Store = FileStore{}
	_ Store = AzureStore{}
)

func TestSplitName(t *testing.T) {
	for name, want := range map[string][2]string{
		"app_db.password":   {"app-db", "password"},
		"token":             {"token", "token"},
		"app.cert.METHOD":   {"app", "cert.METHOD"},
		"app-db.secret_key": {"app-db", "secret-key"},
	} {
		group, property, err := SplitName(name)

		if err != nil || group != want[0] || property != want[1] {
			t.Errorf("%s = %q %q %v", name, group, property, err)
		}
	}

	if _, _, err := SplitName(".x"); err == nil {
		t.Error("accepted an empty group")
	}
}

func TestBackupsSkipRegenerableValues(t *testing.T) {
	runner := &processtest.Runner{}
	store := GoogleStore{Project: "p", Runner: runner, Backup: true}

	if err := store.Write(
		context.Background(),
		"dev",
		"app.password",
		"random",
		[]byte("x"),
	); err != nil ||
		len(runner.Calls) != 0 {
		t.Fatalf("backed up a random value: %v %q", err, runner.Lines())
	}

	awsStore := AWSStore{
		Location: "l",
		Client:   AWS{Client: aws.Client{Runner: runner, Region: "r"}},
		Backup:   true,
	}

	if err := awsStore.Write(
		context.Background(),
		"dev",
		"app.password",
		"random-words",
		[]byte("x"),
	); err != nil ||
		len(runner.Calls) != 0 {
		t.Fatalf("backed up a random value: %v %q", err, runner.Lines())
	}
}

func TestAWSStoreFallsBackToTheSharedNamespace(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "secretsmanager", "get-secret-value", "--secret-id", "/l/dev/app.token").
		Fails(254, "An error occurred (ResourceNotFoundException)")
	runner.On("aws", "--region", "r", "secretsmanager", "get-secret-value", "--secret-id", "/l/devops/app.token").
		Returns(`{"SecretString": "shared"}`)
	store := AWSStore{
		Location: "l",
		Client:   AWS{Client: aws.Client{Runner: runner, Region: "r"}},
		Fallback: "devops",
	}

	if value, err := store.Read(
		context.Background(),
		"dev",
		"app.token",
		"",
	); err != nil ||
		value != "shared" {
		t.Fatalf("value = %q, %v (%q)", value, err, runner.Lines())
	}
}

func TestFileStore(t *testing.T) {
	directory := t.TempDir()
	fetched := ""
	store := FileStore{
		Directory: directory,
		Env:       "dev",
		Fetch:     func(_ context.Context, name, _ string) error { fetched = name; return nil },
	}
	ctx := context.Background()

	if err := store.Write(ctx, "", "app_db.cert", "file", []byte("PEM")); err != nil {
		t.Fatal(err)
	}

	for _, file := range []string{"dev/app-db.cert", "changed/dev/app-db.cert"} {
		if data, err := os.ReadFile(
			filepath.Join(directory, file),
		); err != nil ||
			string(data) != "PEM" {
			t.Fatalf("%s = %q, %v", file, data, err)
		}
	}

	if value, err := store.Read(
		ctx, "", "app-db.cert", "file",
	); err != nil || value != "UEVN" || fetched != "app-db.cert" {
		t.Fatalf("read %q, %v, fetched %q", value, err, fetched)
	}

	if err := store.Delete(ctx, "", "app-db.cert"); err != nil {
		t.Fatal(err)
	}

	// The copy for Docker Compose goes too.
	if _, err := os.Stat(
		filepath.Join(directory, "changed", "dev", "app-db.cert"),
	); !errors.Is(
		err,
		os.ErrNotExist,
	) {
		t.Fatalf("the changed copy remains: %v", err)
	}

	if value, err := store.Read(ctx, "", "app-db.cert", "manual"); err != nil || value != "" {
		t.Fatalf("deleted value = %q, %v", value, err)
	}

	store.Fetch = func(context.Context, string, string) error { return process.Interrupted{Signal: os.Interrupt} }

	if _, err := store.Read(ctx, "", "app-db.cert", "manual"); !process.IsInterrupted(ctx, err) {
		t.Fatalf("a failed fetch reads as %v", err)
	}
}

// A name never reaches a file outside the directory of the environment.
func TestFileStoreRejectsPaths(t *testing.T) {
	directory := t.TempDir()
	outside := filepath.Join(directory, "outside.y")

	if err := os.WriteFile(outside, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := FileStore{Directory: filepath.Join(directory, "secrets"), Env: "dev"}
	ctx := context.Background()

	for _, name := range []string{"x/../../../outside.y", "a/b.c"} {
		if value, err := store.Read(ctx, "", name, "manual"); err == nil {
			t.Errorf("read %s: %q", name, value)
		}

		if err := store.Delete(ctx, "", name); err == nil {
			t.Errorf("deleted %s", name)
		}

		if err := store.Write(ctx, "", name, "manual", []byte("x")); err == nil {
			t.Errorf("wrote %s", name)
		}
	}

	if data, err := os.ReadFile(outside); err != nil || string(data) != "keep" {
		t.Fatalf("outside = %q, %v", data, err)
	}
}

func TestAzureStoreIsReadOnly(t *testing.T) {
	store := AzureStore{Token: func(context.Context) (string, error) { return "token", nil }}
	ctx := context.Background()

	if value, err := store.Read(
		ctx, "", "azure-access-token.ossRdbms", "",
	); err != nil || value != "token" {
		t.Fatalf("token = %q, %v", value, err)
	}

	if value, err := store.Read(ctx, "", "other.value", ""); err != nil || value != "" {
		t.Fatalf("other = %q, %v", value, err)
	}

	if err := store.Write(ctx, "", "a.b", "manual", nil); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("write: %v", err)
	}
}

func TestKubernetesStoreDeleteReportsFailures(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("kubectl").Fails(1, `Error from server (NotFound): secrets "app" not found`)
	store := KubernetesStore{Context: "c", Runner: runner}

	if err := store.Delete(context.Background(), "ns", "app.token"); err != nil {
		t.Fatalf("a missing Secret: %v", err)
	}

	if want := `kubectl --context c --namespace ns patch secret --type=merge --patch-file=/dev/stdin -- app`; runner.Text() != want {
		t.Fatalf("ran %q", runner.Text())
	}

	if input := runner.Inputs[0]; input != `{"data":{"token":null,"token.METHOD":null}}` {
		t.Fatalf("patch %s", input)
	}

	runner = &processtest.Runner{}
	runner.On("kubectl").Fails(1, `Error from server (Forbidden): secrets "app" is forbidden`)
	store.Runner = runner

	if err := store.Delete(
		context.Background(),
		"ns",
		"app.token",
	); err == nil ||
		!strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("a forbidden delete: %v", err)
	}
}
