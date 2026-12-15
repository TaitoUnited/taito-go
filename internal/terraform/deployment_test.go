package terraform

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func lines(commands []process.Command) string {
	text := make([]string, len(commands))

	for i, command := range commands {
		text[i] = process.QuoteArgs(command.Arguments)
	}

	return strings.Join(text, "\n")
}

func TestPlanIsolatesInitFromCLIArgs(t *testing.T) {
	deployment := Deployment{
		Directory: t.TempDir(),
		State:     "state.tfstate",
		Backend: []string{
			"-backend-config=bucket=b",
		},
		PlanOptions: []string{"-lock=false"},
		ImportState: true,
	}
	commands, err := deployment.Commands("plan", []string{"-target=x"})

	if err != nil {
		t.Fatal(err)
	}

	want := "terraform init -reconfigure -backend-config=bucket=b\nterraform plan -lock=false -state=state.tfstate -target=x"

	if got := lines(commands); got != want {
		t.Fatalf("commands:\n%s", got)
	}

	// Terraform adds the words of these variables to the command line: an
	// inherited -migrate-state or -destroy must not reach it.
	if !slices.Equal(commands[0].Unset, []string{"TF_CLI_ARGS", "TF_CLI_ARGS_init"}) ||
		!slices.Equal(commands[1].Unset, []string{"TF_CLI_ARGS", "TF_CLI_ARGS_plan"}) {
		t.Fatalf("unset = %q, %q", commands[0].Unset, commands[1].Unset)
	}
}

// Environments that share a module directory do not share the backend
// that init selected: each command of a run names the data directory.
func TestCommandsNameTheDataDirectory(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "import_state"), nil, 0o700); err != nil {
		t.Fatal(err)
	}

	deployment := Deployment{
		Directory:   directory,
		DataDir:     ".terraform/taito-go/dev",
		ImportState: true,
	}
	commands, err := deployment.Commands("apply", nil)

	if err != nil || len(commands) != 3 {
		t.Fatalf("commands %v, %v", commands, err)
	}

	for _, command := range commands {
		if !slices.Equal(command.Environment, []string{"TF_DATA_DIR=.terraform/taito-go/dev"}) {
			t.Errorf("%s: environment %q", command.String(), command.Environment)
		}
	}

	if !slices.Equal(commands[2].Unset, []string{"TF_CLI_ARGS", "TF_CLI_ARGS_apply"}) {
		t.Errorf("unset = %q", commands[2].Unset)
	}
}

func TestApplyRunsStateImporter(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "import_state"), nil, 0o700); err != nil {
		t.Fatal(err)
	}

	deployment := Deployment{
		Directory:    directory,
		State:        "s",
		ApplyOptions: []string{"-auto-approve"},
		ImportState:  true,
	}
	commands, err := deployment.Commands("apply", nil)

	if err != nil {
		t.Fatal(err)
	}

	want := "terraform init -reconfigure\n./import_state\nterraform apply -auto-approve -state=s"

	if got := lines(commands); got != want {
		t.Fatalf("commands:\n%s", got)
	}
}

func TestCommandsRejectUnknownOperation(t *testing.T) {
	if _, err := (Deployment{State: "s"}).Commands("import", nil); err == nil {
		t.Fatal("unknown operation accepted")
	}
}

func TestLocalBackendGetsTheStateAtInit(t *testing.T) {
	deployment := Deployment{Directory: t.TempDir(), State: "/p/dev.tfstate", LocalBackend: true,
		Backend: []string{"-backend-config=/p/b.hcl"}, ApplyOptions: []string{"-auto-approve"}}
	commands, err := deployment.Commands("apply", nil)

	if err != nil {
		t.Fatal(err)
	}

	want := "terraform init -reconfigure -backend-config=/p/b.hcl -backend-config=path=/p/dev.tfstate\nterraform apply -auto-approve"

	if got := lines(commands); got != want {
		t.Fatalf("commands:\n%s", got)
	}

	if !slices.Equal(deployment.Backend, []string{"-backend-config=/p/b.hcl"}) {
		t.Fatalf("Commands changed Backend: %q", deployment.Backend)
	}
}

func TestDeclaresLocalBackend(t *testing.T) {
	tests := map[string]bool{
		"terraform {\n  backend \"local\" {}\n}\n":                       true,
		"terraform {\n\tbackend \"local\" {\n\t\tpath = \"x\"\n\t}\n}\n": true,
		"terraform {\n  backend \"gcs\" {}\n}\n":                         false,
		"# backend \"local\" {}\n":                                       false,
		"resource \"terraform_data\" \"x\" {}\n":                         false,
	}

	for content, want := range tests {
		directory := t.TempDir()

		if err := os.WriteFile(
			filepath.Join(directory, "main.tf"),
			[]byte(content),
			0o600,
		); err != nil {
			t.Fatal(err)
		}

		if got := DeclaresLocalBackend(directory); got != want {
			t.Errorf("DeclaresLocalBackend(%q) = %t", content, got)
		}
	}

	if DeclaresLocalBackend(filepath.Join(t.TempDir(), "missing")) {
		t.Error("a missing module declares a local backend")
	}
}

func TestStateIsOptional(t *testing.T) {
	commands, err := (Deployment{}).Commands("apply", []string{"-var=x=1"})

	if err != nil {
		t.Fatal(err)
	}

	if got := commands[len(commands)-1].String(); got != "terraform apply -var=x=1" {
		t.Fatalf("apply = %s", got)
	}
}
