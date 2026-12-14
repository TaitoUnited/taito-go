package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestZoneRegistrySecretReadsTheKeyFileAndDeletesIt(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.WriteFile("key.json", []byte("secret-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	step, output, runner := testStep(t, map[string]string{
		"taito_container_registry_host": "europe-docker.pkg.dev",
		"kubernetes_cluster":            "kube",
		"taito_zone":                    "acme",
	})
	step.streams.Stdin = strings.NewReader("_json_key\nkey.json\n")

	if err := step.zoneCreateRegistrySecret(); err != nil {
		t.Fatal(err)
	}

	want := "kubectl create secret generic container-registry-dockerconfigjson --namespace common --type=kubernetes.io/dockerconfigjson"
	index := slices.IndexFunc(
		runner.Lines(),
		func(line string) bool { return strings.HasPrefix(line, want) },
	)

	if index < 0 || strings.Contains(runner.Text(), "secret-key") ||
		!strings.HasSuffix(
			runner.Calls[index].Arguments[len(runner.Calls[index].Arguments)-1],
			"/.dockerconfigjson",
		) {
		t.Fatalf("ran %q", runner.Lines())
	}

	if fileExists("key.json") ||
		!strings.Contains(output.String(), "Secret saved and file key.json deleted") {
		t.Fatalf("output %q", output.String())
	}
}

func TestDockerConfigJSONHoldsTheCredentials(t *testing.T) {
	data, err := dockerConfigJSON("registry.example", "user", "pass")

	if err != nil {
		t.Fatal(err)
	}

	want := `{"auths":{"registry.example":{"username":"user","password":"pass","auth":"dXNlcjpwYXNz"}}}`

	if string(data) != want {
		t.Fatalf("config = %s", data)
	}
}

func TestZoneLoadBalancerAddressesFallBackToServices(t *testing.T) {
	step, _, runner := testStep(t, nil)
	runner.On("kubectl", "get", "gateway").Returns("")
	runner.On("kubectl", "get", "services").
		Returns("<none>   <none>\n203.0.113.7   <none>\n<none>   lb.example.com\n")

	if got := step.loadBalancerAddresses(); got != "203.0.113.7\nlb.example.com" {
		t.Fatalf("addresses = %q", got)
	}

	step, _, runner = testStep(t, nil)
	runner.On("kubectl", "get", "gateway").Returns("198.51.100.1\n")

	if got := step.loadBalancerAddresses(); got != "198.51.100.1" {
		t.Fatalf("gateway addresses = %q", got)
	}
}

func TestZoneTerraformOutputJoinsLists(t *testing.T) {
	step, _, runner := testStep(t, nil)
	runner.On("terraform", "output", "-json", "hosts").Returns(`["a", "b"]`)
	runner.On("terraform", "output", "-json", "ip").Returns(`"192.0.2.1"`)
	runner.On("terraform", "output", "-json", "missing").Fails(1, "")

	if step.terraformOutput("hosts") != "a b" || step.terraformOutput("ip") != "192.0.2.1" ||
		step.terraformOutput("missing") != "" {
		t.Fatal("unexpected outputs")
	}

	if runner.Calls[0].Directory != "terraform" {
		t.Fatalf("directory = %q", runner.Calls[0].Directory)
	}
}

func TestZoneConsoleURLSelectsTheGoogleAccount(t *testing.T) {
	step, _, _ := testStep(
		t,
		map[string]string{"taito_zone": "acme", "taito_google_authuser": "me@acme.example"},
	)

	got := step.consoleURL("monitoring/uptime")

	if got != "https://console.cloud.google.com/monitoring/uptime?authuser=me%40acme.example&project=acme" {
		t.Fatalf("url = %q", got)
	}
}

func TestZoneBuildWorkerPoolUsesTheZoneNetwork(t *testing.T) {
	step, _, runner := testStep(t, map[string]string{"taito_zone": "acme"})
	runner.On("terraform", "output", "-json", "network_id").
		Returns(`"projects/acme/global/networks/n"`)

	if err := step.zoneCreateBuildWorkerPool(); err != nil {
		t.Fatal(err)
	}

	want := "gcloud --project acme beta builds worker-pools create acme --peered-network=projects/acme/global/networks/n --region=us-central1"

	if lines := runner.Lines(); lines[len(lines)-1] != want {
		t.Fatalf("ran %q", lines)
	}
}

