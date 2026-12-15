package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSectionScaffoldIsCommentedAndValidWhenUncommented(t *testing.T) {
	root := t.TempDir()

	for name, content := range map[string]string{
		"server/Dockerfile.build":           "FROM scratch\n",
		"admin/Dockerfile":                  "FROM scratch\n",
		"scripts/helm/Chart.yaml":           "apiVersion: v2\nname: app\nversion: 1.0.0\n",
		"scripts/helm.yaml":                 "replicas: 1\n",
		"scripts/terraform/gcp/main.tf":     "",
		"scripts/terraform/notes/README.md": "",
	} {
		path := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	variables := map[string]string{
		"taito_project":    "orders",
		"taito_containers": "server admin database",
	}
	scaffold := sectionScaffold(
		root,
		variables,
		map[string]bool{"docker": true, "helm": true, "terraform": true},
	)

	for _, line := range strings.Split(strings.TrimSuffix(scaffold, "\n"), "\n") {
		if !strings.HasPrefix(line, "#") {
			t.Fatalf("line %q of the scaffold is not a comment:\n%s", line, scaffold)
		}
	}

	// As comments, the drafts change nothing.
	file, err := parseConfig([]byte("version: 1\n" + scaffold))

	if err != nil {
		t.Fatal(err)
	}

	if config, err := file.Resolve(
		"",
	); err != nil || len(config.Images) > 0 ||
		len(config.Deployments.Helm) > 0 {
		t.Fatalf("commented drafts were read: %v, %+v", err, config)
	}

	// Uncommented, they are valid sections that name what the Bash version used.
	var uncommented strings.Builder

	for _, line := range strings.Split(scaffold, "\n") {
		if text := strings.TrimPrefix(
			line,
			"# ",
		); text != line && !strings.HasPrefix(strings.TrimSpace(text), "#") &&
			strings.HasPrefix(text, " ") ||
			strings.HasSuffix(text, ":") && !strings.Contains(text, " ") {
			uncommented.WriteString(text + "\n")
		}
	}

	file, err = parseConfig(
		[]byte(
			"version: 1\nkubernetes: {context: ctx, namespace: orders}\n" + uncommented.String(),
		),
	)

	if err != nil {
		t.Fatalf("%v\n%s", err, uncommented.String())
	}

	config, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	if config.Images["server"].BakeTarget != "server" ||
		config.Images["admin"].ImageTagVariable != "TAG" ||
		len(config.Images) != 2 {
		t.Errorf("images: %+v", config.Images)
	}

	if release := config.Deployments.Helm["app"]; release.Name != "orders-local" ||
		release.Chart != "scripts/helm" ||
		strings.Join(release.Values, " ") != "scripts/helm.yaml scripts/helm-local.yaml" {
		t.Errorf("helm: %+v", release)
	}

	if modules := config.Deployments.Terraform; len(modules) != 1 ||
		modules["gcp"].Directory != "scripts/terraform/gcp" {
		t.Errorf("terraform: %+v", modules)
	}

	if sectionScaffold(root, variables, map[string]bool{"docker-compose": true}) != "" {
		t.Error("a scaffold without the docker, helm or terraform plugin")
	}
}
