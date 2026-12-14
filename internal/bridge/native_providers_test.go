package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestOpenShiftLogsInWithTheConfiguredMethod(t *testing.T) {
	env := map[string]string{
		"kubernetes_name":            "openshift.example",
		"openshift_certificate_file": "ca.pem",
	}
	step, _, runner := testStep(t, env)
	runner.On("oc", "status").Returns("In project app on server https://other\n")

	if err := step.openshiftAuthenticate(false); err != nil {
		t.Fatal(err)
	}

	if want := "oc login https://openshift.example --certificate-authority=ca.pem"; runner.Lines()[1] != want {
		t.Fatalf("ran %q", runner.Lines())
	}

	step, _, runner = testStep(t, env)
	runner.On("oc", "status").Returns("In project app on server https://openshift.example\n")

	if err := step.openshiftAuthenticate(false); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("logged in: %v, %q", err, runner.Lines())
	}

	step, _, runner = testStep(
		t,
		map[string]string{"openshift_url": "https://api.example", "openshift_token": "t"},
	)
	step.streams.Stdin = strings.NewReader("\n")

	if err := step.openshiftAuthenticate(
		true,
	); err != nil ||
		runner.Lines()[0] != "oc login https://api.example --token=t" {
		t.Fatalf("token: %v, %q", err, runner.Lines())
	}
}

func TestDOPrepareInitializesCIAccess(t *testing.T) {
	env := map[string]string{
		"taito_mode":                        "ci",
		"DO_API_KEY":                        "key",
		"taito_command_requires_kubernetes": "true",
		"kubernetes_name":                   "kube",
	}
	step, _, runner := testStep(t, env)

	if err := step.doPrepare(); err != nil {
		t.Fatal(err)
	}

	want := []string{"doctl auth init", "doctl kubernetes cluster kubeconfig save kube"}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q", runner.Lines())
	}

	// The token reaches doctl in its environment, not in the arguments.
	if !slices.Equal(runner.Calls[0].Secrets, []string{"DIGITALOCEAN_ACCESS_TOKEN=key"}) ||
		slices.Contains(runner.Calls[0].Arguments, "key") {
		t.Fatalf(
			"token passed as %q, arguments %q",
			runner.Calls[0].Secrets,
			runner.Calls[0].Arguments,
		)
	}

	delete(env, "DO_API_KEY")
	step, output, _ := testStep(t, env)

	var status ExitStatus

	if err := step.doPrepare(); !errors.As(err, &status) ||
		!strings.Contains(output.String(), "DO_API_KEY environment variable not set") {
		t.Fatalf("without a key: %v, %q", err, output.String())
	}
}

func TestDOZonePrepareExportsTheCredentials(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	for _, name := range []string{"DO_API_KEY", "taito_provider_do_token", "taito_provider_spaces_access_id", "taito_provider_spaces_secret_key"} {
		t.Setenv(name, "")
	}

	config := filepath.Join(home, ".config", "doctl")

	if err := os.MkdirAll(config, 0o700); err != nil {
		t.Fatal(err)
	}

	for name, value := range map[string]string{"config.yaml": "access-token: dop_v1_abc\ncontext: default\n", "spaces_access_id": "id\n", "spaces_secret_key": "secret\n"} {
		if err := os.WriteFile(filepath.Join(config, name), []byte(value), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	step, output, _ := testStep(t, map[string]string{"taito_command": "zone-apply"})

	if err := step.doZonePrepare(); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("DO_API_KEY") != "dop_v1_abc" ||
		os.Getenv("taito_provider_spaces_secret_key") != "secret" ||
		!strings.Contains(output.String(), "Already authenticated.") {
		t.Fatalf(
			"token %q, secret %q, output %q",
			os.Getenv("DO_API_KEY"),
			os.Getenv("taito_provider_spaces_secret_key"),
			output.String(),
		)
	}
}

func TestDOAuthenticateAsksForSpacesKeys(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	step, _, runner := testStep(t, map[string]string{})
	step.streams.Stdin = strings.NewReader("access\nsecret\n")

	if err := step.doAuthenticate(false); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("auth: %v, %q", err, runner.Lines())
	}

	data, err := os.ReadFile(filepath.Join(home, ".config", "doctl", "spaces_secret_key"))

	if err != nil || string(data) != "secret\n" {
		t.Fatalf("secret key %q, %v", data, err)
	}
}

func TestUpCloudAuthenticateWritesTheKubeconfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("UPCLOUD_TOKEN", "")

	original := publicIP
	publicIP = func(nativeStep) string { return "192.0.2.1" }

	t.Cleanup(func() { publicIP = original })

	env := map[string]string{
		"taito_command":   "auth",
		"kubernetes_name": "kube",
		"kubernetes_id":   "uuid",
	}
	step, output, runner := testStep(t, env)
	step.streams.Stdin = strings.NewReader("token\n")

	if err := step.upcloudAuthenticate("reset"); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("UPCLOUD_TOKEN") != "token" ||
		!strings.Contains(output.String(), "IP address 192.0.2.1.") ||
		!slices.Equal(
			runner.Lines(),
			[]string{
				"upctl kubernetes config uuid --write " + filepath.Join(home, ".kube", "config"),
			},
		) {
		t.Fatalf(
			"token %q, ran %q, output %q",
			os.Getenv("UPCLOUD_TOKEN"),
			runner.Lines(),
			output.String(),
		)
	}

	t.Setenv("UPCLOUD_TOKEN", "")

	env["taito_command"] = "status"
	step, output, runner = testStep(t, env)

	if err := step.upcloudAuthenticate(
		"",
	); err != nil || len(runner.Calls) != 0 ||
		output.Len() != 0 {
		t.Fatalf("without a token: %v, %q, %q", err, runner.Lines(), output.String())
	}
}

func TestUpCloudZoneCiliumGatewayKeepsTheChartVersion(t *testing.T) {
	t.Chdir(t.TempDir())
	step, _, runner := testStep(t, map[string]string{"kubernetes_name": "kube"})
	runner.On("/bin/bash").Returns("")
	runner.On("helm", "get", "values").Returns("cluster:\n  name: kube\n")
	runner.On("helm", "list").Returns(`[{"name": "cilium", "chart": "cilium-1.16.4"}]`)

	if err := step.upcloudZoneCiliumGateway(); err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()

	if !slices.Contains(
		lines,
		"helm upgrade cilium cilium/cilium --version 1.16.4 --namespace kube-system --reset-then-reuse-values --set gatewayAPI.enabled=true",
	) ||
		lines[len(lines)-1] != "kubectl -n kube-system rollout restart ds/cilium" {
		t.Fatalf("ran %q", lines)
	}

	if data, err := os.ReadFile(
		"cilium_values_backup.yaml.tmp",
	); err != nil ||
		!strings.Contains(string(data), "name: kube") {
		t.Fatalf("backup %q, %v", data, err)
	}
}

func TestUpCloudZoneKubeconfigMovesTheTerraformOutput(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Chdir(t.TempDir())

	if err := os.MkdirAll("terraform", 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		"terraform/kubeconfig.yaml",
		[]byte("apiVersion: v1\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	step, _, runner := testStep(t, map[string]string{"kubernetes_name": "kube"})
	runner.On("/bin/bash").Returns("")

	if err := step.upcloudZoneKubeconfig(); err != nil {
		t.Fatal(err)
	}

	if fileExists("terraform/kubeconfig.yaml") ||
		!fileExists(filepath.Join(home, ".kube", "config")) {
		t.Fatal("kubeconfig was not moved")
	}
}
