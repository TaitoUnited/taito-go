package project

import "testing"

// TestProjectNameFallsBackBetweenNameAndLegacyProject gives the Go
// commands and the runtime one project name: name, or legacy.project.
func TestProjectNameFallsBackBetweenNameAndLegacyProject(t *testing.T) {
	named := Effective{Name: "shop", Legacy: &LegacyConfig{}}

	if variables, err := named.BashVariables(
		nil,
	); err != nil || variables["taito_project"] != "shop" ||
		named.ProjectName() != "shop" {
		t.Errorf(
			"name only: taito_project %q, ProjectName %q, err %v",
			variables["taito_project"],
			named.ProjectName(),
			err,
		)
	}

	legacy := Effective{Legacy: &LegacyConfig{Project: "shop-old"}}

	if variables, _ := legacy.BashVariables(
		nil,
	); variables["taito_project"] != "shop-old" ||
		legacy.ProjectName() != "shop-old" {
		t.Errorf("legacy only: %q, %q", variables["taito_project"], legacy.ProjectName())
	}

	both := Effective{Name: "shop", Legacy: &LegacyConfig{Project: "shop-dev"}}

	if variables, _ := both.BashVariables(
		nil,
	); variables["taito_project"] != "shop-dev" ||
		both.ProjectName() != "shop" {
		t.Errorf("both: %q, %q", variables["taito_project"], both.ProjectName())
	}
}
