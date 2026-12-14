package bridge

import (
	"cmp"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

const notReadyPods = `{{ range  $item := .items }}{{ range .status.conditions }}{{ if (or (and (eq .type "PodScheduled") (eq .status "False")) (and (eq .type "Ready") (eq .status "False") (ne (or .reason "") "PodCompleted"))) }}{{ $item.metadata.name}} {{ end }}{{ end }}{{ end }}`

var noneColumn = regexp.MustCompile(`\s*<none>\s*`)

var noAddress = regexp.MustCompile(`<none>.*<none>`)

// zoneDrainPool cordons and drains the nodes of a GKE node pool.
func (step nativeStep) zoneDrainPool() error {
	if err := step.require("taito_provider"); err != nil {
		return err
	}

	if provider := step.getenv("taito_provider"); provider != "gcp" {
		step.println("Provider " + provider + " not supported")
		return ExitStatus(1)
	}

	pool := step.first()

	if step.confirmed("Make pool "+pool+" unschedulable?", defaultYes) {
		if err := step.forEachPoolNode(pool, "cordon"); err != nil {
			return err
		}
	}

	if step.confirmed("Drain pool "+pool+"?", defaultYes) {
		// --delete-emptydir-data replaced --delete-local-data in kubectl 1.20.
		if err := step.forEachPoolNode(
			pool, "drain", "--force", "--ignore-daemonsets", "--delete-emptydir-data",
			"--grace-period=10",
		); err != nil {
			return err
		}
	}

	return nil
}

// forEachPoolNode runs kubectl with args and the name of each node of a
// node pool.
func (step nativeStep) forEachPoolNode(pool string, args ...string) error {
	output, err := step.kubectlOutput(
		"get",
		"nodes",
		"-l",
		"cloud.google.com/gke-nodepool="+pool,
		"-o=name",
	)

	if err != nil {
		return err
	}

	for _, node := range strings.Fields(output) {
		if err := step.kubectl(append(slices.Clone(args), node)...); err != nil {
			return err
		}
	}

	return nil
}

// ensureNamespace creates namespace unless it exists. With restrictToken,
// its default service account does not mount its token.
func (step nativeStep) ensureNamespace(namespace string, restrictToken bool) error {
	get := process.New("", "kubectl", "get", "namespace", namespace)
	get.Inherited = step.variables()

	// Only a missing namespace is created; other errors, such as expired
	// credentials, are reported.
	if _, err := step.runner.Output(step.ctx, get, nil); err == nil {
		return nil
	} else if !process.StderrContains(err, "NotFound", "not found") {
		return fmt.Errorf("check namespace %s: %w", namespace, err)
	}

	if !restrictToken {
		return step.kubectl("create", "namespace", namespace)
	}

	if _, err := step.output(
		process.New("", "kubectl", "create", "namespace", namespace),
		step.stderr(),
	); err != nil {
		return err
	}

	step.println("Namespace " + namespace + " created")
	_, err := step.output(process.New("", "kubectl", "patch", "serviceaccount", "default",
		"-p", "automountServiceAccountToken: false", "--namespace", namespace), step.stderr())

	return err
}

func (step nativeStep) zoneCreateCommonNamespace() error {
	if !step.confirmed("Create common namespace", defaultYes) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	return step.ensureNamespace("common", false)
}

// zoneCreateDummyCertificate stores a self-signed default certificate for the
// Gateway, so that it can serve TLS before real certificates exist.
func (step nativeStep) zoneCreateDummyCertificate() error {
	if !step.confirmed("Create dummy default SSL certificate for Gateway", defaultYes) {
		return nil
	}

	const key, certificate = "dummy.key.tmp", "dummy.crt.tmp"

	defer func() {
		_ = os.Remove(key)
		_ = os.Remove(certificate)
	}()

	err := step.run(
		process.New("", "openssl", "req", "-x509", "-nodes", "-days", "365", "-newkey", "rsa:2048",
			"-keyout", key, "-out", certificate, "-subj", "/CN=default.invalid"),
	)

	if err != nil {
		return err
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	if err := step.ensureNamespace("gateway-infra", false); err != nil {
		return err
	}

	return step.kubectl("create", "secret", "tls", "default-dummy-tls",
		"--cert="+certificate, "--key="+key, "-n", "gateway-infra")
}

// zoneCreateRegistrySecret stores the credentials that pull images from the
// container registry in the common namespace.
func (step nativeStep) zoneCreateRegistrySecret() error {
	host := step.getenv("taito_container_registry_host")

	if host == "" ||
		!step.confirmed(
			"Create common container-registry-dockerconfigjson secret for pulling images from registry",
			defaultYes,
		) {
		return nil
	}

	step.println("Give username (e.g _json_key):")
	username := step.readLine()
	step.println("Save password or json key to a file and give filename:")
	file := step.readLine()
	password, err := os.ReadFile(file)

	if err != nil {
		return err
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	// The password goes in a file rather than on the command line, where
	// other users could see it.
	config, err := dockerConfigJSON(host, username, strings.TrimRight(string(password), "\n"))

	if err != nil {
		return err
	}

	directory, err := os.MkdirTemp("", "taito-registry-")

	if err != nil {
		return err
	}

	defer os.RemoveAll(directory)

	configFile := filepath.Join(directory, ".dockerconfigjson")

	if err := os.WriteFile(configFile, config, 0o600); err != nil {
		return err
	}

	err = step.kubectl(
		"create",
		"secret",
		"generic",
		"container-registry-dockerconfigjson",
		"--namespace",
		"common",
		"--type=kubernetes.io/dockerconfigjson",
		"--from-file=.dockerconfigjson="+configFile,
	)

	if err != nil {
		return err
	}

	if err := os.Remove(file); err != nil {
		return err
	}

	step.println("Secret saved and file " + file + " deleted")

	return nil
}

func (step nativeStep) zoneLabelSystemNamespace() error {
	if !step.confirmed("Add labels for kube-system namespace", defaultYes) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	return step.kubectl("label", "namespace", "kube-system", "networking/namespace=kube-system")
}

// loadBalancerAddresses lists the Gateway addresses, or the load balancer
// addresses of services when there are no Gateways.
func (step nativeStep) loadBalancerAddresses() string {
	gateways, _ := step.kubectlOutput(
		"get",
		"gateway",
		"-A",
		"-o",
		`jsonpath={range .items[*]}{.status.addresses[0].value}{"\n"}{end}`,
	)

	if addresses := strings.TrimRight(gateways, "\n"); addresses != "" {
		return addresses
	}

	services, _ := step.kubectlOutput(
		"get",
		"services",
		"-o=custom-columns=LOAD_BALANCER_IP:.status.loadBalancer.ingress[0].ip,LOAD_BALANCER_AP:.status.loadBalancer.ingress[0].hostname",
		"--no-headers",
		"--all-namespaces",
	)

	var addresses []string

	for line := range strings.Lines(services) {
		line = strings.TrimRight(line, "\n")

		if noAddress.MatchString(line) {
			continue
		}

		addresses = append(addresses, noneColumn.ReplaceAllString(line, ""))
	}

	return strings.TrimRight(strings.Join(addresses, "\n"), "\n")
}

func (step nativeStep) printDNSInstructions(addresses string) {
	step.println(addresses, "",
		"Your gateway or load balancer addresses are presented above. You should configure",
		"DNS for them, and also set 'taito_default_domain' in taito-config.sh,",
		"if you have not done so already. Example DNS entry:", "")
	domain := cmp.Or(step.getenv("taito_default_domain"), "mydomain.com")

	if len(addresses) >= 20 {
		step.println("  CNAME  *." + domain + "  ->  " + addresses)
	} else {
		step.println("      A  *." + domain + "  ->  " + addresses)
	}
}

// zoneConfigureDNS shows the addresses that DNS should point to.
func (step nativeStep) zoneConfigureDNS() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	if !step.confirmed("Configure DNS for Kubernetes", defaultYes) {
		return nil
	}

	step.printTitle("GATEWAY OR LOAD BALANCER ADDRESSES")

	if addresses := step.loadBalancerAddresses(); addresses != "" {
		step.printDNSInstructions(addresses)
		step.println("", "Press enter once you have configured DNS.")
	} else {
		step.println(
			"Your Kubernetes cluster does not seem to contain any Gateway or load balancer",
			"IP addresses. If you already installed the ingress controller a moment ago,",
			"wait for a couple of minutes and then run '"+commandName()+" zone status' to see if",
			"your Kubernetes cluster has received a load balancer IP. Then configure",
			"DNS for the load balancer IP according to instructions given by",
			"'"+commandName()+" zone status' )",
			"",
			"Press enter to continue",
		)
	}

	step.readLine()

	return nil
}

// zoneKubeStatus describes the cluster, its workloads and its addresses.
// Metrics are optional, so a cluster without a metrics server still reports
// the rest.
func (step nativeStep) zoneKubeStatus() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	for _, section := range []struct {
		title    string
		args     []string
		optional bool
	}{
		{"Cluster", []string{"get", "componentstatus"}, false},
		{"Nodes", []string{"describe", "nodes"}, false},
		{"Top nodes", []string{"top", "nodes"}, true},
		{"Ingresses", []string{"get", "ingress", "--all-namespaces"}, false},
		{"Services", []string{"get", "services", "--all-namespaces"}, false},
		{"Pods", []string{"get", "pods", "--all-namespaces"}, false},
	} {
		step.printTitle(section.title)

		if section.optional {
			output, _ := step.kubectlOutput(section.args...)
			step.printf("%s", output)

			continue
		}

		if err := step.kubectl(section.args...); err != nil {
			return err
		}
	}

	step.printTitle("Pods not ready")
	pods, err := step.kubectlOutput(
		"get",
		"pods",
		"--all-namespaces",
		"-o",
		"go-template="+notReadyPods,
	)

	if err != nil {
		return err
	}

	step.printf("%s", strings.ReplaceAll(pods, " ", "\n"))
	step.printTitle("Top pods")
	top, _ := step.kubectlOutput("top", "pods", "--all-namespaces")
	step.printf("%s", top)

	step.printTitle("Gateway or load balancer IP addresses")

	if addresses := step.loadBalancerAddresses(); addresses != "" {
		step.printDNSInstructions(addresses)
	} else {
		step.println("WARNING: Your Kubernetes cluster does not seem to contain any Gateway",
			"or load balancer IP addresses.", "")
	}

	return nil
}

// dockerConfigJSON is the .dockerconfigjson of a kubernetes.io/dockerconfigjson
// secret with the credentials of a registry.
func dockerConfigJSON(host, username, password string) ([]byte, error) {
	type credentials struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Auth     string `json:"auth"`
	}

	auth := base64.StdEncoding.EncodeToString([]byte(username + ":" + password))
	//nolint:gosec // The secret is meant to hold the registry password.
	return json.Marshal(map[string]map[string]credentials{
		"auths": {host: {Username: username, Password: password, Auth: auth}},
	})
}

