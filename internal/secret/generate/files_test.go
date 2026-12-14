package generate

import (
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"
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
