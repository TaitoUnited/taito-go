// Package worktreetest builds the files of a git repository with linked
// worktrees, as git writes them, for tests that run no git.
package worktreetest

import (
	"os"
	"path/filepath"
	"testing"
)

// Repository creates a main checkout named main in a temporary directory,
// and a linked worktree next to it for each of names. It returns the
// directory that holds them.
func Repository(t *testing.T, names ...string) string {
	t.Helper()

	parent, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	write(t, filepath.Join(parent, "main", ".git", "HEAD"), "ref: refs/heads/main\n")

	for _, name := range names {
		Add(t, parent, name)
	}

	return parent
}

// Add creates the linked worktree name next to the main checkout of
// parent.
func Add(t *testing.T, parent, name string) {
	t.Helper()

	private := filepath.Join(parent, "main", ".git", "worktrees", name)
	write(t, filepath.Join(private, "commondir"), "../..\n")
	write(t, filepath.Join(private, "gitdir"), filepath.Join(parent, name, ".git")+"\n")
	write(t, filepath.Join(parent, name, ".git"), "gitdir: "+private+"\n")
}

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
