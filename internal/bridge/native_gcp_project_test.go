package bridge

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/database"
)

// gcpStep is a step of the gcp plugin in a project without a kubeconfig.
func gcpStep(t *testing.T, env map[string]string, args ...string) (nativeStep, *strings.Builder) {
	t.Helper()

	values := map[string]string{
		"taito_plugin_path": "/plugins/gcp", "taito_provider": "gcp", "taito_zone": "acme-zone",
		"taito_provider_region": "europe-north1", "taito_provider_zone": "europe-north1-a",
		"taito_target_env": "dev", "KUBECONFIG": filepath.Join(t.TempDir(), "config"),
	}

	maps.Copy(values, env)

	step, _, _ := testStep(t, values, args...)
	state := newChainState()
	step.state = state
	// Like in a chain, the values passed on by earlier steps win.
	step.getenv = func(name string) string {
		if value, ok := state.lookup(name); ok {
			return value
		}

		return values[name]
	}

	var output strings.Builder

	step.streams.Stdout, step.streams.Stderr, step.streams.Stdin = &output, &output, strings.NewReader(
		"\n",
	)

	return step, &output
}

func TestGCPPrepareAppliesOnceAndNotToCloudRunKill(t *testing.T) {
	prepare, _ := builtinSteps.Lookup("status", "go:/gcp/cloud.prepare")

	for _, test := range []struct {
		env  map[string]string
		want bool
	}{
		{map[string]string{"taito_command": "status"}, true},
		{map[string]string{"taito_command": "status", "gcp_auth_already_done": "true"}, false},
		{map[string]string{"taito_command": "kill", "taito_commands_only_chain": gcpRunKill}, false},
		{map[string]string{"taito_command": "kill", "taito_commands_only_chain": "go:/kubectl/pods.kill"}, true},
		// Another kill handler that applies may need Google Cloud.
		{map[string]string{"taito_command": "kill", "taito_target": "server", "taito_containers": "server",
			"taito_commands_only_chain": gcpRunKill + " go:/kubectl/pods.kill"}, true},
		{map[string]string{"taito_command": "kill", "taito_commands_only_chain": gcpRunKill + " /project/extensions/db/kill-50"}, true},
		// The kubectl step skips targets that are not containers.
		{map[string]string{"taito_command": "kill", "taito_target": "client",
			"taito_commands_only_chain": gcpRunKill + " go:/kubectl/pods.kill"}, false},
	} {
		step, _ := gcpStep(t, test.env)

		if got := prepare.Applies(step); got != test.want {
			t.Errorf("%v applies = %v", test.env, got)
		}
	}
}

func TestGCPPrepareAuthenticatesInteractivelyBeforeEnvApply(t *testing.T) {
	step, output := gcpStep(t, map[string]string{
		"taito_command":                  "env-apply",
		"taito_verbose":                  "true",
		"GOOGLE_APPLICATION_CREDENTIALS": "/key.json",
	})
	runner := runnerOf(step)
	runner.On("gcloud", "config", "get-value", "account", "--quiet", "--project").
		Returns("dev@example.com\n")
	// The key is activated without a current account.
	runner.On("gcloud", "config", "get-value", "account").Returns("")

	if err := step.gcpPrepare(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"gcloud config set disable_usage_reporting True",
		"gcloud config get-value account --quiet --project acme-zone",
		"gcloud auth print-access-token --project acme-zone",
		"gcloud auth application-default print-access-token --project acme-zone",
		"gcloud auth application-default set-quota-project acme-zone",
		"gcloud config get-value account --quiet",
		"gcloud auth activate-service-account --key-file=/key.json",
	}

	if got := runner.Lines(); !slices.Equal(got, want) {
		t.Fatalf("ran %q", got)
	}

	// The title is printed once, and the done flag is not echoed.
	if done, _ := step.state.lookup("gcp_auth_already_done"); done != "true" ||
		!strings.HasPrefix(
			output.String(),
			"\ngcp\nAuthenticating\n",
		) || strings.Count(output.String(), "\ngcp\n") != 1 ||
		!strings.Contains(
			output.String(),
			"Authenticating with key /key.json\n",
		) || strings.Contains(output.String(), "gcp_auth_already_done") {
		t.Fatalf("done %q, output %q", done, output.String())
	}
}

