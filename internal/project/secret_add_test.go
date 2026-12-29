package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDeclareSecret adds an entry to the secrets section and leaves the
// rest of the file as it is written.
func TestDeclareSecret(t *testing.T) {
	random := &SecretGenerate{Type: "string", Length: 48}

	for name, test := range map[string]struct {
		before, after string
		generate      *SecretGenerate
	}{
		"after the last secret": {
			before: "version: 1\nname: demo   # the project\n\nsecrets:\n  # the first\n  a.secret:\n" +
				"    type: uuid\n\n# what follows\ntasks:\n  x: echo\n",
			after: "version: 1\nname: demo   # the project\n\nsecrets:\n  # the first\n  a.secret:\n" +
				"    type: uuid\n  api-key.secret:\n" +
				"    type: string\n    length: 48\n\n# what follows\ntasks:\n  x: echo\n",
			generate: random,
		},
		"at the end of the file, without a newline": {
			before:   "name: demo\nsecrets:\n    a: {}",
			after:    "name: demo\nsecrets:\n    a: {}\n    api-key.secret: manual\n",
			generate: &SecretGenerate{Type: "manual"},
		},
		"no section": {
			before:   "name: demo\n",
			after:    "name: demo\n\nsecrets:\n  api-key.secret: uuid\n",
			generate: &SecretGenerate{Type: "uuid"},
		},
		"a file with CRLF line ends": {
			before:   "name: demo\r\nsecrets:\r\n  a: {}\r\ntasks: {}\r\n",
			after:    "name: demo\r\nsecrets:\r\n  a: {}\r\n  api-key.secret: uuid\r\ntasks: {}\r\n",
			generate: &SecretGenerate{Type: "uuid"},
		},
		"a section that is null": {
			before:   "secrets: null\nname: demo\n",
			after:    "secrets:\n  api-key.secret: uuid\nname: demo\n",
			generate: &SecretGenerate{Type: "uuid"},
		},
		"a document end marker": {
			before:   "name: demo\n...\n",
			after:    "name: demo\n\nsecrets:\n  api-key.secret: uuid\n...\n",
			generate: &SecretGenerate{Type: "uuid"},
		},
		"an empty section": {
			before: "secrets:\nname: demo\n",
			after:  "secrets:\n  api-key.secret: {}\nname: demo\n",
		},
		"an empty flow mapping": {
			before: "secrets: {}\nname: demo\n",
			after:  "secrets:\n  api-key.secret: {}\nname: demo\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "taito.yaml")

			if err := os.WriteFile(path, []byte(test.before), 0o600); err != nil {
				t.Fatal(err)
			}

			edit, err := DeclareSecret(path, "api-key.secret", test.generate)

			if err != nil {
				t.Fatal(err)
			}

			if string(edit.After) != test.after || edit.Path != path ||
				!strings.Contains(edit.Lines, "api-key.secret:") {
				t.Errorf("after:\n%s\nlines:\n%s", edit.After, edit.Lines)
			}

			if err := edit.Apply(); err != nil {
				t.Fatal(err)
			}

			if info, _ := os.Stat(path); info.Mode().Perm() != 0o600 {
				t.Errorf("mode %v", info.Mode())
			}

			if err := edit.Revert(); err != nil {
				t.Fatal(err)
			}

			if data, _ := os.ReadFile(path); string(data) != test.before {
				t.Errorf("reverted:\n%s", data)
			}
		})
	}
}

// TestDeclareSecretPart writes to the part of the secrets when the project
// has one, and refuses a secret that is declared and a section that it
// cannot add lines to.
func TestDeclareSecretPart(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "taito.yaml")
	part := filepath.Join(directory, PartsDirectory, "secrets.yaml")

	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		t.Fatal(err)
	}

	for file, text := range map[string]string{
		path: "name: demo\n",
		part: "secretDefaults:\n  store: file\nsecrets:\n  a.secret: {}\n",
	} {
		if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	edit, err := DeclareSecret(path, "b.secret", nil)

	if err != nil || edit.Path != part ||
		!strings.HasSuffix(string(edit.After), "  a.secret: {}\n  b.secret: {}\n") {
		t.Fatalf("%v, %s\n%s", err, edit.Path, edit.After)
	}

	if _, err := DeclareSecret(path, "a.secret", nil); err == nil ||
		!strings.Contains(err.Error(), "already declared") {
		t.Errorf("declared: %v", err)
	}

	if err := os.WriteFile(part, []byte("secrets: {a.secret: {}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := DeclareSecret(path, "b.secret", nil); err == nil ||
		!strings.Contains(err.Error(), "by hand") {
		t.Errorf("flow: %v", err)
	}

	if _, err := DeclareSecret(path, "b secret", nil); err == nil {
		t.Error("a name with a space was accepted")
	}
}

// A name that YAML reads as another type than a string is quoted, and an
// edit does not overwrite a file that changed after it was made.
func TestDeclareSecretQuotesAndRefusesAChangedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "taito.yaml")

	if err := os.WriteFile(path, []byte("name: demo\nsecrets:\n  a: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	edit, err := DeclareSecret(path, "true", &SecretGenerate{Type: "manual"})

	if err != nil || !strings.Contains(string(edit.After), "  \"true\": manual\n") {
		t.Fatalf("%v\n%s", err, edit.After)
	}

	if _, err := DeclareSecret(path, "x.", nil); err == nil {
		t.Error("a name that ends with a dot was accepted")
	}

	changed := []byte("name: demo\nsecrets:\n  a: {}\n# edited meanwhile\n")

	if err := os.WriteFile(path, changed, 0o600); err != nil {
		t.Fatal(err)
	}

	err = edit.Apply()
	current, _ := os.ReadFile(path)

	if err == nil || !strings.Contains(err.Error(), "changed") ||
		string(current) != string(changed) {
		t.Errorf("apply over a changed file: %v\n%s", err, current)
	}
}
