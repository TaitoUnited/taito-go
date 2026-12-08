package extension

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func write(t *testing.T, path string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestInspect(t *testing.T) {
	dir := t.TempDir()

	for _, file := range []string{
		"acme/env-apply-25", "acme/hooks/pre-50", "acme/hooks/post-10", "acme/hooks/other-10",
		"acme/README.md", "acme/lib/helper-01/x", "modern/" + ManifestName, "docs/index.md",
		".git/hooks/pre-10",
	} {
		write(t, filepath.Join(dir, file))
	}

	plugins, err := Inspect(dir)

	if err != nil {
		t.Fatal(err)
	}

	if len(plugins) != 2 || plugins[0].Name != "acme" || plugins[1].Name != "modern" {
		t.Fatalf("plugins %+v", plugins)
	}

	var names []string

	for _, handler := range plugins[0].Handlers {
		names = append(names, handler.Name())
	}

	if want := []string{"env-apply-25", "hooks/post-10", "hooks/pre-50"}; !slices.Equal(names, want) {
		t.Fatalf("handlers %q, want %q", names, want)
	}

	if !plugins[0].Legacy() || plugins[1].Legacy() || plugins[1].Manifest == "" {
		t.Fatalf("legacy or manifest wrong: %+v", plugins)
	}

	if handler := plugins[0].Handlers[0]; handler.Command != "env-apply" || handler.Order != 25 {
		t.Fatalf("handler %+v", handler)
	}

	if _, err := Inspect(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("inspected a missing directory")
	}
}

func TestDirectory(t *testing.T) {
	for _, test := range []struct{ spec, want string }{
		{"git@github.com:acme/ext.git", "/home/.taito/extensions/git@github.com:acme/ext.git"},
		{"git@github.com:acme/ext.git/sub", "/home/.taito/extensions/git@github.com:acme/ext.git"},
		{"acme=https://example.com/ext.tar.gz", "/home/.taito/extensions/acme"},
		{"~/ext", "/home/ext"},
		{"./ext", "/project/ext"},
		{"/opt/ext", "/opt/ext"},
	} {
		if got := Directory(test.spec, "/home", "/project"); got != test.want {
			t.Errorf("Directory(%q) = %q, want %q", test.spec, got, test.want)
		}
	}
}
