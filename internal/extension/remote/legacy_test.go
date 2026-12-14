package remote

import (
	"archive/tar"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLegacyTarget(t *testing.T) {
	root := "/home/.taito/extensions"

	target, address, _, git, err := legacyTarget("git@github.com:org/tools.git/global", root)

	if err != nil || !git || address != "git@github.com:org/tools.git" ||
		target != filepath.Join(root, "tools") {
		t.Errorf("git spec: %q %q %v %v", target, address, git, err)
	}

	target, address, folder, git, err := legacyTarget("acme=https://example.com/acme.tar.gz", root)

	if err != nil || git || address != "https://example.com/acme.tar.gz" || folder != "acme" ||
		target != filepath.Join(root, "acme") {
		t.Errorf("archive spec: %q %q %q %v %v", target, address, folder, git, err)
	}

	for spec, want := range map[string]string{
		"./extensions":                         "local directory",
		"git@github.com:org/../evil.git":       "write git extensions as",
		"git@-oProxyCommand=x:org/repo.git":    "write git extensions as",
		"acme=http://example.com/acme.tar.gz":  "over https only",
		"../acme=https://example.com/a.tar.gz": "write archive extensions as",
		"https://example.com/acme.tar.gz":      "write archive extensions as",
	} {
		if _, _, _, _, err := legacyTarget(
			spec,
			root,
		); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v; want %q", spec, err, want)
		}
	}
}

func TestFetchLegacyArchive(t *testing.T) {
	data, sum := tarball(
		t,
		entry{name: "acme/", kind: tar.TypeDir},
		entry{
			name:    "acme/deploy/env-apply-25",
			kind:    tar.TypeReg,
			content: "#!/bin/sh\ntouch ran\n",
		},
		entry{name: "other/README", kind: tar.TypeReg, content: "ignored"},
	)
	server := serve(t, data)
	home := t.TempDir()
	root := filepath.Join(home, ".taito", "extensions")
	cache := Cache{Client: server.Client()}
	spec := "acme=" + server.URL + "/acme.tar.gz"

	fetched, err := cache.FetchLegacyExtension(context.Background(), spec, root, false)

	if err != nil || !fetched.Fetched || fetched.Checksum != sum ||
		fetched.Directory != filepath.Join(root, "acme") {
		t.Fatalf("FetchLegacyExtension = %+v, %v", fetched, err)
	}

	if _, err := os.Stat(filepath.Join(root, "acme", "deploy", "env-apply-25")); err != nil {
		t.Error(err)
	}

	// Nothing that was downloaded ran, and only the extension stays.
	if _, err := os.Stat(filepath.Join(root, "acme", "ran")); err == nil {
		t.Error("a downloaded file ran")
	}

	if items, _ := os.ReadDir(root); len(items) != 1 {
		t.Errorf("extensions %v", items)
	}

	// An extension that is there stays, unless update.
	again, err := cache.FetchLegacyExtension(context.Background(), spec, root, false)

	if err != nil || again.Fetched {
		t.Errorf("second fetch = %+v, %v", again, err)
	}

	if again, err := cache.FetchLegacyExtension(
		context.Background(),
		spec,
		root,
		true,
	); err != nil ||
		!again.Fetched {
		t.Errorf("update = %+v, %v", again, err)
	}
}

func TestFetchLegacyArchiveRejects(t *testing.T) {
	for name, test := range map[string]struct {
		entries []entry
		want    string
	}{
		"no folder": {[]entry{{name: "other/x", kind: tar.TypeReg, content: "x"}}, "has no directory acme"},
		"traversal": {[]entry{{name: "acme/../../evil", kind: tar.TypeReg, content: "x"}}, "outside the archive"},
		"symlink":   {[]entry{{name: "acme/x", kind: tar.TypeSymlink, link: "../../../etc"}}, "points outside"},
		"absolute":  {[]entry{{name: "acme/x", kind: tar.TypeSymlink, link: "/etc"}}, "absolute path /etc"},
		"folder link": {[]entry{{name: "elsewhere/", kind: tar.TypeDir}, {name: "acme", kind: tar.TypeSymlink, link: "elsewhere"}},
			"has no directory acme"},
	} {
		t.Run(name, func(t *testing.T) {
			data, _ := tarball(t, test.entries...)
			server := serve(t, data)
			root := filepath.Join(t.TempDir(), ".taito", "extensions")
			cache := Cache{Client: server.Client()}
			_, err := cache.FetchLegacyExtension(
				context.Background(),
				"acme="+server.URL+"/acme.tar.gz",
				root,
				false,
			)

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("FetchLegacyExtension = %v; want %q", err, test.want)
			}

			if items, _ := os.ReadDir(root); len(items) != 0 {
				t.Errorf("left %v", items)
			}
		})
	}
}
