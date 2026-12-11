//go:build integration

package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The module needs no provider plugins, so that terraform init works
// without a network: terraform_data is built into Terraform.
const terraformModule = `variable "image_tag" {
  type    = string
  default = "none"
}

resource "terraform_data" "release" {
  input = var.image_tag
}

output "image_tag" {
  value = terraform_data.release.output
}

output "token" {
  value     = "keep-out"
  sensitive = true
}
`

func TestTerraformEnvironmentWorkflows(t *testing.T) {
	t.Parallel()

	p := newProject(t, `version: 1
deployments:
  terraform:
    app:
      directory: infra
      state: dev.tfstate
      applyOptions: [-auto-approve, -input=false]
      destroyOptions: [-auto-approve, -input=false]
      imageTagVariable: image_tag
  workflows:
    provision:
      - terraform: app
    inspect:
      - terraform: app
        action: output
    teardown:
      - terraform: app
        action: destroy
  lifecycle:
    apply: provision
    output: inspect
    info: inspect
    destroy: teardown
`)
	p.write("infra/main.tf", terraformModule)
	p.tool("terraform", terraformImage, "none", "TF_CLI_ARGS", "TF_CLI_ARGS_init")

	state := filepath.Join(p.root, "infra", "dev.tfstate")

	// outputs returns the Terraform outputs of the environment as taito
	// prints them with --output json.
	outputs := func(action string) (string, map[string]struct {
		Sensitive bool
		Value     *string
	}) {
		t.Helper()

		text := p.ok("", "environment", action, "--env", "local", "--output", "json")

		var results struct {
			Workflow string
			Steps    []struct {
				Terraform, Action string
				Result            map[string]struct {
					Sensitive bool
					Value     *string
				}
			}
		}

		if err := json.Unmarshal([]byte(text), &results); err != nil || len(results.Steps) != 1 ||
			results.Workflow != "inspect" || results.Steps[0].Terraform != "app" || results.Steps[0].Action != "output" {
			t.Fatalf("environment %s --output json: %v\n%s", action, err, text)
		}

		return text, results.Steps[0].Result
	}

	t.Run("a dry run changes nothing", func(t *testing.T) {
		if out := p.ok("", "environment", "apply", "--env", "local", "--dry-run"); !strings.Contains(out, "Plan: 1 to add") {
			t.Fatalf("dry run: %s", out)
		}

		if _, err := os.Stat(state); err == nil {
			t.Fatal("a dry run wrote the state")
		}
	})

	t.Run("apply", func(t *testing.T) {
		p.ok("", "environment", "apply", "--env", "local", "--image-tag", "v1")

		if _, err := os.Stat(state); err != nil {
			t.Fatalf("apply wrote no state at %s: %v", state, err)
		}
	})

	t.Run("output and info", func(t *testing.T) {
		text := p.ok("", "environment", "output", "--env", "local")

		if !strings.Contains(text, `image_tag = "v1"`) || !strings.Contains(text, "token = <sensitive>") {
			t.Fatalf("output: %s", text)
		}

		for _, action := range []string{"output", "info"} {
			document, result := outputs(action)

			if tag := result["image_tag"]; tag.Value == nil || *tag.Value != "v1" || tag.Sensitive {
				t.Errorf("%s: image_tag %+v in %s", action, tag, document)
			}

			if token := result["token"]; !token.Sensitive || token.Value != nil || strings.Contains(document, "keep-out") {
				t.Errorf("%s: the sensitive output is not hidden: %s", action, document)
			}
		}
	})

	t.Run("module commands", func(t *testing.T) {
		if out := p.ok("", "terraform", "module", "plan", "--env", "local", "app"); !strings.Contains(out, "No changes") && !strings.Contains(out, "image_tag") {
			t.Fatalf("module plan: %s", out)
		}

		p.ok("", "terraform", "module", "apply", "--env", "local", "app")

		// Without --image-tag the variable has its default again.
		if _, result := outputs("output"); result["image_tag"].Value == nil || *result["image_tag"].Value != "none" {
			t.Fatalf("image_tag after module apply: %+v", result["image_tag"])
		}
	})

	t.Run("destroy", func(t *testing.T) {
		// Without a terminal, a teardown needs --yes.
		if out := p.taito("", "environment", "destroy", "--env", "local"); out.code != 2 || !strings.Contains(out.stderr, "--yes") {
			t.Fatalf("destroy without --yes: exit status %d: %s", out.code, out.stderr)
		}

		p.ok("", "environment", "destroy", "--env", "local", "--yes")

		if _, result := outputs("output"); len(result) != 0 {
			t.Fatalf("outputs after destroy: %+v", result)
		}
	})
}

// A module with a backend block gets the settings of backendConfigs and
// the options of initOptions at terraform init, its import_state script
// runs before a change, and a workflow runs tasks between its steps.
func TestTerraformBackendAndWorkflowTasks(t *testing.T) {
	t.Parallel()

	p := newProject(t, `version: 1
deployments:
  terraform:
    shared:
      directory: shared
      backendConfigs: [backend.hcl]
      initOptions: [-input=false, -lockfile=readonly]
      applyOptions: [-auto-approve, -input=false]
      destroyOptions: [-auto-approve, -input=false]
      importState: true
  workflows:
    provision:
      - task: note
      - terraform: shared
      - task: note
    teardown:
      - terraform: shared
        action: destroy
  lifecycle:
    apply: provision
    destroy: teardown
tasks:
  note:
    command: [sh, -c, 'echo "$(ls shared | grep -c tfstate)" >> notes.txt']
`)
	p.write("shared/main.tf", "terraform {\n  backend \"local\" {}\n}\n\nresource \"terraform_data\" \"shared\" {\n  input = \"shared\"\n}\n")
	p.write("shared/backend.hcl", "path = \"configured.tfstate\"\n")
	p.write("shared/import_state", "#!/bin/sh\necho imported >> imports.txt\n")
	p.tool("terraform", terraformImage, "none", "TF_CLI_ARGS", "TF_CLI_ARGS_init")

	if err := os.Chmod(filepath.Join(p.root, "shared", "import_state"), 0o755); err != nil {
		t.Fatal(err)
	}

	state := filepath.Join(p.root, "shared", "configured.tfstate")

	// A dry run plans the module, and runs neither the importer nor a task.
	if out := p.ok("", "environment", "apply", "--env", "local", "--dry-run"); !strings.Contains(out, "Plan: 1 to add") {
		t.Fatalf("dry run: %s", out)
	}

	for _, name := range []string{"shared/imports.txt", "notes.txt"} {
		if _, err := os.Stat(filepath.Join(p.root, name)); err == nil {
			t.Fatalf("a dry run wrote %s", name)
		}
	}

	p.ok("", "environment", "apply", "--env", "local")

	if _, err := os.Stat(state); err != nil {
		t.Fatalf("the state is not where backend.hcl puts it: %v", err)
	}

	if got := p.read("shared/imports.txt"); got != "imported\n" {
		t.Fatalf("runs of import_state: %q", got)
	}

	// The tasks ran before and after the module.
	if got := p.read("notes.txt"); got != "0\n1\n" {
		t.Fatalf("state files seen by the tasks: %q", got)
	}

	p.ok("", "environment", "destroy", "--env", "local", "--yes")

	if content := p.read("shared/configured.tfstate"); strings.Contains(content, "terraform_data") {
		t.Fatalf("state after destroy: %s", content)
	}
}
