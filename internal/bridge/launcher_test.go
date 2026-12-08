package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRootBesideBinary(t *testing.T) {
	root := t.TempDir()
	executable := filepath.Join(root, "bin", "taito-go")

	if _, err := rootBesideBinary(executable); err == nil {
		t.Fatal("found a runtime in an empty checkout")
	}

	runtime := LegacyRuntime(root)

	if err := os.MkdirAll(filepath.Dir(runtime), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(runtime, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	if got, err := rootBesideBinary(executable); err != nil || got != root {
		t.Fatalf("rootBesideBinary() = %q, %v; want %q", got, err, root)
	}

	for _, value := range []string{root, filepath.Join(root, "legacy")} {
		t.Setenv("TAITO_LEGACY_ROOT", value)

		if got, err := FindLegacyRoot(); err != nil || got != root {
			t.Fatalf("FindLegacyRoot(%q) = %q, %v; want %q", value, got, err, root)
		}
	}
}
