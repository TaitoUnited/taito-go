package secret

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func TestExtensionStore(t *testing.T) {
	dir := t.TempDir()
	provider := filepath.Join(dir, "provider")
	// The provider records requests and answers reads from a fixed value.
	script := `#!/bin/sh
cat >> "$(dirname "$0")/requests"
echo >> "$(dirname "$0")/requests"
case $1 in
  read) echo '{"value":"aGVsbG8=","encoding":"base64","found":true}' ;;
  *) echo '{"found":true}' ;;
esac
`

	if err := os.WriteFile(provider, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	store := ExtensionStore{
		Command:     process.New(dir, provider),
		Runner:      process.Exec{},
		Location:    "vault/x",
		Project:     "demo",
		Environment: "dev",
	}
	value, err := store.Read(t.Context(), "demo-dev", "db.password", "manual")

	if err != nil || value != "hello" {
		t.Fatalf("read %q, %v", value, err)
	}

	if err := store.Write(
		t.Context(),
		"demo-dev",
		"tls.key",
		"file",
		[]byte{0xff, 0x00},
	); err != nil {
		t.Fatal(err)
	}

	if err := store.Delete(t.Context(), "demo-dev", "db.password"); err != nil {
		t.Fatal(err)
	}

	requests, _ := os.ReadFile(filepath.Join(dir, "requests"))

	for _, want := range []string{
		`"name":"db.password","namespace":"demo-dev","method":"manual","location":"vault/x","project":"demo","environment":"dev"`,
		`"name":"tls.key","namespace":"demo-dev","method":"file","location":"vault/x","project":"demo","environment":"dev","value":"/wA=","encoding":"base64"`,
	} {
		if !strings.Contains(string(requests), want) {
			t.Fatalf("requests\n%s\nmissing %s", requests, want)
		}
	}

	failing := ExtensionStore{
		Command: process.New(dir, "/bin/sh", "-c", "echo nope"),
		Runner:  process.Exec{},
	}

	if _, err := failing.Read(
		t.Context(),
		"",
		"a.b",
		"",
	); err == nil ||
		!strings.Contains(err.Error(), "invalid response") {
		t.Fatalf("error %v", err)
	}
}
