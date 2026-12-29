package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

const listConfig = `version: 1
name: shop
deployments:
  terraform:
    app:
      directory: infra
      backend:
        bucket: shop-state
        prefix: shop/${env.name}/app
kubernetes:
  context: shop-cluster
  namespace: shop-${env.name}
environments:
  dev: {}
  prod: {}
  pr-*: {}
  demo-*:
    kubernetes: null
    deployments:
      terraform:
        app:
          backend:
            prefix: shop/fixed
`

func TestEnvironmentListFindsTheInstancesOfAPattern(t *testing.T) {
	answers := func() *processtest.Runner {
		runner := &processtest.Runner{}
		runner.On("gcloud", "storage", "ls", "gs://shop-state/shop/").Returns(
			"gs://shop-state/shop/dev/\ngs://shop-state/shop/pr-12/\ngs://shop-state/shop/pr-9/\n" +
				"gs://shop-state/shop/pr-/\ngs://shop-state/shop/pr-31.bak\n",
		)
		runner.On("kubectl").Returns(
			"namespace/default\nnamespace/shop-dev\nnamespace/shop-pr-12\nnamespace/shop-pr-40\n",
		)

		return runner
	}

	out := invokeWith(t, answers(), listConfig, "environment", "list", "--output", "json")

	if out.err != nil {
		t.Fatalf("%v\n%s", out.err, out.stderr)
	}

	var list environmentList

	if err := json.Unmarshal([]byte(out.stdout), &list); err != nil {
		t.Fatalf("%v\n%s", err, out.stdout)
	}

	var rows []string

	for _, environment := range list.Environments {
		rows = append(rows, environment.Name+" "+environment.Pattern+" "+
			strings.Join(environment.Sources, "+"))
	}

	want := []string{
		"dev  ",
		"prod  ",
		"pr-9 pr-* Terraform state of app",
		"pr-12 pr-* Kubernetes namespace+Terraform state of app",
		"pr-40 pr-* Kubernetes namespace",
	}

	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows:\n%s", strings.Join(rows, "\n"))
	}

	// demo-* has the name of the environment in no place that can be listed.
	if len(list.Unsearched) != 1 || list.Unsearched[0].Pattern != "demo-*" {
		t.Fatalf("unsearched: %v", list.Unsearched)
	}

	plan := invokeWith(t, answers(), listConfig, "environment", "list", "--plan")

	if plan.err != nil || len(plan.runner.Calls) != 0 ||
		!strings.Contains(plan.stdout, "gcloud storage ls gs://shop-state/shop/") ||
		!strings.Contains(plan.stdout, "get namespaces") {
		t.Fatalf("plan: %v\n%s", plan.err, plan.stdout)
	}
}

// listNames runs environment list and returns its rows and the list.
func listNames(
	t *testing.T,
	runner *processtest.Runner,
	config string,
) ([]string, environmentList) {
	t.Helper()

	out := invokeWith(t, runner, config, "environment", "list", "--output", "json")

	if out.err != nil {
		t.Fatalf("%v\n%s", out.err, out.stderr)
	}

	var list environmentList

	if err := json.Unmarshal([]byte(out.stdout), &list); err != nil {
		t.Fatalf("%v\n%s", err, out.stdout)
	}

	var rows []string

	for _, environment := range list.Environments {
		rows = append(rows, strings.TrimSpace(environment.Name+" "+
			strings.Join(environment.Sources, "+")))
	}

	return rows, list
}

func TestEnvironmentListTakesNothingElseForAnInstance(t *testing.T) {
	// Two modules in one folder, a pattern that uses ${env.suffix} next to
	// the folder of dev, and a named environment that the pattern matches.
	const config = `version: 1
deployments:
  terraform:
    app:
      directory: infra
      backend: {bucket: state, prefix: "shop/${env.name}"}
    db:
      directory: infra
      backend: {bucket: state, prefix: "shop/${env.name}-db"}
environments:
  dev: {}
  pr-1: {}
  pr-*:
    deployments:
      terraform:
        app: {backend: {prefix: "shop/${env.suffix}"}}
        db: {backend: {prefix: "shop/${env.suffix}-db"}}
`

	runner := &processtest.Runner{}
	runner.On("gcloud", "storage", "ls").Returns(
		"gs://state/shop/dev/\ngs://state/shop/dev-db/\ngs://state/shop/pr-1/\n" +
			"gs://state/shop/12/\ngs://state/shop/12-db/\ngs://state/shop/007/\ngs://state/shop/9/\n",
	)

	// The states of pr-9 hold nothing, as after a destroy; one of pr-12
	// has a resource, and that of pr-007 cannot be read.
	runner.On("gcloud", "storage", "cat", "gs://state/shop/9/default.tfstate").
		Returns(`{"version": 4, "resources": []}`)
	runner.On("gcloud", "storage", "cat", "gs://state/shop/12/default.tfstate").
		Returns(`{"version": 4, "resources": []}`)
	runner.On("gcloud", "storage", "cat", "gs://state/shop/12-db/default.tfstate").
		Returns(`{"version": 4, "resources": [{"type": "google_sql_database"}]}`)
	runner.On("gcloud", "storage", "cat", "gs://state/shop/007/default.tfstate").Fails(1, "403")

	rows, list := listNames(t, runner, config)
	want := []string{
		"dev", "pr-1",
		"pr-007 Terraform state of app",
		"pr-9 Terraform state of app",
		"pr-12 Terraform state of app+Terraform state of db",
	}

	if strings.Join(rows, "\n") != strings.Join(want, "\n") {
		t.Fatalf("rows:\n%s", strings.Join(rows, "\n"))
	}

	for _, environment := range list.Environments {
		if environment.Empty != (environment.Name == "pr-9") {
			t.Errorf("%s: empty is %v", environment.Name, environment.Empty)
		}
	}

	// The two modules read one listing.
	if lines := strings.Join(runner.Lines(), "\n"); strings.Count(lines, "storage ls") != 1 {
		t.Fatalf("calls: %s", lines)
	}

	text := invokeWith(t, runner, config, "environment", "list")

	if !strings.Contains(text.stdout, "Terraform state of app (no resources)") {
		t.Fatalf("text:\n%s", text.stdout)
	}
}