func TestGCPPrepareSkipsOtherProviders(t *testing.T) {
	for _, mode := range []string{"local", "ci"} {
		step, output := gcpStep(t, map[string]string{
			"taito_command": "env-apply", "taito_mode": mode, "taito_provider": "aws",
			"GOOGLE_APPLICATION_CREDENTIALS": "/key.json", "kubernetes_name": "acme-cluster",
		})

		if err := step.gcpPrepare(); err != nil || len(runnerOf(step).Calls) != 0 {
			t.Fatalf("%s: %v, ran %q", mode, err, runnerOf(step).Lines())
		}

		if skipped := strings.Contains(
			output.String(),
			"Skipping authentication because taito_provider = aws",
		); skipped != (mode == "local") {
			t.Fatalf("%s: output %q", mode, output.String())
		}
	}
}

func TestGCPPrepareToleratesFailingProbes(t *testing.T) {
	step, output := gcpStep(
		t,
		map[string]string{"taito_command": "status", "GOOGLE_APPLICATION_CREDENTIALS": "/key.json"},
	)
	runner := runnerOf(step)
	runner.On("gcloud", "config", "set").Fails(1, "read-only config")
	runner.On("gcloud", "config", "get-value").Fails(1, "broken config")

	if err := step.gcpPrepare(); err != nil {
		t.Fatal(err)
	}

	// A failed account query reads as no account, so the key is activated.
	want := []string{
		"gcloud config set disable_usage_reporting True",
		"gcloud config get-value account --quiet",
		"gcloud auth activate-service-account --key-file=/key.json",
	}

	if got := runner.Lines(); !slices.Equal(got, want) ||
		!strings.Contains(output.String(), "WARNING: Disabling gcloud usage reporting failed") {
		t.Fatalf("ran %q, output %q", got, output.String())
	}

	// An interrupt still stops the command.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	step, _ = gcpStep(
		t,
		map[string]string{"taito_command": "status", "GOOGLE_APPLICATION_CREDENTIALS": "/key.json"},
	)
	step.ctx = ctx
	runnerOf(step).On("gcloud", "config", "get-value").Fails(130, "interrupted")

	if err := step.gcpPrepare(); err == nil ||
		slices.Contains(
			runnerOf(step).Lines(),
			"gcloud auth activate-service-account --key-file=/key.json",
		) {
		t.Fatalf("%v, ran %q", err, runnerOf(step).Lines())
	}
}

func TestGCPPrepareKeepsAWorkingWorkloadIdentity(t *testing.T) {
	for _, works := range []bool{true, false} {
		step, _ := gcpStep(t, map[string]string{
			"taito_command": "status", "GOOGLE_APPLICATION_CREDENTIALS": "/key.json",
			"taito_container_registry": "europe-north1-docker.pkg.dev/acme/images",
		})
		runner := runnerOf(step)
		runner.On("gcloud", "config", "get-value", "account").Returns("runner@acme.svc.id.goog\n")

		if !works {
			runner.On("gcloud", "projects", "describe").Fails(1, "permission denied")
		}

		if err := step.gcpPrepare(); err != nil {
			t.Fatal(err)
		}

		want := []string{
			"gcloud config set disable_usage_reporting True",
			"gcloud config get-value account --quiet",
			"gcloud projects describe acme-zone '--format=value(projectId)' --quiet",
		}

		if !works {
			want = append(want, "gcloud auth activate-service-account --key-file=/key.json",
				"gcloud auth configure-docker europe-north1-docker.pkg.dev --quiet")
		}

		if got := runner.Lines(); !slices.Equal(got, want) {
			t.Fatalf("works %v: ran %q", works, got)
		}
	}
}

