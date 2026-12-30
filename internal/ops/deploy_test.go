package ops

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// arguments returns the command lines of commands without their
// directories.
func arguments(commands []process.Command) string {
	lines := make([]string, len(commands))

	for index, command := range commands {
		lines[index] = process.QuoteArgs(command.Arguments)
	}

	return strings.Join(lines, "\n")
}

func TestTerraformPathsAreRelativeToTheProjectRoot(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()

		path := filepath.Join(root, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("infra/main.tf", "resource \"terraform_data\" \"x\" {}\n")
	write("backends/dev.hcl", "")
	write("infra/old.hcl", "")

	module := project.TerraformModule{
		Directory:      "infra",
		State:          "states/dev.tfstate",
		BackendConfigs: []string{"backends/dev.hcl", "old.hcl"},
	}
	config := project.Effective{
		Path:      filepath.Join(root, "taito.yaml"),
		Directory: root,
		Deployments: project.Deployments{
			Terraform: map[string]project.TerraformModule{"app": module},
			Workflows: map[string][]project.DeploymentStep{"up": {{Terraform: "app"}}},
		},
	}

	commands, err := Terraform(config, "app", "apply", "")

	if err != nil {
		t.Fatal(err)
	}

	// The state file does not exist yet, so it is at the project root;
	// old.hcl exists only in the module, as older versions read it.
	want := "terraform init -reconfigure -backend-config=" + filepath.Join(
		root,
		"backends/dev.hcl",
	) + " -backend-config=" +
		filepath.Join(
			root,
			"infra/old.hcl",
		) + "\nterraform apply -state=" + filepath.Join(
		root,
		"states/dev.tfstate",
	)

	if got := arguments(commands); got != want {
		t.Fatalf("commands:\n%s\nwant:\n%s", got, want)
	}

	notes := TerraformNotes(config, "app")

	if len(notes) != 1 || !strings.Contains(notes[0], "backend config old.hcl") ||
		!strings.Contains(notes[0], "infra/old.hcl") {
		t.Fatalf("notes: %q", notes)
	}

	if plan, err := Workflow(
		config, "up", false, "",
	); err != nil || !slices.Equal(plan.Notes, notes) {
		t.Fatalf("workflow notes: %q, %v", plan.Notes, err)
	}

	// A module with backend "local" gets the state at init, without the
	// deprecated -state; output still reads the state file of the
	// environment with -state, as it runs without init.
	write("infra/main.tf", "terraform {\n  backend \"local\" {}\n}\n")

	commands, err = Terraform(config, "app", "apply", "")

	if err != nil {
		t.Fatal(err)
	}

	got := arguments(commands)

	if !strings.HasSuffix(
		strings.Split(got, "\n")[0],
		"-backend-config=path="+filepath.Join(root, "states/dev.tfstate"),
	) ||
		strings.Contains(got, "-state=") {
		t.Fatalf("commands with a local backend:\n%s", got)
	}

	if commands, err = Terraform(
		config, "app", "output", "",
	); err != nil ||
		arguments(
			commands,
		) != "terraform output -state="+filepath.Join(
			root,
			"states/dev.tfstate",
		) {
		t.Fatalf("output: %s, %v", arguments(commands), err)
	}

	// A state file that exists in the module only is read there.
	write("infra/states/dev.tfstate", "{}")

	if commands, err = Terraform(
		config, "app", "output", "",
	); err != nil ||
		arguments(
			commands,
		) != "terraform output -state="+filepath.Join(
			root,
			"infra/states/dev.tfstate",
		) {
		t.Fatalf("output of a module-relative state: %s, %v", arguments(commands), err)
	}

	if notes := TerraformNotes(
		config,
		"app",
	); len(notes) != 2 ||
		!strings.Contains(notes[0], "state states/dev.tfstate") {
		t.Fatalf("notes: %q", notes)
	}
}

func TestHelmReportsAnUnknownReleaseBeforeTheCluster(t *testing.T) {
	config := project.Effective{Path: "taito.yaml"}

	_, err := HelmHistory(config, "app")

	if err == nil || !strings.Contains(err.Error(), `configure Helm release "app"`) {
		t.Fatalf("no releases: %v", err)
	}

	config = fixture()

	_, err = HelmHistory(config, "nope")

	if err == nil || !strings.Contains(err.Error(), `configure Helm release "nope"`) ||
		!strings.Contains(err.Error(), "(configured: app)") {
		t.Fatalf("unknown release: %v", err)
	}

	config.Kubernetes = nil

	_, err = HelmHistory(config, "app")

	if err == nil || !strings.Contains(err.Error(), "kubernetes.context") {
		t.Fatalf("no cluster: %v", err)
	}
}

func TestTerraformAsks(t *testing.T) {
	for options, want := range map[string]string{
		"":                                  "apply",
		"-auto-approve":                     "",
		"--auto-approve":                    "",
		"-auto-approve=true":                "",
		"-auto-approve=false":               "apply",
		"-auto-approve -auto-approve=false": "apply",
		"-var name=-auto-approve":           "apply",
	} {
		command := process.New(
			"",
			slices.Concat([]string{"terraform", "apply"}, strings.Fields(options))...)

		if got := TerraformAsks([]process.Command{command}); got != want {
			t.Errorf("%q: %q, want %q", options, got, want)
		}
	}
}