// The hooks of kubectl-zone.

func kubeProxyEnabled(step nativeStep) bool {
	return step.getenv("kubernetes_db_proxy_enabled") == "true"
}

func kubeSettingsReset(step nativeStep) bool {
	return commandIs(step, "auth") && (step.hasArg("--reset") || step.hasArg("reset"))
}

// resetKubeSettings removes the context, cluster and user of the cluster
// from the kubeconfig, so that authentication sets them up again. It leaves
// the rest of the kubeconfig alone: in the tools container too, ~/.kube is
// that of the host, with the contexts of unrelated clusters.
func (step nativeStep) resetKubeSettings() error {
	step.title()

	if err := step.require("kubernetes_cluster"); err != nil {
		return err
	}

	context, _ := kubeContextOf(step.getenv)
	cluster := step.getenv("kubernetes_cluster")

	for _, entry := range [][2]string{{"delete-context", context}, {"delete-cluster", cluster}, {"delete-user", step.kubeUser()}} {
		// An entry that does not exist is already reset.
		_, err := step.output(process.New("", "kubectl", "config", entry[0], entry[1]), io.Discard)

		if process.IsInterrupted(step.ctx, err) {
			return err
		}
	}

	step.println("Removed the Kubernetes settings of " + cluster + " from the kubeconfig")

	return nil
}

