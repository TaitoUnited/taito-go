//go:build integration

package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// zoneModule stands for the shared infrastructure of a zone. It needs no
// provider plugins, so that terraform init works without a network.
const zoneModule = `variable "zone" {
  type = string
}

resource "terraform_data" "cluster" {
  input = "${var.zone}-cluster"
}

output "cluster" {
  value = terraform_data.cluster.output
}
`

// TestZoneWorkflows applies, inspects and destroys a zone with the zone
// commands, which take no --env and run the lifecycle workflows of the zone
// directory with real Terraform and local state.
func TestZoneWorkflows(t *testing.T) {
	t.Parallel()

	p := newProject(t, `version: 1
zone:
  name: acme-dev
  provider: gcp
deployments:
  terraform:
    zone:
      directory: terraform
      state: zone.tfstate
      initOptions: [-input=false]
      applyOptions: [-auto-approve, -input=false, "-var=zone=acme-dev"]
      destroyOptions: [-auto-approve, -input=false, "-var=zone=acme-dev"]
  workflows:
    provision:
      - terraform: zone
    inspect:
      - terraform: zone
        action: output
    teardown:
      - terraform: zone
        action: destroy
  lifecycle:
    apply: provision
    info: inspect
    destroy: teardown
`)
	p.write("terraform/main.tf", zoneModule)
	p.tool("terraform", terraformImage, "none", "TF_CLI_ARGS", "TF_CLI_ARGS_init")

	// state is relative to the zone directory, as to a project root.
	state := filepath.Join(p.root, "zone.tfstate")

	t.Run("plan", func(t *testing.T) {
		out := p.ok("", "zone", "apply", "--plan")

		if !strings.Contains(out, "# Environment    zone") ||
			!strings.Contains(out, "terraform apply -auto-approve") {
			t.Fatalf("plan: %s", out)
		}
	})

	t.Run("--env is refused", func(t *testing.T) {
		out := p.taito("", "zone", "apply", "--env", "local")

		if out.code != 2 || !strings.Contains(out.stderr, "a zone has no environments") {
			t.Fatalf("exit status %d: %s", out.code, out.stderr)
		}
	})

	t.Run("apply", func(t *testing.T) {
		p.ok("", "zone", "apply")

		if _, err := os.Stat(state); err != nil {
			t.Fatalf("apply wrote no state at %s: %v", state, err)
		}
	})

	t.Run("status", func(t *testing.T) {
		out := p.ok("", "zone", "status")

		if !strings.Contains(out, `cluster = "acme-dev-cluster"`) {
			t.Fatalf("status: %s", out)
		}
	})

	t.Run("destroy", func(t *testing.T) {
		// Without a terminal, destroying a zone needs --yes.
		out := p.taito("", "zone", "destroy")

		if out.code != 2 || !strings.Contains(out.stderr, "--yes") {
			t.Fatalf("destroy without --yes: exit status %d: %s", out.code, out.stderr)
		}

		p.ok("", "zone", "destroy", "--yes")

		if out := p.ok("", "zone", "status"); strings.Contains(out, "acme-dev-cluster") {
			t.Fatalf("status after destroy: %s", out)
		}
	})
}
