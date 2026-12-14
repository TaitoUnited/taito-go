package bridge

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestAWSPrepareLogsInToTheRegistryAndCluster(t *testing.T) {
	t.Setenv("AWS_DEFAULT_REGION", "")
	t.Setenv("AWS_PROFILE", "")

	env := map[string]string{
		"taito_provider_region": "eu-west-1",
		"taito_mode":            "ci",
		"taito_ci_provider":     "aws",
		"taito_command_requires_container_registry": "true",
		"taito_container_registry_provider":         "aws",
		"taito_container_registry":                  "123.dkr.ecr.eu-west-1.amazonaws.com/acme",
		"taito_organization":                        "acme",
		"taito_command_requires_kubernetes":         "true",
		"kubernetes_name":                           "common",
	}
	step, _, runner := testStep(t, env)
	runner.On("aws", "--region", "eu-west-1", "ecr").Returns("secret\n")

	if err := step.awsPrepare(); err != nil {
		t.Fatal(err)
	}

	if os.Getenv("AWS_DEFAULT_REGION") != "eu-west-1" || os.Getenv("AWS_PROFILE") != "acme" {
		t.Fatalf("region %q, profile %q", os.Getenv("AWS_DEFAULT_REGION"), os.Getenv("AWS_PROFILE"))
	}

	want := []string{
		"aws --region eu-west-1 ecr get-login-password",
		"docker login --username AWS --password-stdin 123.dkr.ecr.eu-west-1.amazonaws.com",
		"aws --region eu-west-1 eks update-kubeconfig --name common --alias common",
	}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q", runner.Lines())
	}

	delete(env, "taito_ci_provider")
	step, output, _ := testStep(t, env)

	var status ExitStatus

	if err := step.awsPrepare(); !errors.As(err, &status) ||
		!strings.Contains(output.String(), "AWS_ACCESS_KEY_ID environment variable not set") {
		t.Fatalf("without keys: %v, %q", err, output.String())
	}
}

func TestAWSAuthenticateConfiguresAMissingProfile(t *testing.T) {
	env := map[string]string{
		"taito_provider_region": "eu-west-1",
		"taito_organization":    "acme",
		"kubernetes_name":       "common",
	}
	step, output, runner := testStep(t, env)
	runner.On("aws", "--region", "eu-west-1", "--profile", "acme", "configure", "list").Fails(1, "")
	runner.On("aws", "--region", "eu-west-1", "--profile", "acme", "eks").Fails(1, "")

	if err := step.awsAuthenticate(); err != nil {
		t.Fatal(err)
	}

	lines := runner.Lines()

	if !slices.Contains(lines, "aws --region eu-west-1 --profile acme configure") ||
		!slices.Contains(lines, "aws configure set cli_follow_urlparam false") ||
		!strings.Contains(output.String(), "WARNING: Kubernetes authentication failed") {
		t.Fatalf("ran %q, output %q", lines, output.String())
	}

	step, output, runner = testStep(t, map[string]string{"taito_provider_region": "eu-west-1"})

	if err := step.awsAuthenticate(); err != nil ||
		slices.Contains(runner.Lines(), "aws --region eu-west-1 --profile default configure") ||
		!strings.Contains(output.String(), "Already authenticated with profile 'default'") {
		t.Fatalf("configured: %v, %q, %q", err, runner.Lines(), output.String())
	}
}

func TestAWSPublishAssetsCopiesStaticContent(t *testing.T) {
	t.Chdir(t.TempDir())

	service := filepath.Join("tmp", "web", "service")

	if err := os.MkdirAll(service, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		filepath.Join(service, "index.html"),
		[]byte(`<base href="/">`),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"taito_target":               "web",
		"taito_project":              "p",
		"taito_zone":                 "z",
		"taito_static_contents":      "web",
		"taito_static_assets_bucket": "assets",
		"taito_static_assets_path":   "p",
		"taito_provider_region":      "r",
		"taito_mode":                 "ci",
		"ci_exec_build":              "true",
		"AWS_ACCESS_KEY_ID":          "key",
	}
	step, _, runner := testStep(t, env, "abc")

	if err := step.awsPublishAssets(); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"aws --region r s3 cp ./tmp/web/service s3://assets/p/abc/web --recursive",
		"aws --region r s3 cp ./tmp/web/service s3://assets/p/abc-untested/web --recursive",
	}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q", runner.Lines())
	}

	stage, err := os.ReadFile(filepath.Join(service, "stage.html"))

	if err != nil || string(stage) != `<base href="/stage/">` {
		t.Fatalf("stage.html %q, %v", stage, err)
	}

	env["taito_functions"], env["taito_static_contents"] = "web", ""
	env["taito_functions_bucket"], env["taito_functions_path"], env["ci_exec_build"] = "fn", "p", ""
	step, _, runner = testStep(t, env, "abc")

	if err := step.awsPublishAssets(); err != nil ||
		!slices.Equal(
			runner.Lines(),
			[]string{"aws --region r s3 cp ./tmp/web.zip s3://fn/p/abc/web.zip"},
		) {
		t.Fatalf("function: %v, %q", err, runner.Lines())
	}
}

func TestAWSInvalidateCDNFallsBackToTheDomain(t *testing.T) {
	env := map[string]string{
		"taito_provider_region":        "r",
		"AWS_ACCESS_KEY_ID":            "key",
		"taito_cdn_domain":             "cdn.example.invalid",
		"taito_domain":                 "example.invalid",
		"taito_cdn_invalidation_paths": "/index.html /",
	}
	distributions := `{"DistributionList":{"Items":[{"Id":"E9","Aliases":{"Quantity":0}},` +
		`{"Id":"E123","Aliases":{"Items":["www.example.invalid","example.invalid"]}}]}}`
	step, _, runner := testStep(t, env)
	runner.On("aws", "--region", "r", "--output", "json", "cloudfront", "list-distributions").
		Returns(distributions)

	if err := step.awsInvalidateDeployedCDN(); err != nil {
		t.Fatal(err)
	}

	if last := runner.Lines()[len(runner.Lines())-1]; last != "aws --region r cloudfront create-invalidation --distribution-id E123 --paths /index.html /" {
		t.Fatalf("ran %q", runner.Lines())
	}

	step, output, runner := testStep(t, env, "/a")
	runner.On("aws", "--region", "r", "--output", "json", "cloudfront", "list-distributions").
		Returns(`{"DistributionList":{}}`)

	if err := step.awsInvalidateCDN(); err != nil || output.String() != "CDN not found.\n" ||
		len(runner.Calls) != 2 {
		t.Fatalf("not found: %v, %q, %q", err, output.String(), runner.Lines())
	}
}

func TestAWSFunctionLogsOpensCloudWatch(t *testing.T) {
	env := map[string]string{
		"taito_target":          "api",
		"taito_functions":       "api",
		"taito_project":         "p",
		"taito_target_env":      "dev",
		"taito_provider_region": "eu-west-1",
		"taito_host_os":         "macos",
	}
	step, _, runner := testStep(t, env)

	if err := step.awsFunctionLogs(); err != nil || len(runner.Calls) != 1 ||
		!strings.Contains(
			strings.Join(runner.Calls[0].Arguments, " "),
			"logGroupNameFilter$3Dp-api-dev",
		) {
		t.Fatalf("logs: %v, %q", err, runner.Lines())
	}

	delete(env, "taito_functions")
	step, _, runner = testStep(t, env)

	if err := step.awsFunctionLogs(); err != nil || len(runner.Calls) != 0 {
		t.Fatalf("container: %v, %q", err, runner.Lines())
	}
}