func TestEnvironmentListReadsHelmReleasesAndGoesOnAfterAFailure(t *testing.T) {
	const config = `version: 1
kubernetes:
  context: shop-cluster
  namespace: shop-dev
deployments:
  terraform:
    app:
      directory: infra
      backend: {bucket: state, prefix: "envs/${env.name}"}
  helm:
    app:
      name: shop-${env.name}
      chart: chart
environments:
  dev: {}
  pr-*: {}
  long-*:
    kubernetes:
      namespace: a-namespace-that-is-fifty-one-characters-long-abcde-${env.name}
`

	runner := &processtest.Runner{}
	runner.On("gcloud", "storage", "ls").Fails(1, "ERROR: 403 denied\n")
	runner.On("helm", "list").Returns("shop-dev\nshop-pr-12\nshop-pr-3\nother\n")

	rows, list := listNames(t, runner, config)

	if strings.Join(rows, "\n") != "dev\npr-3 Helm release app\npr-12 Helm release app" {
		t.Fatalf("rows:\n%s", strings.Join(rows, "\n"))
	}

	// The state could not be read, and long-* resolves to a namespace
	// that is too long with the marker: both are told, and neither stops
	// the list.
	if len(list.Failed) != 1 || list.Failed[0].Source != "Terraform state of app" ||
		len(list.Unsearched) != 1 || list.Unsearched[0].Pattern != "long-*" {
		t.Fatalf("failed: %+v\nunsearched: %+v", list.Failed, list.Unsearched)
	}

	empty := &processtest.Runner{}
	empty.On("gcloud", "storage", "ls").Fails(1, "ERROR: One or more URLs matched no objects.\n")
	empty.On("helm", "list").Returns("")

	if rows, list := listNames(t, empty, config); len(rows) != 1 || len(list.Failed) != 0 {
		t.Fatalf("empty: %v %+v", rows, list.Failed)
	}

	// Without environments the list is empty, not null.
	out := invoke(t, "version: 1\n", "environment", "list", "--output", "json")

	if out.err != nil || !strings.Contains(out.stdout, `"environments":[]`) {
		t.Fatalf("no environments: %v\n%s", out.err, out.stdout)
	}
}

func TestNaturalCompare(t *testing.T) {
	names := []string{"pr-10", "pr-1x", "pr-9", "pr-007", "pr-10a", "pr-2"}

	slices.SortFunc(names, naturalCompare)

	if got := strings.Join(names, " "); got != "pr-1x pr-2 pr-007 pr-9 pr-10 pr-10a" {
		t.Fatalf("order: %s", got)
	}
}

func TestTerraformModuleApplyTakesTheImageTagAndYes(t *testing.T) {
	const config = `version: 1
images:
  server: {repository: registry.example.com/shop/server}
deployments:
  terraform:
    job:
      directory: infra
      imageTagVariable: image_tag
environments:
  dev: {}
`

	out := invokeWith(t, &processtest.Runner{}, config,
		"terraform", "module", "apply", "--env", "dev", "--image-tag", "abc", "--yes", "job")

	if out.err != nil || len(out.runner.Calls) != 2 {
		t.Fatalf("%v\n%v", out.err, out.runner.Lines())
	}

	apply := out.runner.Calls[1]

	if !slices.Contains(apply.Arguments, "-auto-approve") ||
		!slices.Contains(apply.Arguments, "-var=image_tag=abc") ||
		!slices.Contains(
			apply.Inherited, "TF_VAR_taito_image_server=registry.example.com/shop/server:abc",
		) {
		t.Fatalf("apply: %v\n%v", apply.Arguments, apply.Inherited)
	}

	// plan has no --yes.
	if out := invoke(
		t,
		config,
		"terraform",
		"module",
		"plan",
		"--env",
		"dev",
		"--yes",
		"job",
	); out.err == nil {
		t.Fatal("plan took --yes")
	}
}