// startZoneProxies runs the rest of the command while the database proxy
// of the command, and on zone apply the proxies of every zone database,
// forward the databases.
func (step nativeStep) startZoneProxies() error {
	var proxies []process.Command

	add := func(target string, settings func(name string) string) {
		if command, ok := step.zoneDatabaseForward(
			target,
			settings("instance"),
			settings("port"),
			settings("real_port"),
		); ok {
			proxies = append(proxies, command)
		}
	}

	if kubeProxyApplies(step) {
		step.title()
		step.println("Starting db proxy")

		if err := step.useKubeContext(); err != nil {
			return err
		}

		add(
			cmp.Or(step.getenv("taito_target"), "database"),
			func(name string) string { return step.getenv("database_" + name) },
		)
	}

	if commandIs(step, "zone-apply") {
		step.title()
		step.println(
			"Starting database proxies",
			"NOTE: You can ignore errors if infrastructure does not yet exist.",
		)

		if err := step.useKubeContext(); err != nil {
			return err
		}

		for _, database := range strings.Fields(step.getenv("taito_databases")) {
			add(database, func(name string) string { return step.databaseSetting(database, name) })
		}
	}

	if len(proxies) == 0 {
		return nil
	}

	return step.aroundProxies(kubeForwardReady, proxies...)
}
