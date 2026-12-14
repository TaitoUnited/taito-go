package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The steps of the upcloud and upcloud-zone plugins.

// publicIP returns the public IP address of this machine, or "" when it
// cannot be found out.
var publicIP = func(step nativeStep) string {
	request, err := http.NewRequestWithContext(
		step.ctx,
		http.MethodGet,
		"https://ifconfig.me",
		http.NoBody,
	)

	if err != nil {
		return ""
	}

	request.Header.Set("User-Agent", "curl")
	response, err := httpClient.Do(request)

	if err != nil {
		return ""
	}

	defer response.Body.Close()

	body, _ := io.ReadAll(io.LimitReader(response.Body, 100))

	return strings.TrimSpace(string(body))
}

// upcloudAuth authenticates for taito auth [--cluster|--reset].
func (step nativeStep) upcloudAuth() error {
	return step.upcloudAuthenticate(strings.TrimPrefix(step.first(), "--"))
}

// upcloudAuthenticate asks for an API token for Terraform and
// authentication, and fetches the cluster credentials with it when kind is
// "", "cluster" or "reset".
func (step nativeStep) upcloudAuthenticate(kind string) error {
	if step.getenv("taito_command") == "auth" ||
		step.chainHasPlugin("terraform", "terraform-zone") {
		step.println(
			"If you plan to execute Terraform or reauthenticate to Kubernetes, enter your UpCloud API token.",
			"Otherwise leave it empty. You can retrieve a new API token from UpCloud web console.",
			"Prefer a short lived API token limited to your current IP address "+publicIP(
				step,
			)+".",
			"",
			"UpCloud API token:",
		)

		if err := exportTool("UPCLOUD_TOKEN", step.readHiddenLine()); err != nil {
			return err
		}
	}

	if step.getenv("upcloud_kubernetes_enabled") == "false" ||
		step.getenv("kubernetes_name") == "" ||
		kind != "" && kind != "cluster" && kind != "reset" ||
		os.Getenv("UPCLOUD_TOKEN") == "" { // see exportTool
		return nil
	}

	config, err := step.kubeconfigPath()

	if err != nil {
		return err
	}

	args := []string{"kubernetes", "config"}

	if id := step.getenv("kubernetes_id"); id != "" {
		args = append(args, id)
	}

	command := process.New("", "upctl").With(append(args, "--write", config)...)
	step.warnKubeAuth(step.run(command))

	return nil
}

func (step nativeStep) upcloudPrepare() error {
	step.title()
	return step.upcloudAuthenticate("")
}

// upcloudZoneKubeconfig installs the kubeconfig that Terraform wrote.
func (step nativeStep) upcloudZoneKubeconfig() error {
	const written = "terraform/kubeconfig.yaml"

	if step.getenv("kubernetes_name") == "" || !fileExists(written) ||
		!step.confirmed("Move "+written+" to ~/.kube/config", defaultYes) {
		return nil
	}

	config, err := step.kubeconfigPath()

	if err != nil {
		return err
	}

	return moveFile(written, config, 0o600)
}

const gatewayAPICRDs = "https://raw.githubusercontent.com/kubernetes-sigs/gateway-api/v1.2.0/config/crd/standard/gateway.networking.k8s.io_"

func (step nativeStep) upcloudZoneGatewayCRDs() error {
	cluster := step.getenv("kubernetes_name")

	if cluster == "" || !step.confirmed("Install Cilium Gateway API CRDs on "+cluster, defaultYes) {
		return nil
	}

	for _, kind := range []string{"gatewayclasses", "gateways", "httproutes", "referencegrants", "grpcroutes"} {
		if err := step.kubectl("apply", "-f", gatewayAPICRDs+kind+".yaml"); err != nil {
			return err
		}
	}

	return nil
}

// upcloudZoneCiliumGateway enables the Gateway API of the installed Cilium
// chart version and restarts Cilium.
func (step nativeStep) upcloudZoneCiliumGateway() error {
	cluster := step.getenv("kubernetes_name")

	if cluster == "" || !step.confirmed("Enable Cilium Gateway API on "+cluster, defaultYes) {
		return nil
	}

	const backup = "cilium_values_backup.yaml.tmp"

	step.println("", "Backing up old values to "+backup)
	values, err := step.toolOutput("helm", "get", "values", "cilium", "-n", "kube-system")

	if err != nil {
		return err
	}

	if err := os.WriteFile(backup, []byte(values), 0o600); err != nil {
		return err
	}

	step.println("", "Getting cilium helm charts from registry")

	if err := step.tool("helm", "repo", "add", "cilium", "https://helm.cilium.io"); err != nil {
		return err
	}

	if err := step.tool("helm", "repo", "update"); err != nil {
		return err
	}

	releases, err := step.toolOutput(
		"helm",
		"list",
		"-n",
		"kube-system",
		"--filter",
		"^cilium$",
		"-o",
		"json",
	)

	if err != nil {
		return err
	}

	var installed []struct{ Chart string }

	if err := json.Unmarshal([]byte(releases), &installed); err != nil {
		return fmt.Errorf("read the cilium helm release: %w", err)
	}

	if len(installed) == 0 {
		return errors.New("cilium is not installed in kube-system")
	}

	version := strings.TrimPrefix(installed[0].Chart, "cilium-")
	step.println("", "Determined currently installed cilium helm chart version: "+version, "",
		"Setting gatewayAPI.enabled=true for already installed cilium helm chart version "+version)
	err = step.tool(
		"helm",
		"upgrade",
		"cilium",
		"cilium/cilium",
		"--version",
		version,
		"--namespace",
		"kube-system",
		"--reset-then-reuse-values",
		"--set",
		"gatewayAPI.enabled=true",
	)

	if err != nil {
		return err
	}

	step.println("", "Restarting cilium")

	if err := step.kubectl(
		"-n", "kube-system", "rollout", "restart", "deployment/cilium-operator",
	); err != nil {
		return err
	}

	return step.kubectl("-n", "kube-system", "rollout", "restart", "ds/cilium")
}
