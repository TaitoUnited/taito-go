package remote

import (
	"strings"
	"testing"
)

const checksum = "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"

func TestParse(t *testing.T) {
	for _, test := range []struct {
		raw  string
		want Source
	}{
		{"plugins/vault/taito-plugin.yaml", Source{Kind: Local}},
		{"git+https://github.com/org/plugins.git#v1.2.0", Source{Kind: Git, URL: "https://github.com/org/plugins.git", Ref: "v1.2.0"}},
		{"git+https://github.com/org/plugins.git#main:vault", Source{Kind: Git, URL: "https://github.com/org/plugins.git", Ref: "main", Subdir: "vault"}},
		{"git+ssh://git@github.com/org/plugins.git#release/2:vault/taito-plugin.yaml",
			Source{Kind: Git, URL: "ssh://git@github.com/org/plugins.git", Ref: "release/2", Subdir: "vault/taito-plugin.yaml"}},
		{"https://example.com/p/vault-1.0.tar.gz#sha256=" + strings.ToUpper(checksum) + ":vault-1.0/",
			Source{Kind: Archive, URL: "https://example.com/p/vault-1.0.tar.gz", Checksum: checksum, Subdir: "vault-1.0"}},
		{"https://example.com/vault.tgz#sha256=" + checksum, Source{Kind: Archive, URL: "https://example.com/vault.tgz", Checksum: checksum}},
	} {
		got, err := Parse(test.raw)
		test.want.Raw = test.raw

		if err != nil || got != test.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", test.raw, got, err, test.want)
		}
	}
}

func TestParseErrors(t *testing.T) {
	for raw, want := range map[string]string{
		"git+https://github.com/org/plugins.git":             "pin a tag, branch or commit: git+https://HOST/ORG/REPO.git#REF[:SUBDIR]",
		"git+https://github.com/org/plugins.git#:vault":      "pin a tag, branch or commit",
		"https://example.com/vault.tar.gz":                   "pin the archive with its sha256 checksum: https://HOST/PATH.tar.gz#sha256=HEX[:SUBDIR]",
		"https://example.com/vault.tar.gz#sha256=abc":        "pin the archive with its sha256 checksum",
		"http://example.com/vault.tar.gz#sha256=" + checksum: "plain http is not allowed",
		"git@github.com:org/plugins.git":                     "write git sources as git+https://",
		"git+https://user:token@github.com/org/p.git#v1":     "do not put credentials in taito.yaml",
		"git+https://token@github.com/org/p.git#v1":          "do not put credentials in taito.yaml",
		"git+ssh://git:secret@github.com/org/p.git#v1":       "do not put credentials in taito.yaml",
		"git+https://github.com/org/p.git#--upload-pack=x":   "invalid ref",
		"git+https://github.com/org/p.git#v1..v2":            "invalid ref",
		"git+https://github.com/org/p.git#v1:../outside":     "SUBDIR must be a path inside",
		"git+https://github.com/org/p.git#v1:/etc":           "SUBDIR must be a path inside",
		"git+file:///srv/plugins.git#v1":                     "use git+https://",
		"git+http://github.com/org/p.git#v1":                 "use git+https://",
		"https://example.com/vault.zip":                      "use a local path",
	} {
		if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v; want an error with %q", raw, err, want)
		}
	}
}

func TestKey(t *testing.T) {
	parse := func(raw string) Source {
		t.Helper()

		source, err := Parse(raw)

		if err != nil {
			t.Fatal(err)
		}

		return source
	}
	base := parse("git+https://github.com/org/plugins.git#v1:vault")

	if key := base.Key(); !strings.HasPrefix(key, "plugins-") || len(key) != len("plugins-")+16 {
		t.Errorf("Key() = %q", key)
	}

	if parse("git+https://github.com/org/plugins.git#v1:other").Key() != base.Key() {
		t.Error("sources that differ by SUBDIR should share the cache entry")
	}

	for _, other := range []string{"git+https://github.com/org/plugins.git#v2", "git+ssh://git@github.com/org/plugins.git#v1"} {
		if parse(other).Key() == base.Key() {
			t.Errorf("%s shares the cache entry of %s", other, base.Raw)
		}
	}

	if !parse("https://example.com/x/vault-1.0.tar.gz#sha256="+checksum).Immutable() ||
		base.Immutable() {
		t.Error("only checksums and full commits are immutable")
	}

	for ref, want := range map[string]bool{
		strings.Repeat("a", 40): true, strings.Repeat("b", 64): true,
		strings.Repeat("a", 12): false, strings.Repeat("a", 41): false, "main": false,
	} {
		if got := parse("git+https://github.com/org/plugins.git#" + ref).Immutable(); got != want {
			t.Errorf("Immutable of #%s = %t; want %t", ref, got, want)
		}
	}
}
