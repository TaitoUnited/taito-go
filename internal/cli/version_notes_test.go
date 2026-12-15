package cli

import (
	"strings"
	"testing"
)

func TestVersionNotesAreThoseOfTheGoVersion(t *testing.T) {
	out := invoke(t, "", "version", "--notes")

	if out.err != nil {
		t.Fatal(out.err)
	}

	// The release notes of the Bash version are in its own repository.
	if !strings.Contains(out.stdout, "Taito CLI, the Go version") ||
		!strings.Contains(out.stdout, "github.com/TaitoUnited/taito-cli") ||
		strings.Contains(out.stdout, "## 0.321.0") {
		t.Fatalf("notes:\n%s", out.stdout)
	}
}
