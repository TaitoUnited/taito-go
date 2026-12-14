package generate

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/crypto/bcrypt"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/render"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

type CSR struct {
	Domain  string
	Subject pkix.Name
	Email   string
}

var dnsLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func (request CSR) Write(directory string) (string, error) {
	domain := strings.TrimPrefix(request.Domain, "*.")

	if len(domain) > 253 {
		return "", errors.New("certificate request domain is too long")
	}

	for _, label := range strings.Split(domain, ".") {
		if !dnsLabel.MatchString(label) {
			return "", fmt.Errorf("invalid certificate request domain %q", request.Domain)
		}
	}

	key, err := rsa.GenerateKey(rand.Reader, 2048)

	if err != nil {
		return "", err
	}

	request.Subject.CommonName = request.Domain
	template := &x509.CertificateRequest{
		Subject:  request.Subject,
		DNSNames: []string{request.Domain},
	}

	if request.Email != "" {
		template.EmailAddresses = []string{request.Email}
	}

	csr, err := x509.CreateCertificateRequest(rand.Reader, template, key)

	if err != nil {
		return "", err
	}

	encodedKey, err := x509.MarshalPKCS8PrivateKey(key)

	if err != nil {
		return "", err
	}

	folder, err := tempDirectory(directory)

	if err != nil {
		return "", err
	}

	for _, file := range []struct {
		name, block string
		value       []byte
	}{
		{"request.csr", "CERTIFICATE REQUEST", csr},
		{"private.key", "PRIVATE KEY", encodedKey},
	} {
		err := secret.WriteFile(folder, file.name, func(out io.Writer) error {
			return pem.Encode(out, &pem.Block{Type: file.block, Bytes: file.value})
		})

		if err != nil {
			return "", errors.Join(err, os.RemoveAll(folder))
		}
	}

	return folder, nil
}

func tempDirectory(directory string) (string, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return "", fmt.Errorf("prepare generated secret directory: %w", err)
	}

	return os.MkdirTemp(directory, "taito-secret-")
}

func WriteHtpasswd(path, name string, password []byte, plain bool) error {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsRune(name, ':') ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("invalid htpasswd username")
	}

	if bytes.ContainsAny(password, "\r\n\x00") {
		return errors.New("password contains an unsupported control character")
	}

	var hash string

	if plain {
		hash = "{PLAIN}" + string(password)
	} else {
		encoded, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)

		if err != nil {
			return fmt.Errorf("hash htpasswd password: %w", err)
		}

		hash = string(encoded)
	}

	data, err := os.ReadFile(path)

	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	entries := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")

	var output strings.Builder

	for _, line := range entries {
		if line != "" && !strings.HasPrefix(line, name+":") {
			output.WriteString(line + "\n")
		}
	}

	output.WriteString(name + ":" + hash + "\n")

	return fsutil.WriteAtomic(path, 0o600, func(out io.Writer) error {
		_, err := io.WriteString(out, output.String())
		return err
	})
}

func WriteTemplate(
	sourceDirectory, destinationDirectory, name string,
	lookup func(string) string,
) (string, error) {
	root, err := os.OpenRoot(sourceDirectory)

	if err != nil {
		return "", fmt.Errorf("open secret templates: %w", err)
	}

	defer root.Close()

	data, err := root.ReadFile(name)

	if err != nil {
		return "", fmt.Errorf("read secret template: %w", err)
	}

	value := render.Expand(string(data), lookup, false)
	folder, err := tempDirectory(destinationDirectory)

	if err != nil {
		return "", err
	}

	if err := secret.WriteFile(folder, "value", func(out io.Writer) error {
		_, err := io.WriteString(out, value)
		return err
	}); err != nil {
		return "", errors.Join(err, os.RemoveAll(folder))
	}

	return filepath.Join(folder, "value"), nil
}
