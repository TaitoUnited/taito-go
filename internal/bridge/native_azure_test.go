package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAzurePrepareLogsInTheServicePrincipal(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AAD_SERVICE_PRINCIPAL_CLIENT_ID", "")
	t.Setenv("AAD_SERVICE_PRINCIPAL_CLIENT_SECRET", "")

	env := map[string]string{
		"taito_mode":                                "ci",
		"AZURE_CLIENT_ID":                           "app",
		"taito_auth_id_token":                       "oidc",
		"taito_provider_org_id":                     "tenant",
		"taito_provider_billing_account_id":         "sub",
		"taito_command_requires_container_registry": "true",
		"taito_container_registry_provider":         "azure",
		"taito_container_registry":                  "acme.azurecr.io/app",
		"taito_command_requires_kubernetes":         "true",
		"kubernetes_name":                           "kube",
		"kubernetes_user":                           "clusterUser",
		"taito_zone":                                "acme",
	}
	step, _, runner := testStep(t, env)
	runner.On("az", "account", "show").Fails(1, "")

	if err := step.azurePrepare(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"az account show",
		"az login -u app --federated-token oidc --tenant tenant --service-principal",
		"az account set --subscription sub",
		"az acr login --name acme",
		"az aks get-credentials --name kube --resource-group acme",
		"kubelogin convert-kubeconfig -l spn",
		"kubectl version",
	}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q", runner.Lines())
	}

	if os.Getenv("AAD_SERVICE_PRINCIPAL_CLIENT_ID") != "app" {
		t.Fatal("service principal was not exported")
	}

	delete(env, "taito_auth_id_token")
	step, output, _ := testStep(t, env)

	var status ExitStatus

	if err := step.azurePrepare(); !errors.As(err, &status) ||
		!strings.Contains(output.String(), "AZURE_CLIENT_SECRET") {
		t.Fatalf("without a secret: %v, %q", err, output.String())
	}
}

func TestAzureClusterCredentialsSkipsAKnownUser(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	if err := os.MkdirAll(filepath.Join(home, ".kube"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(home, ".kube", "config"),
		[]byte("users:\n- name: clusterAdmin_acme_kube\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"kubernetes_name":  "kube",
		"kubernetes_admin": "clusterAdmin_acme_kube",
		"taito_zone":       "acme",
	}
	step, _, runner := testStep(t, env)

	if err := step.azureClusterCredentials(false); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("known user: %v, %q", err, runner.Lines())
	}

	step, _, runner = testStep(t, env)

	if err := step.azureClusterCredentials(true); err != nil ||
		runner.Lines()[0] != "az aks get-credentials --overwrite-existing --admin --name kube --resource-group acme" {
		t.Fatalf("reset: %v, %q", err, runner.Lines())
	}
}

func TestAzureResourceGroupsCreatesMissingGroups(t *testing.T) {
	env := map[string]string{
		"taito_commands_only_chain":         "/plugins/terraform/env-apply-50",
		"taito_provider":                    "azure",
		"taito_provider_org_id":             "org",
		"taito_resource_namespace_id":       "acme-app",
		"taito_provider_region":             "westeurope",
		"taito_provider_billing_account_id": "sub",
	}
	step, _, runner := testStep(t, env)
	runner.On("az", "group", "exists").Returns("false\n")

	if err := step.azureResourceGroups(); err != nil {
		t.Fatal(err)
	}

	if want := "az group create --name acme-app --location westeurope --subscription sub"; runner.Lines()[1] != want {
		t.Fatalf("ran %q", runner.Lines())
	}

	env["taito_commands_only_chain"] = ""
	step, _, runner = testStep(t, env)

	if err := step.azureResourceGroups(); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("without terraform: %v, %q", err, runner.Lines())
	}
}

func TestAzureZonePrivateDNSShowsTheAPIServer(t *testing.T) {
	env := map[string]string{
		"kubernetes_name":   "kube",
		"taito_vpn_enabled": "true",
		"taito_zone":        "acme",
	}
	step, output, runner := testStep(t, env)
	runner.On("az", "network", "nic", "list").
		Returns(`[{"ipConfigurations": [{"privateIpAddress": "10.0.0.4"}]}]`)
	runner.On("az", "aks", "show").Returns(`{"privateFqdn": "kube.privatelink.example"}`)
	runner.On("/bin/bash").Returns("")

	if err := step.azureZonePrivateDNS(); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(output.String(), "\n10.0.0.4 kube.privatelink.example\n") ||
		!slices.Contains(runner.Lines(), "az network nic list --resource-group acme-kube") {
		t.Fatalf("output %q, ran %q", output.String(), runner.Lines())
	}
}
