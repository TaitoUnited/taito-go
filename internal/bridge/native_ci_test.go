package bridge

import (
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestGitHubOIDCTokenIsExported(t *testing.T) {
	t.Setenv("taito_auth_id_token", "")

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer request-token" ||
			r.URL.Query().Get("audience") != "api://AzureADTokenExchange" {
			http.Error(w, "denied", http.StatusForbidden)
			return
		}

		_, _ = w.Write([]byte(`{"value": "id-token"}`))
	}))

	defer server.Close()

	env := map[string]string{
		"taito_mode":                     "ci",
		"ACTIONS_ID_TOKEN_REQUEST_URL":   server.URL + "/token?api-version=2.0",
		"ACTIONS_ID_TOKEN_REQUEST_TOKEN": "request-token",
		"ACTIONS_ID_TOKEN_AUDIENCE":      "api://AzureADTokenExchange",
	}
	step, _, _ := testStep(t, env)

	if err := step.githubOIDCToken(); err != nil || os.Getenv("taito_auth_id_token") != "id-token" {
		t.Fatalf("token: %v, %q", err, os.Getenv("taito_auth_id_token"))
	}

	env["ACTIONS_ID_TOKEN_REQUEST_TOKEN"] = "wrong"
	step, _, _ = testStep(t, env)

	if err := step.githubOIDCToken(); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("denied: %v", err)
	}

	delete(env, "taito_mode")
	step, _, _ = testStep(t, env)

	if middleware("github-ci", "ci.id-token").Applies(step) {
		t.Fatal("applies outside CI/CD")
	}
}

func TestCIDeploymentNotSupportedSucceeds(t *testing.T) {
	step, output, _ := testStep(
		t,
		map[string]string{
			"taito_plugin_path": "/cli/plugins/bitbucket-ci",
			"taito_command":     "deployment-cancel",
		},
	)

	if err := step.ciDeploymentNotSupported(); err != nil ||
		output.String() != "Taito cannot cancel Bitbucket Pipelines builds. Previous builds keep running.\n" {
		t.Fatalf("cancel: %v, %q", err, output.String())
	}
}

func TestStartCodeBuildDockerOnlyInCI(t *testing.T) {
	step, _, runner := testStep(
		t,
		map[string]string{"taito_mode": "ci", "taito_container_registry": "registry"},
	)

	if err := step.startCodeBuildDocker(); err != nil || len(runner.Calls) != 1 ||
		!strings.Contains(strings.Join(runner.Calls[0].Arguments, " "), "nohup /usr/bin/dockerd") {
		t.Fatalf("ci: %v, %q", err, runner.Lines())
	}

	step, _, runner = testStep(t, map[string]string{"taito_container_registry": "registry"})

	if err := step.startCodeBuildDocker(); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("local: %v, %q", err, runner.Lines())
	}
}

func TestGuideCodeBuildProjectListsTheBranches(t *testing.T) {
	env := map[string]string{
		"taito_zone":            "acme",
		"taito_provider_region": "eu-west-1",
		"taito_vc_repository":   "app",
		"taito_project":         "app",
		"taito_env":             "dev",
		"taito_host_os":         "macos",
	}
	step, output, runner := testStep(t, env)
	runner.On("/bin/bash").Returns("")

	if err := step.guideCodeBuildProject(); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"  * HEAD_REF: refs/heads/canary\n", "  * Subnets: acme-vpc-private-eu-west-1a\n", "taito_image=ghcr.io/taitounited/taito-cli:ci-aws\n"} {
		if !strings.Contains(output.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, output.String())
		}
	}
}

func TestGitHubOIDCTokenEscapesTheAudience(t *testing.T) {
	t.Setenv("taito_auth_id_token", "")

	var queries []string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.RawQuery)
		_, _ = w.Write([]byte(`{"value": "id-token"}`))
	}))

	defer server.Close()

	env := map[string]string{
		"ACTIONS_ID_TOKEN_REQUEST_URL": server.URL + "/token?api-version=2.0",
		"ACTIONS_ID_TOKEN_AUDIENCE":    "a&b=c",
	}
	step, _, _ := testStep(t, env)

	if err := step.githubOIDCToken(); err != nil {
		t.Fatal(err)
	}

	delete(env, "ACTIONS_ID_TOKEN_AUDIENCE")
	step, _, _ = testStep(t, env)

	if err := step.githubOIDCToken(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"api-version=2.0&audience=a%26b%3Dc",
		"api-version=2.0",
	}

	if !slices.Equal(queries, want) {
		t.Fatalf("queries = %q, want %q", queries, want)
	}
}
