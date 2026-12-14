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

// Generate makes a new RSA private key and the certificate signing request
// of the domain for it, both PEM-encoded.
func (request CSR) Generate() (key, csr []byte, err error) {
	domain := strings.TrimPrefix(request.Domain, "*.")

	if len(domain) > 253 {
		return nil, nil, errors.New("certificate request domain is too long")
	}

	for _, label := range strings.Split(domain, ".") {
		if !dnsLabel.MatchString(label) {
			return nil, nil, fmt.Errorf("invalid certificate request domain %q", request.Domain)
		}
	}

	private, err := rsa.GenerateKey(rand.Reader, 2048)

	if err != nil {
		return nil, nil, err
	}

	request.Subject.CommonName = request.Domain
	template := &x509.CertificateRequest{
		Subject:  request.Subject,
		DNSNames: []string{request.Domain},
	}

	if request.Email != "" {
		template.EmailAddresses = []string{request.Email}
	}

	der, err := x509.CreateCertificateRequest(rand.Reader, template, private)

	if err != nil {
		return nil, nil, err
	}

	encodedKey, err := x509.MarshalPKCS8PrivateKey(private)

	if err != nil {
		return nil, nil, err
	}

	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encodedKey}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der}), nil
}

func (request CSR) Write(directory string) (string, error) {
	key, csr, err := request.Generate()

	if err != nil {
		return "", err
	}

	folder, err := tempDirectory(directory)

	if err != nil {
		return "", err
	}

	for _, file := range []struct {
		name  string
		value []byte
	}{
		{"request.csr", csr},
		{"private.key", key},
	} {
		err := secret.WriteFile(folder, file.name, func(out io.Writer) error {
			_, err := out.Write(file.value)
			return err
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

// HtpasswdLine returns the line of a user of an htpasswd file: the name
// and the bcrypt hash of the password, or with plain the password itself
// after {PLAIN}.
func HtpasswdLine(name string, password []byte, plain bool) (string, error) {
	if name == "" || strings.TrimSpace(name) != name || strings.ContainsRune(name, ':') ||
		strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return "", errors.New("invalid htpasswd username")
	}

	if bytes.ContainsAny(password, "\r\n\x00") {
		return "", errors.New("password contains an unsupported control character")
	}

	if plain {
		return name + ":{PLAIN}" + string(password), nil
	}

	// bcrypt reads at most 72 bytes, and refuses more.
	encoded, err := bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)

	if err != nil {
		return "", fmt.Errorf("hash htpasswd password: %w", err)
	}

	return name + ":" + string(encoded), nil
}

// Htpasswd returns an htpasswd file of the users in input, which has one
// USER:PASSWORD per line, with the passwords as they are. Empty lines are
// left out, and a user that is listed again replaces the earlier one. It
// never repeats a password in an error.
func Htpasswd(input []byte, plain bool) ([]byte, error) {
	var (
		names []string
		lines = map[string]string{}
	)

	for number, entry := range strings.Split(strings.ReplaceAll(string(input), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(entry) == "" {
			continue
		}

		name, password, found := strings.Cut(entry, ":")

		if !found {
			return nil, fmt.Errorf("line %d: write each user as USER:PASSWORD", number+1)
		}

		line, err := HtpasswdLine(name, []byte(password), plain)

		if err != nil {
			return nil, fmt.Errorf("line %d: %w", number+1, err)
		}

		if _, listed := lines[name]; !listed {
			names = append(names, name)
		}

		lines[name] = line
	}

	if len(names) == 0 {
		return nil, errors.New("no users: write each user as USER:PASSWORD on a line of its own")
	}

	var output strings.Builder

	for _, name := range names {
		output.WriteString(lines[name] + "\n")
	}

	return []byte(output.String()), nil
}

func WriteHtpasswd(path, name string, password []byte, plain bool) error {
	entry, err := HtpasswdLine(name, password, plain)

	if err != nil {
		return err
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

	output.WriteString(entry + "\n")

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
