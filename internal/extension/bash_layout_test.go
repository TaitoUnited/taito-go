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

	want := []string{
		"env-apply-25",
		"hooks/post-10",
		"hooks/pre-50",
	}

	if !slices.Equal(names, want) {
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
		{"git@github.com:acme/ext.git", "/home/.taito/extensions/ext"},
		{"git@github.com:acme/ext.git/sub", "/home/.taito/extensions/ext/sub"},
		{"git@github.com:acme/ext.git/sub/", "/home/.taito/extensions/ext/sub"},
		{"git@github.com:TaitoUnited/taito-cli-private.git/taito-global", "/home/.taito/extensions/taito-cli-private/taito-global"},
		{"acme=https://example.com/ext.tar.gz", "/home/.taito/extensions/acme"},
		{"~/ext", "/home/ext"},
		{"./ext", "/project/ext"},
		{"/opt/ext", "/opt/ext"},
		// The Bash launcher downloads only git@ specs; others are paths.
		{"https://github.com/acme/ext.git/sub", "https://github.com/acme/ext.git/sub"},
	} {
		if got := Directory(test.spec, "/home", "/project"); got != test.want {
			t.Errorf("Directory(%q) = %q, want %q", test.spec, got, test.want)
		}
	}
}

// TestParseGitSpec follows taito::core::parse_git_repo_url and
// parse_git_repo_name of legacy/src/core.bash: the URL ends at the last
// .git, and the name runs from after the first slash to the last .git.
func TestParseGitSpec(t *testing.T) {
	for _, test := range []struct {
		spec string
		want GitSpec
	}{
		{"git@github.com:acme/ext.git", GitSpec{URL: "git@github.com:acme/ext.git", Name: "ext"}},
		{"git@github.com:acme/ext.git/", GitSpec{URL: "git@github.com:acme/ext.git", Name: "ext"}},
		{"git@github.com:acme/ext.git/folder", GitSpec{URL: "git@github.com:acme/ext.git", Name: "ext", Folder: "folder"}},
		{"git@github.com:acme/ext.git/a/b/", GitSpec{URL: "git@github.com:acme/ext.git", Name: "ext", Folder: "a/b"}},
		{"git@gitlab.com:acme/group/ext.git/folder", GitSpec{URL: "git@gitlab.com:acme/group/ext.git", Name: "group/ext", Folder: "folder"}},
		{"git@github.com:acme/my.github.io.git/x", GitSpec{URL: "git@github.com:acme/my.github.io.git", Name: "my.github.io", Folder: "x"}},
		{"git@github.com:acme/ext", GitSpec{URL: "git@github.com:acme/ext.git", Name: "ext"}},
	} {
		if got := ParseGitSpec(test.spec); got != test.want {
			t.Errorf("ParseGitSpec(%q) = %+v, want %+v", test.spec, got, test.want)
		}
	}
}

func TestDownloaded(t *testing.T) {
	for _, test := range []struct {
		spec, want string
		ok         bool
	}{
		{"git@github.com:acme/ext.git/folder", filepath.Join("ext", "folder"), true},
		{"git@github.com:acme/ext.git", "ext", true},
		{"ext-0.5.0=https://github.com/acme/ext/archive/v0.5.0.tar.gz", "ext-0.5.0", true},
		{"./ext", "", false},
		{"https://github.com/acme/ext.git", "", false},
	} {
		if got, ok := Downloaded(test.spec); got != test.want || ok != test.ok {
			t.Errorf("Downloaded(%q) = %q, %v", test.spec, got, ok)
		}
	}
}
