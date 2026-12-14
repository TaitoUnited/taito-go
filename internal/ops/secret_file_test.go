package ops

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func fileSecretConfig(t *testing.T, path string) project.Effective {
	t.Helper()

	return project.Effective{
		Path:        "taito.yaml",
		Directory:   t.TempDir(),
		Environment: project.LocalEnvironment,
		Implicit:    true,
		Secrets:     map[string]project.Secret{"token": {File: &project.FileSecret{Path: path}}},
	}
}

func TestFileSecretStore(t *testing.T) {
	ctx := context.Background()
	config := fileSecretConfig(t, "secrets/local/demo-local-token.secret")
	file := filepath.Join(config.Directory, "secrets", "local", "demo-local-token.secret")

	var trace bytes.Buffer

	providers := Providers{Trace: &trace}

	// A missing file says how to store a value.
	if _, err := providers.ReadSecret(ctx, config, "token"); err == nil ||
		!strings.Contains(
			err.Error(),
			"secrets/local/demo-local-token.secret",
		) || !strings.Contains(err.Error(), "taito-go secret write --create token") {
		t.Fatalf("missing file: %v", err)
	}

	if _, found, err := providers.FindSecret(ctx, config, "token"); found || err != nil {
		t.Fatalf("find missing: %v, %v", found, err)
	}

	// Writing needs --create for a missing file.
	if err := providers.WriteSecret(
		ctx,
		config,
		"token",
		[]byte("value"),
		false,
	); err == nil ||
		!strings.Contains(err.Error(), "--create") {
		t.Fatalf("write without create: %v", err)
	}

	if err := providers.WriteSecret(ctx, config, "token", []byte("value"), true); err != nil {
		t.Fatal(err)
	}

	// The value is stored as is, without a newline, readable by the user
	// only, in a directory that only the user may enter.
	if data, err := os.ReadFile(file); err != nil || string(data) != "value" {
		t.Fatalf("file %q: %v", data, err)
	}

	for path, want := range map[string]os.FileMode{file: 0o600, filepath.Dir(file): 0o700, filepath.Dir(filepath.Dir(file)): 0o700} {
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: mode %v, want %v: %v", path, info.Mode().Perm(), want, err)
		}
	}

	if err := providers.WriteSecret(ctx, config, "token", []byte("new\n"), false); err != nil {
		t.Fatal(err)
	}

	if value, err := providers.ReadSecret(
		ctx,
		config,
		"token",
	); err != nil ||
		string(value) != "new\n" {
		t.Fatalf("read %q: %v", value, err)
	}

	// The trace names the file, never the value.
	if text := trace.String(); !strings.Contains(text, file) || strings.Contains(text, "value\n") ||
		strings.Contains(text, "new\n") {
		t.Errorf("trace %q", text)
	}

	// The file store has no command; plans name the file.
	if path, ok, err := SecretFile(config, "token"); !ok || err != nil || path != file {
		t.Errorf("SecretFile = %q, %v, %v", path, ok, err)
	}
}

func TestFileSecretStaysInsideTheProject(t *testing.T) {
	ctx := context.Background()

	for _, path := range []string{"../outside.secret", "/etc/passwd"} {
		config := fileSecretConfig(t, path)

		if err := (Providers{}).WriteSecret(
			ctx,
			config,
			"token",
			[]byte("x"),
			true,
		); err == nil ||
			!strings.Contains(err.Error(), "outside the project") {
			t.Errorf("%s: %v", path, err)
		}
	}

	// A symbolic link that leads outside the project is refused; one inside
	// it is followed.
	config := fileSecretConfig(t, "secrets/local/token.secret")
	outside := t.TempDir()

	if err := os.Symlink(outside, filepath.Join(config.Directory, "secrets")); err != nil {
		t.Fatal(err)
	}

	if err := (Providers{}).WriteSecret(
		ctx,
		config,
		"token",
		[]byte("x"),
		true,
	); err == nil ||
		!strings.Contains(err.Error(), "outside the project") {
		t.Errorf("link outside: %v", err)
	}

	if _, err := os.Stat(
		filepath.Join(outside, "local", "token.secret"),
	); !errors.Is(
		err,
		os.ErrNotExist,
	) {
		t.Errorf("wrote outside the project: %v", err)
	}

	config = fileSecretConfig(t, "secrets/local/token.secret")

	if err := os.MkdirAll(filepath.Join(config.Directory, "store"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink("store", filepath.Join(config.Directory, "secrets")); err != nil {
		t.Fatal(err)
	}

	if err := (Providers{}).WriteSecret(ctx, config, "token", []byte("x"), true); err != nil {
		t.Errorf("link inside: %v", err)
	}
}

func TestRemoteStoresNeedAnEnvironment(t *testing.T) {
	ctx := context.Background()
	config := project.Effective{
		Path:        "taito.yaml",
		Directory:   t.TempDir(),
		Environment: project.LocalEnvironment,
		Implicit:    true,
		Secrets: map[string]project.Secret{
			"google": {Google: &project.GoogleSecret{Project: "demo", Name: "token"}},
			"kube":   {Kubernetes: &project.KubernetesSecret{Name: "demo", Key: "TOKEN"}},
		},
		Kubernetes: &project.Kubernetes{Context: "ctx", Namespace: "ns"},
		Databases: map[string]project.Database{
			"cloud": {
				Dialect: "postgres",
				Host:    "127.0.0.1",
				Name:    "demo",
				Proxy: &project.DatabaseProxy{
					CloudSQL: &project.CloudSQLProxy{Project: "p", Region: "r", Instance: "i"},
				},
			},
		},
	}

	var required EnvironmentRequired

	for name, err := range map[string]error{
		"read google": func() error { _, err := (Providers{}).ReadSecret(ctx, config, "google"); return err }(),
		"write kube":  (Providers{}).WriteSecret(ctx, config, "kube", nil, true),
		"plan google": func() error { _, err := (Providers{}).SecretCommand(config, "google", false); return err }(),
		"database":    func() error { _, err := (Providers{}).DatabaseConnection(ctx, config, "cloud", false); return err }(),
		"proxy":       func() error { _, _, err := (Providers{}).DatabaseProxy(ctx, config, "cloud", "5432"); return err }(),
		"kubernetes":  func() error { _, err := (Providers{}).Kubernetes(config); return err }(),
	} {
		if !errors.As(err, &required) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// With --env, even local, the stores are reached.
	config.Implicit = false

	if _, err := (Providers{}).SecretCommand(config, "google", false); err != nil {
		t.Errorf("explicit: %v", err)
	}
}