func TestGCPPrepareActivatesTheKeyWithoutAnAccount(t *testing.T) {
	key := filepath.Join(t.TempDir(), "key.json")

	if err := os.WriteFile(key, []byte(`{"private_key":"simulated-secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	ci := map[string]string{
		"taito_command":                  "status",
		"taito_mode":                     "ci",
		"taito_verbose":                  "true",
		"GOOGLE_APPLICATION_CREDENTIALS": key,
		"taito_container_registry":       "europe-north1-docker.pkg.dev/acme/images",
		"kubernetes_name":                "acme-cluster",
	}
	step, output := gcpStep(t, ci)
	runner := runnerOf(step)
	runner.On("gcloud", "config", "get-value", "account").Returns("\n").Once()
	runner.On("gcloud", "config", "get-value", "account").
		Returns("ci@acme.iam.gserviceaccount.com\n")

	if err := step.gcpPrepare(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"gcloud config set disable_usage_reporting True",
		"gcloud config get-value account --quiet",
		"gcloud auth activate-service-account --key-file=" + key,
		"gcloud auth configure-docker europe-north1-docker.pkg.dev --quiet",
		"gcloud config get-value account --quiet",
		"gcloud container clusters get-credentials acme-cluster --project acme-zone --zone europe-north1-a",
	}

	if got := runner.Lines(); !slices.Equal(got, want) {
		t.Fatalf("ran %q", got)
	}

	if !strings.Contains(output.String(), "Authenticating with key "+key+"\n") ||
		strings.Count(output.String(), "\ngcp\n") != 1 ||
		!strings.Contains(
			output.String(),
			"Configure docker for GCP: europe-north1-docker.pkg.dev\n",
		) ||
		strings.Contains(output.String(), "simulated-secret") {
		t.Fatalf("output %q", output.String())
	}

	// Without an account after the key, the missing credentials are warned
	// about.
	step, output = gcpStep(t, ci)

	if err := step.gcpPrepare(); err != nil ||
		slices.ContainsFunc(runnerOf(step).Lines(), func(line string) bool {
			return strings.Contains(line, "get-credentials")
		}) ||
		!strings.Contains(
			output.String(),
			"WARNING: gcloud has no account, so the credentials of Kubernetes cluster acme-cluster were not fetched.",
		) {
		t.Fatalf("%v, ran %q, output %q", err, runnerOf(step).Lines(), output.String())
	}

	// Outside CI/CD the key does not fetch cluster credentials.
	ci["taito_mode"] = "local"
	step, _ = gcpStep(t, ci)

	if err := step.gcpPrepare(); err != nil || len(runnerOf(step).Calls) != 4 {
		t.Fatalf("%v, ran %q", err, runnerOf(step).Lines())
	}
}

func TestGCPPrepareKeepsAnExistingAccount(t *testing.T) {
	step, _ := gcpStep(t, map[string]string{
		"taito_command":                  "status",
		"GOOGLE_APPLICATION_CREDENTIALS": "/key.json",
		"kubernetes_name":                "acme-cluster",
	})
	runner := runnerOf(step)
	runner.On("gcloud", "config", "get-value", "account").
		Returns("ci@acme.iam.gserviceaccount.com\n")

	if err := step.gcpPrepare(); err != nil || len(runner.Calls) != 2 {
		t.Fatalf("%v, ran %q", err, runner.Lines())
	}

	// CI/CD runs without an environment use no key.
	step, _ = gcpStep(t, map[string]string{
		"taito_command":                  "status",
		"taito_mode":                     "ci",
		"taito_ci_no_env":                "true",
		"GOOGLE_APPLICATION_CREDENTIALS": "/key.json",
	})

	if err := step.gcpPrepare(); err != nil || len(runnerOf(step).Calls) != 0 {
		t.Fatalf("%v, ran %q", err, runnerOf(step).Lines())
	}
}

func TestGCPPrepareFetchesClusterCredentialsInCI(t *testing.T) {
	ci := map[string]string{
		"taito_command":       "status",
		"taito_mode":          "ci",
		"kubernetes_name":     "acme-cluster",
		"kubernetes_regional": "true",
		"kubernetes_cluster":  "gke_acme-zone_europe-north1_acme-cluster",
	}
	step, output := gcpStep(t, ci)
	runner := runnerOf(step)
	runner.On("gcloud", "config", "get-value", "account").
		Returns("ci@acme.iam.gserviceaccount.com\n")

	// A kubeconfig without the cluster's user does not count.
	if err := os.WriteFile(
		step.getenv("KUBECONFIG"),
		[]byte("users:\n- name: other\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := step.gcpPrepare(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"gcloud config get-value account --quiet",
		"gcloud container clusters get-credentials acme-cluster --project acme-zone --region europe-north1",
	}

	if got := runner.Lines(); !slices.Equal(got, want) ||
		!strings.Contains(output.String(), "Getting GCP credentials for Kubernetes access") {
		t.Fatalf("ran %q, output %q", got, output.String())
	}

	for name, value := range map[string]string{
		"GOOGLE_SQL_PROXY_CREDENTIALS": "/proxy.json", "gcp_kubernetes_enabled": "false", "taito_mode": "local", "kubernetes_name": "",
	} {
		env := map[string]string{name: value}

		for key, value := range ci {
			if key != name {
				env[key] = value
			}
		}

		step, _ = gcpStep(t, env)

		if err := step.gcpPrepare(); err != nil || len(runnerOf(step).Calls) != 0 {
			t.Errorf("%s=%s: %v, ran %q", name, value, err, runnerOf(step).Lines())
		}
	}

	step, _ = gcpStep(t, ci)

	if err := os.WriteFile(
		step.getenv("KUBECONFIG"),
		[]byte("users:\n- name: gke_acme-zone_europe-north1_acme-cluster\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if err := step.gcpPrepare(); err != nil || len(runnerOf(step).Calls) != 0 {
		t.Fatalf("with the cluster's kubeconfig: %v, ran %q", err, runnerOf(step).Lines())
	}
}

func TestGCPAuthCommandSelectsTheMode(t *testing.T) {
	step, output := gcpStep(t, map[string]string{"taito_provider": "aws"}, "--reset")

	if err := step.gcloudAuthCommand(); err != nil || len(runnerOf(step).Calls) != 0 ||
		output.String() != "Skipping authentication because taito_provider = aws\n" {
		t.Fatalf("%v, ran %q, output %q", err, runnerOf(step).Lines(), output.String())
	}

	step, _ = gcpStep(t, map[string]string{"kubernetes_name": "acme-cluster"}, "--reset")
	runner := runnerOf(step)
	runner.On("gcloud", "config", "get-value", "account").Returns("dev@example.com\n")

	if err := step.gcloudAuthCommand(); err != nil {
		t.Fatal(err)
	}

	if got := runner.Lines(); got[0] != "gcloud auth application-default revoke" ||
		got[len(got)-1] != "gcloud container clusters get-credentials acme-cluster --project acme-zone --zone europe-north1-a" {
		t.Fatalf("ran %q", got)
	}
}

func TestGCPCheckProjectsChecksTheTerraformProjects(t *testing.T) {
	check, _ := builtinSteps.Lookup("env-apply", "go:/gcp/projects.check")
	env := map[string]string{
		"taito_commands_only_chain":               "/plugins/gcp/env-apply-05 /plugins/terraform/env-apply-50",
		"taito_resource_namespace_id":             "acme-dev",
		"taito_provider_org_id":                   "123",
		"taito_uptime_provider":                   "gcp",
		"taito_uptime_provider_org_id":            "123",
		"taito_uptime_namespace_id":               "acme-uptime",
		"taito_state_bucket":                      "taito_resource_namespace_prefix_sha1sum",
		"taito_resource_namespace_prefix_sha1sum": "abc123",
	}
	step, output := gcpStep(t, env)

	if !check.Applies(step) {
		t.Fatal("the check does not apply with Terraform")
	}

	if err := step.gcpCheckProjects(); err != nil {
		t.Fatal(err)
	}

	want := []string{"gcloud projects describe acme-dev", "gcloud projects describe acme-uptime"}

	if got := runnerOf(
		step,
	).Lines(); !slices.Equal(got, want) ||
		output.String() != "Ensuring required GCP projects exist: acme-dev acme-uptime\n" {
		t.Fatalf("ran %q, output %q", got, output.String())
	}

	// With nothing to check, nothing is printed or required.
	env["taito_provider_org_id"], env["taito_uptime_provider"], env["taito_resource_namespace_id"] = "", "", ""
	step, output = gcpStep(t, env)

	if err := step.gcpCheckProjects(); err != nil || len(runnerOf(step).Calls) != 0 ||
		output.String() != "" {
		t.Fatalf(
			"without projects: %v, ran %q, output %q",
			err,
			runnerOf(step).Lines(),
			output.String(),
		)
	}

	// Configured uptime monitoring without its project id is noted.
	env["taito_uptime_provider"], env["taito_uptime_namespace_id"] = "gcp", ""
	step, output = gcpStep(t, env)

	if err := step.gcpCheckProjects(); err != nil || len(runnerOf(step).Calls) != 0 ||
		!strings.Contains(
			output.String(),
			"Skipping the uptime monitoring project check: taito_uptime_namespace_id is not set",
		) {
		t.Fatalf(
			"without the uptime project: %v, ran %q, output %q",
			err,
			runnerOf(step).Lines(),
			output.String(),
		)
	}

	// The project of the environment is required when it is checked.
	env["taito_provider_org_id"] = "123"
	step, _ = gcpStep(t, env)

	if err := step.gcpCheckProjects(); err == nil || len(runnerOf(step).Calls) != 0 {
		t.Fatalf("without the namespace: %v, ran %q", err, runnerOf(step).Lines())
	}

	env["taito_resource_namespace_id"] = "acme-dev"
	step, _ = gcpStep(t, env)
	runnerOf(step).On("gcloud").Fails(1, "denied")

	if err := step.gcpCheckProjects(); err == nil || !strings.Contains(err.Error(), `"abc123"`) {
		t.Fatalf("error = %v", err)
	}

	env["taito_commands_only_chain"] = "/plugins/gcp/env-apply-05"
	step, _ = gcpStep(t, env)

	if check.Applies(step) {
		t.Fatal("the check applies without Terraform")
	}
}

func TestGCPCleanupNoteAppliesToProductionLikeEnvironments(t *testing.T) {
	note, _ := builtinSteps.Lookup("env-destroy", "go:/gcp/cleanup.note")

	for environment, want := range map[string]bool{"prod": true, "prod-eu": true, "stag": true, "canary": true, "dev": false} {
		step, output := gcpStep(t, map[string]string{"taito_target_env": environment})

		if note.Applies(step) != want {
			t.Errorf("%s applies = %v", environment, !want)
		}

		if err := note.Run(step); err != nil || !strings.HasPrefix(output.String(), "\ngcp\n") ||
			!strings.Contains(output.String(), "Review the project's DNS records") {
			t.Fatalf("%v, output %q", err, output.String())
		}
	}
}

// The function package path was untested in Bash; this pins the commands,
// but it still needs a check against a real Google Cloud project.
func TestGCPPublishAssetsCopiesTheFunctionPackage(t *testing.T) {
	t.Chdir(t.TempDir())

	step, output := gcpStep(t, map[string]string{
		"taito_project":          "acme",
		"taito_target":           "web",
		"taito_mode":             "ci",
		"ci_exec_build":          "true",
		"taito_functions":        "web",
		"taito_functions_bucket": "acme-functions",
		"taito_functions_path":   "packages",
		// A function that is also static content is published as a function.
		"taito_static_contents":  "web",
		"taito_cdn_project_path": "acme",
	}, "abc123")

	if err := step.gcpPublishAssets(); err != nil {
		t.Fatal(err)
	}

	want := [][]string{
		{"gcloud", "storage", "cp", "./tmp/web.zip", "gs://acme-functions/packages/abc123/web.zip"},
		{
			"gcloud",
			"storage",
			"cp",
			"./tmp/web.zip",
			"gs://acme-functions/packages/abc123-untested/web.zip",
		},
	}

	if calls := runnerOf(step).Calls; len(calls) != len(want) ||
		!slices.Equal(calls[0].Arguments, want[0]) || calls[0].Directory != "" ||
		!slices.Equal(calls[1].Arguments, want[1]) || calls[1].Directory != "" {
		t.Fatalf("ran %q", runnerOf(step).Lines())
	}

	if output.String() != "Copying web assets to gs://acme-functions/packages/abc123/web.zip\n"+
		"Copying web assets to gs://acme-functions/packages/abc123-untested/web.zip\n" {
		t.Fatalf("output %q", output.String())
	}
}

func TestGCPPublishAssetsCopiesStaticContent(t *testing.T) {
	t.Chdir(t.TempDir())

	static := map[string]string{
		"taito_project": "acme", "taito_target": "web", "taito_static_contents": "web",
		"taito_static_assets_bucket": "acme-assets", "taito_static_assets_path": "assets",
	}
	step, output := gcpStep(t, static, "abc123")

	if err := step.gcpPublishAssets(); err != nil || len(runnerOf(step).Calls) != 0 ||
		!strings.Contains(
			output.String(),
			"No need for copying assets to storage bucket: taito_cdn_project_path is not set",
		) {
		t.Fatalf(
			"without a CDN path: %v, ran %q, output %q",
			err,
			runnerOf(step).Lines(),
			output.String(),
		)
	}

	static["taito_cdn_project_path"] = "acme"
	step, _ = gcpStep(t, static, "abc123")

	if err := step.gcpPublishAssets(); err != nil {
		t.Fatal(err)
	}

	if got := runnerOf(
		step,
	).Lines(); !slices.Equal(
		got,
		[]string{
			"gcloud storage cp --recursive ./tmp/web/service gs://acme-assets/assets/abc123/web",
		},
	) {
		t.Fatalf("static content: ran %q", got)
	}

	// An -untested tag is not copied again.
	static["taito_mode"], static["ci_exec_build"] = "ci", "true"
	step, _ = gcpStep(t, static, "abc123-untested")

	if err := step.gcpPublishAssets(); err != nil {
		t.Fatal(err)
	}

	if got := runnerOf(
		step,
	).Lines(); !slices.Equal(
		got,
		[]string{
			"gcloud storage cp --recursive ./tmp/web/service gs://acme-assets/assets/abc123-untested/web",
		},
	) {
		t.Fatalf("untested tag: ran %q", got)
	}
}

func TestGCPPublishAssetsExplainsSkips(t *testing.T) {
	t.Chdir(t.TempDir())

	base := map[string]string{
		"taito_project":          "acme",
		"taito_target":           "web",
		"taito_mode":             "ci",
		"ci_exec_build":          "false",
		"taito_functions":        "web",
		"taito_functions_bucket": "acme-functions",
		"taito_functions_path":   "packages",
	}
	step, output := gcpStep(t, base, "abc123")

	if err := step.gcpPublishAssets(); err != nil || len(runnerOf(step).Calls) != 0 ||
		!strings.Contains(
			output.String(),
			"Skipping asset publishing: CI/CD does not build (ci_exec_build=false)",
		) {
		t.Fatalf(
			"without a build: %v, ran %q, output %q",
			err,
			runnerOf(step).Lines(),
			output.String(),
		)
	}

	if err := os.WriteFile("taitoflag_images_exist", nil, 0o600); err != nil {
		t.Fatal(err)
	}

	base["ci_exec_build"] = "true"
	step, output = gcpStep(t, base, "abc123")

	if err := step.gcpPublishAssets(); err != nil || len(runnerOf(step).Calls) != 0 ||
		!strings.Contains(
			output.String(),
			"Skipping asset publishing: the images already exist (taitoflag_images_exist)",
		) {
		t.Fatalf(
			"with existing images: %v, ran %q, output %q",
			err,
			runnerOf(step).Lines(),
			output.String(),
		)
	}
}

func TestGCPDatabaseProxyRunsInTheForeground(t *testing.T) {
	env := map[string]string{
		"database_port":                "6000",
		"database_instance":            "acme-db",
		"database_name":                "acme",
		"GOOGLE_SQL_PROXY_CREDENTIALS": "/path with spaces.json",
		"gcp_db_proxy_opts":            "--private-ip  --quiet",
	}
	step, output := gcpStep(t, env, "46432")

	if err := step.gcpDatabaseProxy(); err != nil {
		t.Fatal(err)
	}

	call := runnerOf(step).Calls[0].Arguments
	want := []string{
		"cloud-sql-proxy", "--private-ip", "--quiet", "--address", "127.0.0.1", "--port", "46432",
		"--credentials-file", "/path with spaces.json", "acme-zone:europe-north1:acme-db",
	}

	if !slices.Equal(call, want) ||
		output.String() != "Database connection details:\n- host: 127.0.0.1\n- port: 46432\n- database: acme\n\n" {
		t.Fatalf("ran %q, output %q", call, output.String())
	}

	// Options are rejected.
	for _, args := range [][]string{{"--verbose"}, {"6000", "7000"}} {
		step, output = gcpStep(t, env, args...)

		if err := step.gcpDatabaseProxy(); !errors.Is(err, ExitStatus(2)) ||
			len(runnerOf(step).Calls) != 0 ||
			!strings.Contains(output.String(), "Usage: taito db proxy") {
			t.Fatalf(
				"%q: %v, ran %q, output %q",
				args,
				err,
				runnerOf(step).Lines(),
				output.String(),
			)
		}
	}
}

func TestGCPProxyAppliesOnlyToCloudSQL(t *testing.T) {
	proxy, _ := builtinSteps.Lookup("db-proxy", "go:/gcp/db.proxy")
	kube, _ := builtinSteps.Lookup("db-proxy", "go:/kubectl/db.proxy")

	for name, value := range map[string]string{
		"": "", "gcp_db_proxy_enabled": "false", "taito_provider": "aws", "database_instance": "",
		// The database runs in a container, or the kubectl proxy serves it.
		"taito_containers": "database", "kubernetes_db_proxy_enabled": "true",
	} {
		env := map[string]string{
			"database_instance":           "acme-db",
			"taito_target":                "database",
			"kubernetes_db_proxy_enabled": "false",
		}

		if name != "" {
			env[name] = value
		}

		step, _ := gcpStep(t, env)

		if got := proxy.Applies(step); got != (name == "") {
			t.Errorf("%s=%s: applies = %v", name, value, got)
		}

		if proxy.Applies(step) && kube.Applies(step) {
			t.Errorf("%s=%s: both proxies apply", name, value)
		}
	}
}

// fakeCloudSQLProxy puts a cloud-sql-proxy on PATH that runs until it is
// stopped, recording its arguments and the stop in directory.
func fakeCloudSQLProxy(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	script := `#!/bin/sh
echo "$*" > "$PROXY_STATE/args"
trap 'echo stopped > "$PROXY_STATE/stopped"; exit 0' TERM
echo "The proxy has started successfully and is ready for new connections!"
while :; do /bin/sleep 0.05; done
`

	if err := os.WriteFile(
		filepath.Join(directory, "cloud-sql-proxy"),
		[]byte(script),
		0o700,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PATH", directory)
	t.Setenv("PROXY_STATE", directory)

	return directory
}

func TestGCPProxyRunsTheRestOfTheChain(t *testing.T) {
	state := fakeCloudSQLProxy(t)
	env := map[string]string{
		"taito_command": "db-connect", "taito_command_requires_db_proxy": "true",
		"database_port": "6000", "database_instance": "acme-db", "taito_docker": "true",
	}
	start, _ := builtinSteps.Lookup("", "go:/gcp/db.proxy.start")
	step, output := gcpStep(t, env, "arg")

	if !start.Applies(step) {
		t.Fatal("the proxy does not apply")
	}

	var nextArgs []string

	step.next = func(args []string) error {
		nextArgs = args

		if active, _ := step.state.lookup(database.ProxyActive); active != "true" {
			t.Error("the proxy is not marked active")
		}

		return nil
	}

	if err := step.gcpStartProxy(); !errors.Is(err, errStopChain) {
		t.Fatalf("err = %v", err)
	}

	args, _ := os.ReadFile(filepath.Join(state, "args"))

	if string(args) != "--address 0.0.0.0 --port 6000 acme-zone:europe-north1:acme-db\n" ||
		!fileExists(filepath.Join(state, "stopped")) ||
		!slices.Equal(nextArgs, []string{"arg"}) ||
		!strings.Contains(output.String(), "Starting Cloud SQL database proxy") {
		t.Fatalf("args %q, next %q, output %q", args, nextArgs, output.String())
	}

	for name, value := range map[string]string{
		"taito_provider": "aws", "gcp_db_proxy_enabled": "false", "taito_command_requires_db_proxy": "false", database.ProxyActive: "true",
	} {
		step, _ := gcpStep(
			t,
			map[string]string{"taito_command_requires_db_proxy": "true", name: value},
		)

		if start.Applies(step) {
			t.Errorf("applies with %s=%s", name, value)
		}
	}
}