func ansibleZone(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())

	if err := os.MkdirAll(filepath.Join(zonePlaybooks, "group_vars"), 0o755); err != nil {
		t.Fatal(err)
	}

	inventory := "[web]\nweb-2\nweb-1\n[db]\ndb-1\nweb-1\n"

	for name, content := range map[string]string{"production": inventory, "site.yml": "", "staging": ""} {
		if err := os.WriteFile(
			filepath.Join(zonePlaybooks, name),
			[]byte(content),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func TestZoneAnsibleRunsThePlaybookWithTheSelectedInventoryAndKey(t *testing.T) {
	ansibleZone(t)
	home := t.TempDir()

	if err := os.MkdirAll(filepath.Join(home, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(home, ".ssh", "config.taito"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	step, output, runner := testStep(t, map[string]string{
		"taito_host_uname": "Linux",
		"HOME":             home,
		"SSH_AUTH_SOCK":    "/agent",
		"ansible_options":  "-v",
	})
	runner.On("/bin/bash", "-c", `taito::confirm "$@"`, "--", "Log in with password", "no").
		Fails(130, "")

	step.streams.Stdin = strings.NewReader("production\nweb\n\n")

	if err := step.zoneApplyAnsible(); err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()
	want := []string{
		"ssh-add " + filepath.Join(home, ".ssh", "id_ed25519"),
		"ansible-playbook -v -i production --limit web --ask-vault-pass site.yml",
	}

	if !slices.Equal(lines[len(lines)-2:], want) {
		t.Fatalf("ran %q", lines)
	}

	playbook := runner.Calls[len(runner.Calls)-1]

	if playbook.Directory != zonePlaybooks ||
		!slices.ContainsFunc(playbook.Environment, func(entry string) bool {
			return strings.HasPrefix(entry, "ANSIBLE_CONFIG=") &&
				strings.HasSuffix(entry, "taito-ansible.cfg")
		}) {
		t.Fatalf("playbook = %+v", playbook)
	}

	if fileExists(filepath.Join(zonePlaybooks, "taito-ansible.cfg")) {
		t.Fatal("the generated Ansible configuration was kept")
	}

	if !strings.Contains(output.String(), "Inventories:\nproduction\nstaging\n") ||
		!strings.Contains(output.String(), "web db\ndb-1\nweb-1\nweb-2\n") {
		t.Fatalf("output %q", output.String())
	}
}

func TestZoneAnsibleAsksForThePasswordUser(t *testing.T) {
	ansibleZone(t)
	step, _, runner := testStep(
		t,
		map[string]string{
			"taito_host_uname": "Linux",
			"HOME":             t.TempDir(),
			"SSH_AUTH_SOCK":    "/agent",
		},
	)
	step.streams.Stdin = strings.NewReader("\n\ndeploy\n")

	if err := step.zoneApplyAnsible(); err != nil {
		t.Fatal(err)
	}

	if lines := runner.Lines(); lines[len(lines)-1] != "ansible-playbook --ask-pass -u deploy --ask-vault-pass site.yml" ||
		slices.ContainsFunc(lines, func(line string) bool { return strings.HasPrefix(line, "ssh-add") }) {
		t.Fatalf("ran %q", lines)
	}
}

func TestKubeZoneHooks(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	for _, name := range []string{"config", ".keep"} {
		if err := os.MkdirAll(filepath.Join(home, ".kube", name), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	env := map[string]string{
		"taito_command":      "auth",
		"kubernetes_cluster": "kube",
		"taito_zone":         "acme",
	}
	step, out, runner := testStep(t, env, "--reset")

	if !kubeSettingsReset(step) {
		t.Fatal("auth --reset does not reset")
	}

	// Only the entries of the cluster go; the rest of ~/.kube is the host's.
	runner.On("kubectl", "config", "delete-user").Fails(1, "not found")

	want := []string{
		"kubectl config delete-context acme",
		"kubectl config delete-cluster kube",
		"kubectl config delete-user kube",
	}

	if err := step.resetKubeSettings(); err != nil ||
		!fileExists(filepath.Join(home, ".kube", "config")) ||
		!strings.Contains(
			out.String(),
			"Removed the Kubernetes settings of kube from the kubeconfig",
		) ||
		!slices.Equal(runner.Lines(), want) {
		t.Fatalf("%v, %q, ran %q", err, out.String(), runner.Lines())
	}

	runner.Calls = nil

	// zone apply forwards every database with a proxy instance while the
	// rest of the command runs.
	state := fakePortForward(t)

	for name, value := range map[string]string{
		"taito_command": "zone-apply", "kubernetes_db_proxy_enabled": "true", "taito_databases": "main replica cache",
		"db_main_name": "main", "db_main_instance": "main-db", "db_main_port": "6001",
		"db_replica_name": "replica", "db_database_instance": "shared-db", "db_replica_port": "6002", "db_replica_real_port": "3306",
	} {
		env[name] = value
	}

	runner.On("kubectl", "--context", "acme", "--namespace", "db-proxy", "get", "pods").
		Returns(`{"items":[
	  {"metadata":{"name":"main-db-0"},"status":{"phase":"Running"}},
	  {"metadata":{"name":"shared-db-0"},"status":{"phase":"Running"}}]}`)
	out.Reset()

	step.state = newChainState()
	ran := false
	step.next = func([]string) error {
		ran = true
		calls, _ := os.ReadFile(filepath.Join(state, "calls"))
		want := "--context acme --namespace db-proxy port-forward main-db-0 6001:5432 --address 127.0.0.1\n" +
			"--context acme --namespace db-proxy port-forward shared-db-0 6002:3306 --address 127.0.0.1\n"

		if string(calls) != want {
			t.Errorf("proxies %q", calls)
		}

		return nil
	}

	if err := step.startZoneProxies(); !errors.Is(err, errStopChain) || !ran {
		t.Fatalf("%v, output %q", err, out.String())
	}

	if stopped, _ := filepath.Glob(filepath.Join(state, "*.stopped")); len(stopped) != 2 ||
		!strings.Contains(out.String(), "Database details not known. Skipping database proxy.") {
		t.Fatalf("stopped %q, output %q", stopped, out.String())
	}
}

func TestInstallZoneChartDebugsOnlyInDebugMode(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.MkdirAll(filepath.Join("helm", "ingress"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join("helm", "ingress", "values.yaml"),
		[]byte("password: ${db_password}\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	for debug, want := range map[string]string{
		"false": "helm upgrade --install --namespace taito-zone -f ./helm/ingress/values-tmp.yaml ingress ./helm/ingress",
		"true":  "helm upgrade --debug --install --namespace taito-zone -f ./helm/ingress/values-tmp.yaml ingress ./helm/ingress",
	} {
		step, _, runner := testStep(
			t,
			map[string]string{"taito_debug": debug, "db_password": "secret"},
		)

		if err := step.installZoneChart(
			"ingress",
		); err != nil ||
			!slices.Equal(runner.Lines(), []string{"helm dependency update ./helm/ingress", want}) {
			t.Fatalf("debug %s: %v, ran %q", debug, err, runner.Lines())
		}
	}
}
