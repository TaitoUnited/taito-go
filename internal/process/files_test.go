package process

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file that the command gets is written inside its root only, never
// over a chosen path that exists, and only what was written is removed.
func TestWriteFilesKeepsWhatIsNotItsOwn(t *testing.T) {
	root, outside := t.TempDir(), t.TempDir()
	existing := filepath.Join(root, "main.tf")

	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	written, err := WriteFiles(
		[]File{{Path: existing, Data: []byte("{}"), Root: root, Exclusive: true}},
	)
	RemoveFiles(written)

	if data, _ := os.ReadFile(existing); err == nil || !strings.Contains(err.Error(), "exists") ||
		string(data) != "keep" {
		t.Errorf("existing file: err = %v, data = %q", err, data)
	}

	// A directory of the project that is a link to another place.
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip(err)
	}

	victim := filepath.Join(outside, "victim.json")

	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"victim.json", "new.json", filepath.Join("deeper", "new.json")} {
		written, err = WriteFiles(
			[]File{{Path: filepath.Join(root, "link", name), Data: []byte("{}"), Root: root}},
		)
		RemoveFiles(written)

		if err == nil || !strings.Contains(err.Error(), "outside") {
			t.Errorf("%s through a link: err = %v", name, err)
		}
	}

	if data, _ := os.ReadFile(victim); string(data) != "keep" {
		t.Errorf("the file outside the root is %q", data)
	}

	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the directory outside the root has %d entries", len(entries))
	}

	// Inside the root a new file is written and removed.
	own := filepath.Join(root, "generated", "values.json")
	written, err = WriteFiles(
		[]File{{Path: own, Data: []byte("{}"), Root: root, Exclusive: true, Parents: 1}},
	)

	if _, missing := os.Stat(own); err != nil || missing != nil || len(written) != 1 {
		t.Fatalf("own file: %v, %v", err, missing)
	}

	RemoveFiles(written)

	if _, missing := os.Stat(filepath.Dir(own)); missing == nil {
		t.Error("the written file and its directory stay")
	}
}

// A written file that something replaced is not removed with the others.
func TestRemoveFilesKeepsAReplacedFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "values.json")

	written, err := WriteFiles(
		[]File{{Path: path, Data: []byte("{}"), Root: root, Exclusive: true}},
	)

	if err != nil {
		t.Fatal(err)
	}

	// Another program puts its own file there.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte("theirs"), 0o600); err != nil {
		t.Fatal(err)
	}

	RemoveFiles(written)

	if data, _ := os.ReadFile(path); string(data) != "theirs" {
		t.Errorf("the file of another program is %q", data)
	}

	// The creation of an exclusive file does not replace it either.
	if _, err := WriteFiles([]File{{Path: path, Data: []byte("{}"), Exclusive: true}}); err == nil {
		t.Error("an exclusive file replaced a file")
	}
}

// A file of a root that is not Exclusive replaces what is at its path, and
// leaves no temporary file beside it.
func TestWriteFilesReplacesInARoot(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".taito", "tmp", "rendered", "values.json")

	for _, data := range []string{"one", "two"} {
		written, err := WriteFiles([]File{{Path: path, Data: []byte(data), Root: root}})

		if got, _ := os.ReadFile(path); err != nil || len(written) != 1 || string(got) != data {
			t.Fatalf("write %q: %v, %q", data, err, got)
		}
	}

	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Errorf("the directory has %d entries, want the file only", len(entries))
	}
}

// A file with Discard is removed also when the command rewrote it, as
// Pulumi may do with the settings file of a stack.
func TestRemoveFilesDiscardsARewrittenFile(t *testing.T) {
	root := t.TempDir()
	kept, discarded := filepath.Join(root, "kept.yaml"), filepath.Join(root, "discarded.yaml")

	written, err := WriteFiles([]File{
		{Path: kept, Data: []byte("a: 1\n"), Root: root, Exclusive: true},
		{Path: discarded, Data: []byte("a: 1\n"), Root: root, Exclusive: true, Discard: true},
	})

	if err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{kept, discarded} {
		if err := os.WriteFile(path, []byte("a: 1\nkey: longer\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	RemoveFiles(written)

	if _, err := os.Stat(kept); err != nil {
		t.Errorf("the rewritten file without Discard is gone: %v", err)
	}

	if _, err := os.Stat(discarded); err == nil {
		t.Error("the rewritten file with Discard stayed")
	}
}
