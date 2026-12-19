// Package testcert makes certificates for the tests that need TLS: a CA,
// and server and client certificates that it signs.
package testcert

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"
)

// Certificate is a PEM certificate and its PEM private key.
type Certificate struct {
	Cert, Key []byte
	parsed    *x509.Certificate
	private   *ecdsa.PrivateKey
}

// New returns a certificate for name, signed by parent, or a self-signed CA
// without a parent. name is the common name and the DNS name, so that it
// serves both as a server certificate and as a PostgreSQL client
// certificate of the user name. The certificate is valid for a day.
func New(t testing.TB, name string, parent *Certificate) Certificate {
	t.Helper()

	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)

	if err != nil {
		t.Fatal(err)
	}

	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}

	signer, signerKey := template, private

	if parent == nil {
		template.IsCA, template.BasicConstraintsValid = true, true
		template.KeyUsage |= x509.KeyUsageCertSign
	} else {
		signer, signerKey = parent.parsed, parent.private
	}

	der, err := x509.CreateCertificate(rand.Reader, template, signer, &private.PublicKey, signerKey)

	if err != nil {
		t.Fatal(err)
	}

	parsed, err := x509.ParseCertificate(der)

	if err != nil {
		t.Fatal(err)
	}

	key, err := x509.MarshalPKCS8PrivateKey(private)

	if err != nil {
		t.Fatal(err)
	}

	return Certificate{
		Cert:    pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		Key:     pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}),
		parsed:  parsed,
		private: private,
	}
}
