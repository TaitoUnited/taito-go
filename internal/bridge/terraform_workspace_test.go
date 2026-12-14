package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestTerraformWorkspaceLocksSharedVariables(t *testing.T) {
	root := t.TempDir()
	t.Setenv("taito_home_path", filepath.Join(root, "home"))
	t.Setenv("taito_host_project_path", filepath.Join(root, "host project"))

	first := terraformWorkspace{ProjectRoot: "/project-a"}
	lease, err := first.lock()

	if err != nil {
		t.Fatal(err)
	}

	defer lease.Close()

	// Another descriptor sees the lock even if it is opened from this process.
	contender, err := os.OpenFile(lease.Name(), os.O_RDWR, 0600)

	if err != nil {
		t.Fatal(err)
	}

	defer contender.Close()

	if err := syscall.Flock(
		int(contender.Fd()),
		syscall.LOCK_EX|syscall.LOCK_NB,
	); !errors.Is(
		err,
		syscall.EWOULDBLOCK,
	) {
		t.Fatalf("acquire overlapping Terraform lock: got %v; want a lock conflict", err)
	}

	if err := lease.Close(); err != nil {
		t.Fatal(err)
	}

	second := terraformWorkspace{ProjectRoot: "/project-b"}
	next, err := second.lock()

	if err != nil {
		t.Fatal(err)
	}

	defer next.Close()

	if next.Name() != lease.Name() {
		t.Fatalf("different mounts of the same host checkout received different locks")
	}
}

func TestBackendConfigResolvesAgainstTheModuleDirectory(t *testing.T) {
	module := filepath.Join(t.TempDir(), "gcp-deploy")

	if err := os.MkdirAll(filepath.Join(module, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(module, "templates", "backend.tfvars"),
		[]byte("prefix = \"$STATE_PREFIX\"\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv("STATE_PREFIX", "dev")
	t.Chdir(t.TempDir())

	path, err := (terraformWorkspace{Directory: module}).backendConfig("dev")

	if err != nil || path != filepath.Join("dev", "backend.tfvars") {
		t.Fatalf("backendConfig = %q, %v", path, err)
	}

	data, err := os.ReadFile(filepath.Join(module, path))

	if err != nil || string(data) != "prefix = \"dev\"\n" {
		t.Fatalf("rendered %q, %v", data, err)
	}
}
