package worktree_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/worktree"
	"github.com/TaitoUnited/taito-go/internal/worktree/worktreetest"
)

func TestDetect(t *testing.T) {
	parent := worktreetest.Repository(t, "fix-login")
	common := filepath.Join(parent, "main", ".git")

	nested := filepath.Join(parent, "fix-login", "apps", "web")

	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}

	for directory, want := range map[string]worktree.Tree{
		filepath.Join(parent, "main"): {Root: filepath.Join(parent, "main"), Common: common},
		nested:                        {Root: filepath.Join(parent, "fix-login"), Common: common, Linked: true},
	} {
		got, found := worktree.Detect(directory)

		if !found || got != want {
			t.Errorf("%s: %+v, %v; want %+v", directory, got, found, want)
		}

		if got.Main() != filepath.Join(parent, "main") {
			t.Errorf("%s: main checkout %s", directory, got.Main())
		}
	}

	if _, found := worktree.Detect(t.TempDir()); found {
		t.Error("found a repository in a directory without one")
	}

	// A submodule has a .git file too, and is not a worktree.
	submodule := filepath.Join(parent, "main", "vendor", "lib")

	if err := os.MkdirAll(
		filepath.Join(parent, "main", ".git", "modules", "lib"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(submodule, 0o755); err != nil {
		t.Fatal(err)
	}

	marker := "gitdir: ../../.git/modules/lib\n"

	if err := os.WriteFile(filepath.Join(submodule, ".git"), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}

	if tree, found := worktree.Detect(submodule); found {
		t.Errorf("took a submodule for a worktree: %+v", tree)
	}

	if linked := worktree.Linked(
		common,
	); len(linked) != 1 ||
		linked[0] != filepath.Join(parent, "fix-login") {
		t.Errorf("linked worktrees %v", linked)
	}
}

// Worktrees that start at the same time get different numbers, a worktree
// keeps its number, and a number is free again once its worktree is
// forgotten.
func TestRegister(t *testing.T) {
	names := []string{"a", "b", "c", "d", "e", "f"}
	parent := worktreetest.Repository(t, names...)

	var (
		group   sync.WaitGroup
		mu      sync.Mutex
		numbers = map[int]string{}
	)

	for _, name := range names {
		group.Go(func() {
			tree, _ := worktree.Detect(filepath.Join(parent, name))
			entry, err := worktree.Register(tree, "")

			mu.Lock()
			defer mu.Unlock()

			if err != nil || entry.Instance < 1 || entry.Name != name {
				t.Errorf("%s: %+v, %v", name, entry, err)
			}

			if other, taken := numbers[entry.Instance]; taken {
				t.Errorf("%s and %s both got the number %d", other, name, entry.Instance)
			}

			numbers[entry.Instance] = name
		})
	}

	group.Wait()

	tree, _ := worktree.Detect(filepath.Join(parent, "c"))
	first, _ := worktree.Register(tree, "")

	if again, err := worktree.Register(tree, ""); err != nil || again.Instance != first.Instance {
		t.Errorf("the number changed: %+v, %+v, %v", first, again, err)
	}

	if err := worktree.AddProject(tree.Common, tree.Root, "shop-c"); err != nil {
		t.Fatal(err)
	}

	// A worktree that is gone keeps its number: its stack may still run.
	if err := os.RemoveAll(tree.Root); err != nil {
		t.Fatal(err)
	}

	worktreetest.Add(t, parent, "g")

	next, _ := worktree.Detect(filepath.Join(parent, "g"))

	if entry, err := worktree.Register(next, ""); err != nil || entry.Instance != len(names)+1 {
		t.Errorf("a new worktree got %+v, %v", entry, err)
	}

	entries, err := worktree.Entries(tree.Common)

	if err != nil || len(entries) != len(names)+1 {
		t.Fatalf("entries %+v, %v", entries, err)
	}

	for _, entry := range entries {
		if gone := entry.Path == tree.Root; entry.Exists() == gone {
			t.Errorf("%s exists: %v", entry.Name, entry.Exists())
		} else if gone && (len(entry.Projects) != 1 || entry.Projects[0] != "shop-c") {
			t.Errorf("projects of the removed worktree: %v", entry.Projects)
		}
	}

	if err := worktree.Forget(tree.Common, tree.Root); err != nil {
		t.Fatal(err)
	}

	worktreetest.Add(t, parent, "h")

	reused, _ := worktree.Detect(filepath.Join(parent, "h"))

	if entry, err := worktree.Register(reused, ""); err != nil || entry.Instance != first.Instance {
		t.Errorf("the freed number %d was not reused: %+v, %v", first.Instance, entry, err)
	}
}

func TestName(t *testing.T) {
	free := func(string) bool { return false }

	for path, want := range map[string]string{
		"/repo/.claude/worktrees/fix-login": "fix-login",
		"/work/Feature_Checkout v2":         "feature-checkout-v2",
		"/work/---":                         "worktree",
	} {
		if got := worktree.Name(path, free); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}

	long := worktree.Name("/work/a-very-long-worktree-directory-name", free)
	taken := worktree.Name("/work/b/fix", func(name string) bool { return name == "fix" })

	if len(long) > 24 || long == "a-very-long-worktree-directory-name" ||
		len(taken) != len("fix-123456") {
		t.Errorf("long %q, taken %q", long, taken)
	}

	if worktree.Name(
		"/work/main",
		func(name string) bool { return name == worktree.MainName },
	) == "main" {
		t.Error("a worktree got the name of the main checkout")
	}
}

// The stack that the worktrees share has a number like a worktree, the
// name shared and no directory.
func TestRegisterShared(t *testing.T) {
	parent := worktreetest.Repository(t, "a", "shared")
	common := filepath.Join(parent, "main", ".git")

	first, _ := worktree.Detect(filepath.Join(parent, "a"))
	entry, _ := worktree.Register(first, "")

	shared, err := worktree.RegisterShared(common)

	if err != nil || shared.Instance != 2 || !shared.Shared || shared.Name != worktree.SharedName ||
		!shared.Exists() {
		t.Fatalf("%+v, %v", shared, err)
	}

	if again, _ := worktree.RegisterShared(common); again.Instance != shared.Instance {
		t.Errorf("the number changed: %+v", again)
	}

	// A worktree whose directory is named shared gets another name.
	named, _ := worktree.Detect(filepath.Join(parent, "shared"))

	if other, err := worktree.Register(
		named,
		"",
	); err != nil ||
		other.Name == worktree.SharedName ||
		other.Instance != 3 {
		t.Errorf("%+v, %v", other, err)
	}

	database := worktree.Database{Project: "shop-shared", Service: "db", Name: "shop_a"}

	for range 2 {
		if err := worktree.AddDatabases(
			common,
			entry.Path,
			[]worktree.Database{database},
		); err != nil {
			t.Fatal(err)
		}
	}

	if err := worktree.SetShared(common, "shop-shared"); err != nil {
		t.Fatal(err)
	}

	entries, _ := worktree.Entries(common)

	if len(entries) != 3 || len(entries[0].Databases) != 1 || entries[0].Databases[0] != database ||
		len(entries[1].Projects) != 1 || entries[1].Projects[0] != "shop-shared" {
		t.Errorf("entries %+v", entries)
	}

	if err := worktree.ForgetShared(common); err != nil {
		t.Fatal(err)
	}

	if entries, _ := worktree.Entries(common); len(entries) != 2 {
		t.Errorf("entries after ForgetShared: %+v", entries)
	}
}

// A worktree counts as gone only when it is known to be: the cleanup
// removes the stacks of the worktrees that are gone.
func TestExistsWhenTheWorktreeCannotBeRead(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "file")

	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// The path below a file gives an error that is not "does not exist".
	if !(worktree.Entry{Path: file}).Exists() {
		t.Error("a worktree that cannot be read counts as gone")
	}

	if (worktree.Entry{Path: filepath.Join(directory, "gone")}).Exists() {
		t.Error("a worktree that is gone counts as there")
	}
}

func TestRegisterWithoutThePrefix(t *testing.T) {
	names := []string{"fix", "shop-fix", "shop-shared", "shop-main", "shop-"}
	parent := worktreetest.Repository(t, names...)
	seen := map[string]bool{}

	for _, name := range names {
		tree, _ := worktree.Detect(filepath.Join(parent, name))
		entry, err := worktree.Register(tree, "shop-")

		if err != nil || seen[entry.Name] || entry.Name == worktree.SharedName ||
			entry.Name == worktree.MainName || entry.Name == "" {
			t.Errorf("%s: %+v, %v", name, entry, err)
		}

		seen[entry.Name] = true
	}

	if !seen["fix"] {
		t.Errorf("names = %v", seen)
	}
}
