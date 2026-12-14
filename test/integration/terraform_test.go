//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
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
      state: states/dev.tfstate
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

	// The state is relative to the project root. The module has no
	// backend block, so Taito passes it with -state.
	state := filepath.Join(p.root, "states", "dev.tfstate")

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

			Steps []struct {
				Terraform, Action string

				Result map[string]struct {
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
		out := p.ok("", "environment", "apply", "--env", "local", "--dry-run")

		if !strings.Contains(out, "Plan: 1 to add") {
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

		if !strings.Contains(text, `image_tag = "v1"`) ||
			!strings.Contains(text, "token = <sensitive>") {
			t.Fatalf("output: %s", text)
		}

		for _, action := range []string{"output", "info"} {
			document, result := outputs(action)

			if tag := result["image_tag"]; tag.Value == nil || *tag.Value != "v1" || tag.Sensitive {
				t.Errorf("%s: image_tag %+v in %s", action, tag, document)
			}

			if token := result["token"]; !token.Sensitive || token.Value != nil ||
				strings.Contains(document, "keep-out") {
				t.Errorf("%s: the sensitive output is not hidden: %s", action, document)
			}
		}
	})

	t.Run("module commands", func(t *testing.T) {
		out := p.ok("", "terraform", "module", "plan", "--env", "local", "app")

		if !strings.Contains(out, "No changes") && !strings.Contains(out, "image_tag") {
			t.Fatalf("module plan: %s", out)
		}

		p.ok("", "terraform", "module", "apply", "--env", "local", "app")

		// Without --image-tag the variable has its default again.
		if _, result := outputs(
			"output",
		); result["image_tag"].Value == nil ||
			*result["image_tag"].Value != "none" {
			t.Fatalf("image_tag after module apply: %+v", result["image_tag"])
		}
	})

	t.Run("destroy", func(t *testing.T) {
		// Without a terminal, a teardown needs --yes.
		out := p.taito("", "environment", "destroy", "--env", "local")

		if out.code != 2 || !strings.Contains(out.stderr, "--yes") {
			t.Fatalf("destroy without --yes: exit status %d: %s", out.code, out.stderr)
		}

		p.ok("", "environment", "destroy", "--env", "local", "--yes")

		if _, result := outputs("output"); len(result) != 0 {
			t.Fatalf("outputs after destroy: %+v", result)
		}
	})
}

