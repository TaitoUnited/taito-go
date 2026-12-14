package cli

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const generateTypesConfig = `version: 1
secrets:
  account: {file: {path: secrets/account}, generate: {type: file}}
  users: {file: {path: secrets/users}, generate: {type: htpasswd}}
  plain: {file: {path: secrets/plain}, generate: {type: htpasswd-plain}}
  tls: {file: {path: secrets/tls}, generate: {type: csrkey, domain: www.example.com, subject: {organization: Example, email: ops@example.com}}}
  asked: {file: {path: secrets/asked}, generate: {type: csrkey}}
  other: {file: {path: secrets/other}}
`

// typesRun runs taito with args and stdin in a new project that holds
// generateTypesConfig, which becomes the working directory.
func typesRun(t *testing.T, directory, stdin string, args ...string) result {
	t.Helper()
	t.Chdir(directory)

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

// runIn runs taito with args and stdin in the project of directory, with
// a recording runner that setup prepares.
func runIn(
	t *testing.T,
	directory, stdin string,
	setup func(*processtest.Runner),
	args ...string,
) result {
	t.Helper()

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}

	if setup != nil {
		setup(runner)
	}

	app := &App{
		Stdin:  strings.NewReader(stdin),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

func typesProject(t *testing.T) string {
	t.Helper()
	t.Setenv("taito_mode", "")

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), generateTypesConfig)

	return directory
}

func TestSecretGenerateFromFile(t *testing.T) {
	directory := typesProject(t)
	writeFile(t, filepath.Join(directory, "key.json"), "{\"key\": 1}\n")

	out := typesRun(t, directory, "", "secret", "generate", "--from-file", "key.json", "account")

	if out.err != nil {
		t.Fatal(out.err)
	}

	// The contents are stored as they are, with their line break.
	if got := readSecretFile(t, directory, "account"); got != "{\"key\": 1}\n" {
		t.Errorf("account: %q", got)
	}

	// A file is for one secret of a type that reads one.
	for _, args := range [][]string{
		{"secret", "generate", "--from-file", "key.json", "--all"},
		{"secret", "generate", "--from-file", "key.json", "account", "users"},
		{"secret", "generate", "--from-file", "key.json", "other"},
		{"secret", "generate", "--from-file", "key.json", "tls"},
		{"secret", "generate", "--type", "file", "--length", "3", "other"},
	} {
		if out := typesRun(t, directory, "", args...); !isUsageError(out.err) {
			t.Errorf("%v: %v", args, out.err)
		}
	}

	// Without a terminal, a file secret fails before anything is stored,
	// and the message tells how to give the file.
	out = typesRun(t, directory, "", "secret", "generate", "--all", "--replace", "--yes")

	if out.err == nil ||
		!strings.Contains(out.err.Error(), "secret generate --from-file PATH account") {
		t.Errorf("file without a terminal: %v", out.err)
	}

	if readSecretFile(t, directory, "tls") != "" {
		t.Error("a secret was stored before the check failed")
	}
}

func isUsageError(err error) bool {
	var usage UsageError

	return errors.As(err, &usage)
}

