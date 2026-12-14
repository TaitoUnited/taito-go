package admin

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateKeyCountsCharacters(t *testing.T) {
	if err := ValidateKey(strings.Repeat("a", 15)); !errors.Is(err, errShortKey) {
		t.Fatalf("15 characters: %v", err)
	}

	// 16 characters, 32 bytes.
	if err := ValidateKey(strings.Repeat("ä", 16)); err != nil {
		t.Fatalf("16 characters: %v", err)
	}
}

// TestArchiveRoundTrip encrypts and restores a credential directory with
// the local tar and openssl, like the administrator commands.
func TestArchiveRoundTrip(t *testing.T) {
	for _, tool := range []string{"tar", "openssl"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " is not installed")
		}
	}

	home := t.TempDir()
	config := filepath.Join(home, ".kube", "config")
	archive := Archive{Home: home, Key: "fixture-key-for-offline-verification", Stderr: os.Stderr}

	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(config, []byte("isolated admin fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := archive.Save(t.Context()); err != nil {
		t.Fatal(err)
	}

	encrypted, err := os.ReadFile(filepath.Join(home, ".taito", archiveName))

	if err != nil || strings.Contains(string(encrypted), "isolated admin fixture") {
		t.Fatalf("archive: %v", err)
	}

	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}

	if err := archive.Restore(t.Context()); err != nil {
		t.Fatal(err)
	}

	if restored, err := os.ReadFile(
		config,
	); err != nil ||
		string(restored) != "isolated admin fixture\n" {
		t.Fatalf("restored %q: %v", restored, err)
	}

	if leftovers, _ := filepath.Glob(
		filepath.Join(home, ".taito", ".admin-restore-*"),
	); len(
		leftovers,
	) > 0 {
		t.Fatalf("leftovers %v", leftovers)
	}
}