// A module with a backend block gets the settings of backendConfigs, which
// are relative to the project root, and
// the options of initOptions at terraform init, its import_state script
// runs before a change, and a workflow runs tasks between its steps.
func TestTerraformBackendAndWorkflowTasks(t *testing.T) {
	t.Parallel()

	p := newProject(t, `version: 1
deployments:
  terraform:
    shared:
      directory: shared
      backendConfigs: [shared/backend.hcl]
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
	p.write(
		"shared/main.tf",
		"terraform {\n  backend \"local\" {}\n}\n\nresource \"terraform_data\" \"shared\" {\n  input = \"shared\"\n}\n",
	)
	p.write("shared/backend.hcl", "path = \"configured.tfstate\"\n")
	p.write("shared/import_state", "#!/bin/sh\necho imported >> imports.txt\n")
	p.tool("terraform", terraformImage, "none", "TF_CLI_ARGS", "TF_CLI_ARGS_init")

	if err := os.Chmod(filepath.Join(p.root, "shared", "import_state"), 0o755); err != nil {
		t.Fatal(err)
	}

	state := filepath.Join(p.root, "shared", "configured.tfstate")

	// A dry run plans the module, and runs neither the importer nor a task.
	out := p.ok("", "environment", "apply", "--env", "local", "--dry-run")

	if !strings.Contains(out, "Plan: 1 to add") {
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

// A module that declares the local backend gets the state file at
// terraform init, as the path of that backend, so that Terraform prints no
// warning about the deprecated -state. A state file that an older version
// left relative to the module directory is still used, with a note.
func TestTerraformLocalBackendState(t *testing.T) {
	t.Parallel()

	config := func(state string) string {
		return `version: 1
deployments:
  terraform:
    app:
      directory: infra
      state: ` + state + `
      applyOptions: [-auto-approve, -input=false]
      destroyOptions: [-auto-approve, -input=false]
      imageTagVariable: image_tag
`
	}

	p := newProject(t, config("states/dev.tfstate"))
	p.write("infra/main.tf", "terraform {\n  backend \"local\" {}\n}\n\n"+terraformModule)
	p.tool("terraform", terraformImage, "none", "TF_CLI_ARGS", "TF_CLI_ARGS_init")

	if out := p.ok(
		"", "terraform", "module", "apply", "--env", "local", "--plan", "app",
	); !strings.Contains(out, "-backend-config=path="+
		filepath.Join(p.root, "states", "dev.tfstate")) ||
		strings.Contains(out, "-state=") {
		t.Fatalf("plan: %s", out)
	}

	out := p.taito("", "terraform", "module", "apply", "--env", "local", "app")

	if out.code != 0 || strings.Contains(out.stdout+out.stderr, "Deprecated flag") {
		t.Fatalf("apply: exit status %d\nstdout: %s\nstderr: %s", out.code, out.stdout, out.stderr)
	}

	if content := p.read("states/dev.tfstate"); !strings.Contains(content, "terraform_data") {
		t.Fatalf("state at the project root: %s", content)
	}

	// The state of an older configuration, relative to the module.
	if err := os.Rename(
		filepath.Join(p.root, "states", "dev.tfstate"),
		filepath.Join(p.root, "infra", "old.tfstate"),
	); err != nil {
		t.Fatal(err)
	}

	p.write("taito.yaml", config("old.tfstate"))

	// Without a state the plan would add the resource again.
	out = p.taito("", "terraform", "module", "plan", "--env", "local", "app")

	if out.code != 0 || !strings.Contains(out.stdout, "No changes") ||
		!strings.Contains(
			out.stderr,
			"state old.tfstate is read relative to the module directory",
		) {
		t.Fatalf(
			"plan with a module-relative state: exit status %d\nstdout: %s\nstderr: %s",
			out.code,
			out.stdout,
			out.stderr,
		)
	}

	if _, err := os.Stat(filepath.Join(p.root, "old.tfstate")); err == nil {
		t.Fatal("the plan wrote a state at the project root")
	}
}

// A module with a remote backend, the http backend against the state
// server of testdata/stateserver in a container, gets its address from a
// backend config at the project root; the state and the locks go to the
// server, and nothing to the project.
func TestTerraformHTTPBackend(t *testing.T) {
	t.Parallel()

	// The server runs in the Terraform image, which has wget for the
	// probes, built for the architecture of the Docker engine.
	binaries, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	arch := strings.TrimSpace(docker(t, "version", "--format", "{{.Server.Arch}}"))
	build := exec.Command(
		"go",
		"build",
		"-o",
		filepath.Join(binaries, "stateserver"),
		"./testdata/stateserver",
	)

	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch)

	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the state server: %v\n%s", err, out)
	}

	network, container := startBackend(
		t,
		terraformImage,
		[]string{"--volume", binaries + ":/server:ro", "--entrypoint", "/server/stateserver"},
		nil,
		"wget",
		"-q",
		"-O",
		"/dev/null",
		"http://127.0.0.1:8080/stats",
	)

	// fetch returns what the server has at path.
	fetch := func(path string) string {
		t.Helper()

		out, _ := exec.Command("docker", "exec", container, "wget", "-q", "-O", "-", "http://127.0.0.1:8080"+path).
			Output()

		return string(out)
	}

	stats := func() (locks, held int) {
		t.Helper()

		var counts struct{ Locks, Held int }

		if err := json.Unmarshal([]byte(fetch("/stats")), &counts); err != nil {
			t.Fatal(err)
		}

		return counts.Locks, counts.Held
	}

	address := "http://" + backendHost + ":8080/states/dev"

	p := newProject(t, `version: 1
deployments:
  terraform:
    app:
      directory: infra
      backendConfigs: [backends/dev.hcl]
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
    destroy: teardown
`)
	p.write("infra/main.tf", "terraform {\n  backend \"http\" {}\n}\n\n"+terraformModule)
	p.write(
		"backends/dev.hcl",
		fmt.Sprintf(
			"address = %q\nlock_address = %q\nunlock_address = %q\n",
			address,
			address,
			address,
		),
	)
	p.tool("terraform", terraformImage, network, "TF_CLI_ARGS", "TF_CLI_ARGS_init")

	p.ok("", "environment", "apply", "--env", "local", "--image-tag", "v2")

	if state := fetch(
		"/states/dev",
	); !strings.Contains(state, "terraform_data") ||
		!strings.Contains(state, `"v2"`) {
		t.Fatalf("state on the server: %s", state)
	}

	if locks, held := stats(); locks == 0 || held != 0 {
		t.Fatalf("apply took %d locks and holds %d", locks, held)
	}

	if matches, _ := filepath.Glob(filepath.Join(p.root, "infra", "*.tfstate")); len(matches) > 0 {
		t.Fatalf("state files in the module: %v", matches)
	}

	// terraform output reads the backend of the last init.
	out := p.ok("", "environment", "output", "--env", "local")

	if !strings.Contains(out, `image_tag = "v2"`) {
		t.Fatalf("output: %s", out)
	}

	p.ok("", "environment", "destroy", "--env", "local", "--yes")

	if state := fetch("/states/dev"); strings.Contains(state, "terraform_data") {
		t.Fatalf("state after destroy: %s", state)
	}

	if _, held := stats(); held != 0 {
		t.Fatalf("%d locks held after destroy", held)
	}
}
