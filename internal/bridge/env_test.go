package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComposeActionFromEnvPrefixesServices(t *testing.T) {
	for _, test := range []struct {
		values  map[string]string
		args    []string
		service string
		detach  bool
	}{
		{map[string]string{"taito_project": "demo", "taito_env": "local", "taito_target": "server", "taito_target_env": "local"}, []string{"logs"}, "demo-server", false},
		{map[string]string{"taito_project": "demo", "taito_env": "dev", "taito_target": "server"}, []string{"exec", "sh"}, "demo-dev-server", false},
		{map[string]string{"taito_project": "demo", "taito_env": "dev", "taito_target": "demo-x"}, []string{"logs"}, "demo-x", false},
		{map[string]string{"taito_project": "demo", "taito_target_env": "dev"}, []string{"start"}, "", true},
	} {
		action, err := composeActionFromEnv(env(test.values), test.args)

		if err != nil || action.Service != test.service || action.Detach != test.detach ||
			action.Kind != "compose" {
			t.Errorf("%v %q: %+v, %v", test.values, test.args, action, err)
		}
	}

	if _, err := composeActionFromEnv(env(nil), []string{"start", "--nope"}); err == nil {
		t.Error("unknown option accepted")
	}
}

func TestKubeContextOfFallsBackToZone(t *testing.T) {
	if kubeContext, namespace := kubeContextOf(
		env(map[string]string{"taito_zone": "zone"}),
	); kubeContext != "zone" ||
		namespace != "kube-system" {
		t.Fatalf("context %q, namespace %q", kubeContext, namespace)
	}

	if kubeContext, namespace := kubeContextOf(
		env(map[string]string{"taito_zone": "zone", "taito_namespace": "ns"}),
	); kubeContext != "ns" ||
		namespace != "ns" {
		t.Fatalf("context %q, namespace %q", kubeContext, namespace)
	}
}

func TestSecretValuesFromEnv(t *testing.T) {
	entries := secretValues(env(map[string]string{
		"taito_secret_names": "a.key b.key c.key",
		"secret_value_0":     "va",
		"secret_name_1":      "renamed.key",
		"secret_value_1":     "vb",
	}), "key")

	if len(entries) != 2 || entries[1].name != "renamed.key" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestProjectEnvironmentExportsTheCloudRunServices(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\ncloudRun: {project: acme, region: europe-north1, targets: {server: acme-api, admin-ui: acme-admin}}\n" +
		"legacy: {plugins: [gcp-run]}\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder

	if err := WriteProjectEnvironment(&out, []string{directory, "dev"}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"gcp_run_service_server=acme-api\x00", "gcp_run_service_admin_ui=acme-admin\x00", "taito_zone=acme\x00"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %q", want, out.String())
		}
	}
}

func TestProjectEnvironmentExportsTheZone(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\nzone: {name: acme-zone, provider: gcp, region: europe-west1}\nlegacy: {plugins: [terraform-zone]}\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder

	if err := WriteProjectEnvironment(&out, []string{directory, "zone"}); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"taito_type=zone\x00", "taito_zone=acme-zone\x00", "taito_provider=gcp\x00", "taito_plugins=terraform-zone\x00"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %q", want, out.String())
		}
	}
}

func TestProjectEnvironmentWithoutALegacySection(t *testing.T) {
	directory := t.TempDir()
	config := "version: 1\nenvironments: {dev: {}, prod: {}}\n"

	if err := os.WriteFile(
		filepath.Join(directory, "taito.yaml"),
		[]byte(config),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder

	if err := WriteProjectEnvironment(&out, []string{directory, "dev"}); err != nil {
		t.Fatal(err)
	}

	if want := "taito_environments=dev prod\x00"; !strings.HasPrefix(out.String(), "yaml\x00") ||
		!strings.Contains(out.String(), want) {
		t.Errorf("got %q, want the yaml source with %q", out.String(), want)
	}

	// taito-config.sh keeps configuring the 1.x commands until the project
	// has a legacy section.
	if err := os.WriteFile(filepath.Join(directory, "taito-config.sh"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	out.Reset()

	if err := WriteProjectEnvironment(&out, []string{directory, "dev"}); err != nil {
		t.Fatal(err)
	}

	if out.String() != "bash\x00ok\x00" {
		t.Errorf("got %q, want the bash source", out.String())
	}
}
