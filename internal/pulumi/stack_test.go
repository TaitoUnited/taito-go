package pulumi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func write(t *testing.T, path, content string) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A policy pack is found as Node.js finds a package: in the node_modules
// of the program or of a directory above it, also above the project.
func TestPolicyPackIsFoundLikeANodePackage(t *testing.T) {
	workspace := t.TempDir()
	root := filepath.Join(workspace, "acme")
	program := filepath.Join(root, "infra", "app")
	name := "@taito/infra-policies"

	write(t, filepath.Join(program, "Pulumi.yaml"), "name: acme\n")

	if _, err := PolicyPack(root, program, name); err == nil ||
		!strings.Contains(err.Error(), "is not installed") ||
		!strings.Contains(err.Error(), "Install the dependencies") {
		t.Fatalf("missing pack: %v", err)
	}

	// The workspace of a package manager keeps it above the project.
	above := filepath.Join(workspace, "node_modules", name)
	write(t, filepath.Join(above, "PulumiPolicy.yaml"), "runtime: nodejs\n")

	if pack, err := PolicyPack(root, program, name); err != nil || pack != above {
		t.Fatalf("pack above the project: %q, %v", pack, err)
	}

	// The nearest one wins.
	near := filepath.Join(root, "infra", "node_modules", name)
	write(t, filepath.Join(near, "PulumiPolicy.yaml"), "runtime: nodejs\n")

	if pack, err := PolicyPack(root, program, name); err != nil || pack != near {
		t.Fatalf("pack of the infra directory: %q, %v", pack, err)
	}

	// A package that is no policy pack does not pass for one.
	write(t, filepath.Join(program, "node_modules", name, "package.json"), "{}\n")

	if _, err := PolicyPack(root, program, name); err == nil ||
		!strings.Contains(err.Error(), "is not a policy pack") {
		t.Fatalf("package without PulumiPolicy.yaml: %v", err)
	}

	// A directory of the project.
	write(t, filepath.Join(root, "policies", "PulumiPolicy.yaml"), "runtime: nodejs\n")

	if pack, err := PolicyPack(root, program, "./policies"); err != nil ||
		pack != filepath.Join(root, "policies") {
		t.Fatalf("directory: %q, %v", pack, err)
	}

	if _, err := PolicyPack(root, program, "./none"); err == nil {
		t.Fatal("a missing directory was accepted")
	}
}

func TestSecretsProviderOfASettingsFile(t *testing.T) {
	directory := t.TempDir()

	for content, want := range map[string]string{
		"secretsprovider: gcpkms://projects/acme-dev/locations/x/keyRings/pulumi/cryptoKeys/state\n" +
			"encryptedkey: abc\n": "gcpkms://projects/acme-dev/locations/x/keyRings/pulumi/cryptoKeys/state",
		"config: {}\nsecretsprovider: \"awskms://alias/acme\" # key\n": "awskms://alias/acme",
		"encryptionsalt: v1:abc\n":                                     "passphrase",
		"config:\n  secretsprovider: nested\n":                         "",
	} {
		file := filepath.Join(directory, "Pulumi.dev.yaml")
		write(t, file, content)

		if got := SecretsProvider(file); got != want {
			t.Errorf("%q: %q, want %q", content, got, want)
		}
	}

	if got := SecretsProvider(filepath.Join(directory, "none.yaml")); got != "" {
		t.Errorf("missing file: %q", got)
	}
}

// No command can be built without a stack and a backend, and no preview
// or update without a policy pack.
func TestCommandsNeedAStackABackendAndAPolicyPack(t *testing.T) {
	complete := Stack{
		Directory: "/acme/infra/app", Name: "dev", Backend: "gs://acme-dev-pulumi-state",
		PolicyPacks: []string{"/acme/infra/node_modules/@taito/infra-policies"},
	}

	for name, change := range map[string]func(*Stack){
		"stack":   func(stack *Stack) { stack.Name = "" },
		"backend": func(stack *Stack) { stack.Backend = "" },
		"pack":    func(stack *Stack) { stack.PolicyPacks = nil },
	} {
		stack := complete
		change(&stack)

		if _, err := stack.Up(true, nil); err == nil {
			t.Errorf("up without a %s was built", name)
		}

		if _, err := stack.Preview(nil); err == nil {
			t.Errorf("preview without a %s was built", name)
		}
	}

	up, err := complete.Up(false, []string{"--exclude", "**LoadBalancer**"})
	want := "pulumi up --stack dev --policy-pack /acme/infra/node_modules/@taito/infra-policies " +
		"--exclude '**LoadBalancer**' --non-interactive"

	if err != nil || process.QuoteArgs(up.Arguments) != want ||
		Asks([]process.Command{up}) != "up" {
		t.Errorf("up: %v\n%s", err, process.QuoteArgs(up.Arguments))
	}

	approved, _ := complete.Up(true, nil)

	if Asks([]process.Command{approved}) != "" {
		t.Error("an approved update asks")
	}
}