func TestSecretGenerateHtpasswd(t *testing.T) {
	directory := typesProject(t)

	// The users come from stdin, and no password reaches the output.
	out := typesRun(t, directory, "anna:first secret\nbob:second:secret\n\nanna:third secret\n",
		"secret", "generate", "--from-file", "-", "users")

	if out.err != nil {
		t.Fatal(out.err)
	}

	lines := strings.Split(strings.TrimSuffix(readSecretFile(t, directory, "users"), "\n"), "\n")

	if len(lines) != 2 || !strings.HasPrefix(lines[0], "anna:$2") ||
		!strings.HasPrefix(lines[1], "bob:$2") {
		t.Fatalf("users: %d lines", len(lines))
	}

	// The later line of a user replaces the earlier one, and a password
	// may hold a colon.
	for index, password := range []string{"third secret", "second:secret"} {
		_, hash, _ := strings.Cut(lines[index], ":")

		if bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) != nil {
			t.Errorf("line %d does not hold its password", index+1)
		}
	}

	if strings.Contains(out.stdout+out.stderr, "secret\n") ||
		strings.Contains(out.stdout+out.stderr, "third") {
		t.Errorf("output shows a password:\n%s%s", out.stdout, out.stderr)
	}

	// The plain form keeps the passwords, as the Bash version stored them.
	out = typesRun(t, directory, "anna:first secret\n",
		"secret", "generate", "--from-file", "-", "plain")

	if got := readSecretFile(t, directory, "plain"); out.err != nil ||
		got != "anna:{PLAIN}first secret\n" {
		t.Errorf("plain: %v, %d bytes", out.err, len(got))
	}

	// A line without a password names its number, not its contents.
	out = typesRun(t, directory, "anna:pw\nhunter2\n",
		"secret", "generate", "--replace", "--from-file", "-", "users")

	if out.err == nil || !strings.Contains(out.err.Error(), "line 2") ||
		strings.Contains(out.err.Error(), "hunter2") {
		t.Errorf("bad line: %v", out.err)
	}

	// In a terminal the users are asked until an empty name; a mismatch is
	// asked again.
	fakeTerminal(t, "one", "other", "right", "right")

	out = typesRun(t, directory, "carol\ncarol\n\n",
		"secret", "generate", "--replace", "--type", "htpasswd-plain", "plain")

	if got := readSecretFile(t, directory, "plain"); out.err != nil ||
		got != "carol:{PLAIN}right\n" {
		t.Errorf("asked users: %v, %d bytes\n%s", out.err, len(got), out.stderr)
	}

	if strings.Contains(out.stderr, "right") {
		t.Errorf("the prompt shows a password:\n%s", out.stderr)
	}
}

func TestSecretGenerateCertificateKey(t *testing.T) {
	directory := typesProject(t)

	// With a domain in taito.yaml the key needs no terminal.
	out := typesRun(t, directory, "", "secret", "generate", "tls")

	if out.err != nil {
		t.Fatal(out.err)
	}

	key, _ := pem.Decode([]byte(readSecretFile(t, directory, "tls")))

	if key == nil || key.Type != "PRIVATE KEY" {
		t.Fatal("tls holds no private key")
	}

	data, err := os.ReadFile(filepath.Join(directory, "tls.csr"))

	if err != nil {
		t.Fatal(err)
	}

	block, _ := pem.Decode(data)

	if block == nil {
		t.Fatal("tls.csr holds no request")
	}

	request, err := x509.ParseCertificateRequest(block.Bytes)

	if err != nil || request.CheckSignature() != nil {
		t.Fatalf("request: %v", err)
	}

	if request.Subject.CommonName != "www.example.com" ||
		strings.Join(request.Subject.Organization, "") != "Example" ||
		strings.Join(request.EmailAddresses, "") != "ops@example.com" {
		t.Errorf("subject: %v %v", request.Subject, request.EmailAddresses)
	}

	if strings.Contains(string(data), "PRIVATE KEY") ||
		!strings.Contains(out.stderr, "tls.csr") {
		t.Errorf("request file or message is wrong:\n%s", out.stderr)
	}

	// Without a domain the secret needs a terminal, which asks for it.
	out = typesRun(t, directory, "", "secret", "generate", "asked")

	if out.err == nil || !strings.Contains(out.err.Error(), "generate.domain") {
		t.Errorf("no domain: %v", out.err)
	}

	fakeTerminal(t)

	out = typesRun(t, directory, "*.example.org\nFI\n\n\nExample\n\n\n",
		"secret", "generate", "asked")

	if out.err != nil {
		t.Fatal(out.err)
	}

	data, _ = os.ReadFile(filepath.Join(directory, "asked.csr"))
	block, _ = pem.Decode(data)

	if block == nil {
		t.Fatal("asked.csr holds no request")
	}

	request, err = x509.ParseCertificateRequest(block.Bytes)

	if err != nil || request.Subject.CommonName != "*.example.org" ||
		strings.Join(request.Subject.Country, "") != "FI" ||
		strings.Join(request.Subject.Organization, "") != "Example" {
		t.Errorf("asked request: %v", err)
	}
}

func TestSecretGeneratePlanNamesTheNewMethods(t *testing.T) {
	directory := typesProject(t)
	out := typesRun(t, directory, "", "secret", "generate", "--all", "--plan")

	for _, want := range []string{
		"contents of a file",
		"users and passwords, hashed with bcrypt",
		"users and passwords, in plain text",
		"private key and certificate request for www.example.com",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("plan lacks %q: %v\n%s", want, out.err, out.stdout)
		}
	}
}
