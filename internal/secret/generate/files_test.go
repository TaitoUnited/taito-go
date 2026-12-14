package generate

import (
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestCertificateRequestAndPrivateKey(t *testing.T) {
	request := CSR{Domain: "*.example.test", Subject: pkix.Name{Organization: []string{"Example"}}}
	directory, err := request.Write(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	privateKey := filepath.Join(directory, "private.key")
	key, err := x509.ParsePKCS8PrivateKey(readPEM(t, privateKey))

	if err != nil {
		t.Fatal(err)
	}

	csr, err := x509.ParseCertificateRequest(readPEM(t, filepath.Join(directory, "request.csr")))

	if err != nil {
		t.Fatal(err)
	}

	rsaKey, ok := key.(*rsa.PrivateKey)

	if !ok || rsaKey.N.BitLen() != 2048 || !rsaKey.PublicKey.Equal(csr.PublicKey) ||
		csr.Subject.CommonName != "*.example.test" || len(csr.DNSNames) != 1 || csr.DNSNames[0] != "*.example.test" {
		t.Fatalf("unexpected certificate request: %+v", csr.Subject)
	}

	if err := csr.CheckSignature(); err != nil {
		t.Fatal(err)
	}

	checkPrivateMode(t, privateKey)
}

func TestHtpasswdReplacesAnEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "htpasswd")

	for _, entry := range []struct {
		name, password string
		plain          bool
	}{
		{"app", "first", true},
		{"viewer", "literal with a space", true},
		{"app", "replacement", false},
	} {
		if err := WriteHtpasswd(path, entry.name, []byte(entry.password), entry.plain); err != nil {
			t.Fatal(err)
		}
	}

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")

	if len(lines) != 2 || lines[0] != "viewer:{PLAIN}literal with a space" ||
		!strings.HasPrefix(lines[1], "app:$2") {
		t.Fatal("incorrect htpasswd records")
	}

	if err := bcrypt.CompareHashAndPassword(
		[]byte(strings.TrimPrefix(lines[1], "app:")),
		[]byte("replacement"),
	); err != nil {
		t.Fatal(err)
	}

	if err := WriteHtpasswd(path, "bad:user", []byte("new"), false); err == nil {
		t.Fatal("accepted a username containing a colon")
	}

	checkPrivateMode(t, path)
}

func TestSecretTemplateExpandsVariablesOnce(t *testing.T) {
	source, destination := t.TempDir(), t.TempDir()
	path := filepath.Join(source, "source")

	if err := os.WriteFile(
		path,
		[]byte("name=${PROJECT}_$ENV\nraw=$VALUE\nignored=${UNSUPPORTED:-default}\n"),
		0600,
	); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{"PROJECT": "some_project", "ENV": "dev", "VALUE": "$PROJECT/&"}
	generated, err := WriteTemplate(
		source,
		destination,
		"source",
		func(name string) string { return env[name] },
	)

	if err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(generated)

	if err != nil {
		t.Fatal(err)
	}

	if string(data) != "name=some_project_dev\nraw=$PROJECT/&\nignored=${UNSUPPORTED:-default}\n" {
		t.Fatal("incorrect template expansion")
	}

	checkPrivateMode(t, generated)
}

func readPEM(t *testing.T, path string) []byte {
	t.Helper()

	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	block, _ := pem.Decode(data)

	if block == nil {
		t.Fatalf("cannot decode %s", path)
	}

	return block.Bytes
}

func checkPrivateMode(t *testing.T, path string) {
	t.Helper()

	info, err := os.Stat(path)

	if err != nil {
		t.Fatal(err)
	}

	if info.Mode().Perm() != 0600 {
		t.Errorf("file mode = %04o", info.Mode().Perm())
	}
}
