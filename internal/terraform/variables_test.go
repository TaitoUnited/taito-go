package terraform

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestLegacyEnvironmentMatchesTheBashExport(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "variables.tf"),
		[]byte(`variable "x" { type = list(string) }`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	got := LegacyEnvironment([]string{
		"HOME=/home/u",
		"taito_zone=acme",
		"postgres_instances=a  b",
		"mysql_instances=",
		"kubernetes_name=k",
		"link_urls=x",
		"PATH=/bin",
		"_x=1",
		"a_=1",
		"TF_VAR_taito_zone=preset",
		"json_settings={\"a\":1}",
		"taito_buckets=one two",
		"st_one_name=b1",
		"st_one_cors=*",
		"taito_containers=server",
	}, directory)
	want := []string{
		"TF_LOG=INFO",
		"TF_PLUGIN_CACHE_DIR=/home/u/.terraform.d/plugin-cache",
		"taito_storages=b1 -",
		"taito_storage_classes=- -",
		"taito_storage_locations=- -",
		"taito_storage_days=- -",
		"taito_storage_cors= * -",
		"taito_storage_admins= - -",
		"taito_storage_object_admins= - -",
		"taito_storage_object_viewers= - -",
		"taito_backup_locations=- -",
		"taito_backup_days=- -",
		"taito_container_targets=server",
		"taito_function_targets=",
		"TF_VAR_TF_LOG=INFO",
		"TF_VAR_TF_PLUGIN_CACHE_DIR=/home/u/.terraform.d/plugin-cache",
		"TF_VAR_TF_VAR_taito_zone=preset",
		`TF_VAR_json_settings={"a":1}`,
		"TF_VAR_kubernetes_name=k",
		`TF_VAR_mysql_instances=[]`,
		`TF_VAR_postgres_instances=["a","b"]`,
		`TF_VAR_st_one_cors=["*"]`,
		"TF_VAR_st_one_name=b1",
		`TF_VAR_taito_backup_days=["-","-"]`,
		`TF_VAR_taito_backup_locations=["-","-"]`,
		`TF_VAR_taito_buckets=["one","two"]`,
		`TF_VAR_taito_container_targets=["server"]`,
		`TF_VAR_taito_containers=["server"]`,
		`TF_VAR_taito_function_targets=[]`,
		`TF_VAR_taito_storage_admins=["-","-"]`,
		`TF_VAR_taito_storage_classes=["-","-"]`,
		`TF_VAR_taito_storage_cors=["*","-"]`,
		`TF_VAR_taito_storage_days=["-","-"]`,
		`TF_VAR_taito_storage_locations=["-","-"]`,
		`TF_VAR_taito_storage_object_admins=["-","-"]`,
		`TF_VAR_taito_storage_object_viewers=["-","-"]`,
		`TF_VAR_taito_storages=["b1","-"]`,
	}

	if !slices.Equal(got, want) {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestLegacyEnvironmentKeepsStringsWithoutListVariables(t *testing.T) {
	got := LegacyEnvironment(
		[]string{"taito_storages=given", "postgres_instances=a b"},
		t.TempDir(),
	)

	if !slices.Contains(got, "TF_VAR_postgres_instances=a b") ||
		slices.Contains(got, "taito_storage_classes=") {
		t.Fatalf("got %q", got)
	}
}

func TestLegacyEnvironmentEscapesListWords(t *testing.T) {
	directory := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(directory, "variables.tf"),
		[]byte(`variable "x" { type = list(string) }`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	got := LegacyEnvironment([]string{`app_names=a"b c\d ${e}`, `app_rules= ["x"]`}, directory)

	for _, want := range []string{`TF_VAR_app_names=["a\"b","c\\d","$${e}"]`, `TF_VAR_app_rules= ["x"]`} {
		if !slices.Contains(got, want) {
			t.Fatalf("got %q, want %s", got, want)
		}
	}
}
