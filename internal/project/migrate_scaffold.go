package project

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// sectionScaffold drafts the images and deployments sections that the
// migration does not write, from the files and settings that the docker,
// helm and terraform plugins of the Bash version read, as YAML comments at the end of
// taito.yaml. Comments, as these sections would not do what the Bash version did: the
// Go images section builds a target of a Bake file, which Bash projects do
// not have, Helm gets values files without the substitutions of the Bash version, and
// Terraform gets neither the TF_VAR_ settings nor the backend that the Bash version
// chose. Nothing of it deploys until the user uncomments it. variables are
// those of the base configuration, plugins the enabled plugins.
func sectionScaffold(
	directory string,
	variables map[string]string,
	plugins map[string]bool,
) string {
	var lines []string

	if plugins["docker"] {
		lines = append(lines, imageScaffold(directory, variables)...)
	}

	var deployments []string

	if plugins["helm"] && isFile(filepath.Join(directory, "scripts", "helm", "Chart.yaml")) {
		deployments = append(deployments, helmScaffold(directory, variables)...)
	}

	if plugins["terraform"] {
		deployments = append(deployments, terraformScaffold(directory)...)
	}

	if len(deployments) > 0 {
		lines = append(append(lines, "deployments:"), deployments...)
	}

	if len(lines) == 0 {
		return ""
	}

	head := []string{
		"",
		"Drafts of the images and deployments sections, from the docker, helm and",
		"terraform plugins of Taito CLI (Bash). They are comments: as they are, they",
		"would not build or deploy what the Bash version did. Follow the notes in them, check",
		"each with '" + cliname.Command + " config explain' and a --plan, and then uncomment it.",
		"",
	}

	var text strings.Builder

	for _, line := range slices.Concat(head, lines) {
		text.WriteString(strings.TrimRight("# "+line, " ") + "\n")
	}

	return text.String()
}

// imageScaffold drafts an images entry for each container of
// taito_containers whose directory has the Dockerfile that the docker
// plugin builds: Dockerfile.build, or else Dockerfile.
func imageScaffold(directory string, variables map[string]string) []string {
	var lines []string

	for _, container := range strings.Fields(variables["taito_containers"]) {
		if !ValidName(container) {
			continue
		}

		dockerfile := ""

		for _, name := range []string{"Dockerfile.build", "Dockerfile"} {
			if isFile(filepath.Join(directory, container, name)) {
				dockerfile = container + "/" + name
				break
			}
		}

		if dockerfile == "" {
			continue
		}

		lines = append(
			lines,
			"  "+container+":",
			"    # The Bash version built ./"+container+" with "+dockerfile+" and pushed it to taito_container_registry.",
			"    # Write a docker-bake.hcl target "+container+" that does the same, with the tag in a",
			"    # variable such as TAG; imageTagVariable lets '"+cliname.Command+" image bake --image-tag' set it.",
			"    bakeFile: docker-bake.hcl",
			"    bakeTarget: "+container,
			"    imageTagVariable: TAG",
		)
	}

	if len(lines) == 0 {
		return nil
	}

	return append([]string{"images:"}, lines...)
}

// helmScaffold drafts the release of the chart in scripts/helm, which the
// helm plugin deploys as PROJECT-ENV.
func helmScaffold(directory string, variables map[string]string) []string {
	name := "PROJECT-${env.name}"

	if project := variables["taito_project"]; ValidName(project) {
		name = EscapeVariables(project) + "-${env.name}"
	}

	var values []string

	for _, file := range []string{"helm.yaml", "helm-${env.name}.yaml"} {
		if file == "helm.yaml" && !isFile(filepath.Join(directory, "scripts", file)) {
			continue
		}

		values = append(values, "scripts/"+file)
	}

	lines := []string{
		"  helm:",
		"    app:",
		"      # The Bash version deployed scripts/helm as the release PROJECT-ENV, with the values of",
		"      # scripts/helm.yaml and scripts/helm-ENV.yaml after replacing every Bash",
		"      # setting in them. Helm gets the values files unchanged here: replace those",
		"      # settings with literal values or per-environment files first.",
		"      name: " + name,
		"      chart: scripts/helm",
		"      install: true",
	}

	// A block list, as the { of ${env.name} would end a flow list.
	lines = append(lines, "      values:")

	for _, value := range values {
		lines = append(lines, "        - "+value)
	}

	return lines
}

// terraformScaffold drafts a module for each directory of scripts/terraform
// with Terraform files, which the terraform plugin applies.
func terraformScaffold(directory string) []string {
	root := filepath.Join(directory, "scripts", "terraform")
	entries, err := os.ReadDir(root)

	if err != nil {
		return nil
	}

	var lines []string

	for _, entry := range entries {
		if !entry.IsDir() || !ValidName(entry.Name()) ||
			!hasTerraformFiles(filepath.Join(root, entry.Name())) {
			continue
		}

		lines = append(
			lines,
			fmt.Sprintf("    %s:", entry.Name()),
			fmt.Sprintf("      directory: scripts/terraform/%s", entry.Name()),
		)
	}

	if len(lines) == 0 {
		return nil
	}

	return append([]string{
		"  terraform:",
		"    # The Bash version passed the settings as TF_VAR_ variables, with the values of",
		"    # scripts/terraform.yaml and scripts/terraform-ENV.yaml, and chose the backend",
		"    # from taito_state_bucket. Here a module gets neither: give it backendConfigs",
		"    # and the variables that it needs before applying it.",
	}, lines...)
}

// hasTerraformFiles reports whether directory has a .tf file.
func hasTerraformFiles(directory string) bool {
	matches, _ := filepath.Glob(filepath.Join(directory, "*.tf"))
	return len(matches) > 0
}

// isFile reports whether path is a regular file.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}
