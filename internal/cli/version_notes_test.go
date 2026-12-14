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

	// The 1.x release notes moved to legacy/CHANGELOG.md, for the
	// compatibility runtime.
	if !strings.Contains(out.stdout, "Taito CLI, the Go version") ||
		!strings.Contains(out.stdout, "legacy/CHANGELOG.md") ||
		strings.Contains(out.stdout, "## 0.321.0") {
		t.Fatalf("notes:\n%s", out.stdout)
	}
}
