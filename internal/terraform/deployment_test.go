package terraform

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-cli/internal/process"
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
		Directory: t.TempDir(), State: "state.tfstate",
		Backend: []string{"-backend-config=bucket=b"}, PlanOptions: []string{"-lock=false"}, ImportState: true,
	}
	commands, err := deployment.Commands("plan", []string{"-target=x"})

	if err != nil {
		t.Fatal(err)
	}

	want := "terraform init -reconfigure -backend-config=bucket=b\nterraform plan -lock=false -state=state.tfstate -target=x"

	if got := lines(commands); got != want {
		t.Fatalf("commands:\n%s", got)
	}

	if !slices.Equal(commands[0].Environment, []string{"TF_CLI_ARGS=", "TF_CLI_ARGS_init="}) {
		t.Fatalf("init environment = %q", commands[0].Environment)
	}
}

func TestApplyRunsStateImporter(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(filepath.Join(directory, "import_state"), nil, 0o700); err != nil {
		t.Fatal(err)
	}

	deployment := Deployment{Directory: directory, State: "s", ApplyOptions: []string{"-auto-approve"}, ImportState: true}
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

func TestStateIsOptional(t *testing.T) {
	commands, err := (Deployment{}).Commands("apply", []string{"-var=x=1"})

	if err != nil {
		t.Fatal(err)
	}

	if got := commands[len(commands)-1].String(); got != "terraform apply -var=x=1" {
		t.Fatalf("apply = %s", got)
	}
}
