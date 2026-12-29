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

	var list environmentList

	if err := json.Unmarshal([]byte(out.stdout), &list); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.stdout, out.stderr)
	}

	// The command fails exactly when a place could not be read, and tells
	// of it on stderr with the JSON output too.
	if failed := len(list.Failed) > 0; failed != (out.err != nil) ||
		failed != strings.Contains(out.stderr, "could not read the") {
		t.Fatalf("failed %v: %v\n%s", failed, out.err, out.stderr)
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

	var list environmentList

	if err := json.Unmarshal([]byte(out.stdout), &list); err != nil {
		t.Fatalf("%v\n%s\n%s", err, out.stdout, out.stderr)
	}

	// The command fails exactly when a place could not be read, and tells
	// of it on stderr with the JSON output too.
	if failed := len(list.Failed) > 0; failed != (out.err != nil) ||
		failed != strings.Contains(out.stderr, "could not read the") {
		t.Fatalf("failed %v: %v\n%s", failed, out.err, out.stderr)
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

func TestEnvironmentListMarksEmptyWithModulesInOneFolder(t *testing.T) {
	// Three modules keep their state under the folder of the environment,
	// and a pull request environment applies only two of them.
	const config = `version: 1
deployments:
  terraform:
    base:
      directory: infra/base
      backend: {bucket: state, prefix: "shop/${env.name}/base"}
    deploy:
      directory: infra/deploy
      backend: {bucket: state, prefix: "shop/${env.name}/deploy"}
    migrate:
      directory: infra/migrate
      backend: {bucket: state, prefix: "shop/${env.name}/migrate"}
environments:
  dev: {}
  pr-*: {}
`

	const (
		emptyState = `{"version": 4, "resources": [], "outputs": {}}` + "\n"
		noObjects  = "ERROR: (gcloud.storage.cat) The following URLs matched no objects or files:\n"
	)

	state := func(name, module string) string {
		return "gs://state/shop/" + name + "/" + module + "/default.tfstate"
	}

	runner := &processtest.Runner{}
	runner.On("gcloud", "storage", "ls").Returns(
		"gs://state/shop/dev/\ngs://state/shop/pr-1/\ngs://state/shop/pr-2/\n" +
			"gs://state/shop/pr-3/\ngs://state/shop/pr-4/\n",
	)

	// One command reads the states of all four. pr-1 and pr-2 have empty
	// states of two modules and pr-3 has a resource, so each is then read
	// alone. pr-4 has a folder without a state of a module.
	all := []string{}

	for _, name := range []string{"pr-1", "pr-2", "pr-3", "pr-4"} {
		all = append(all, state(name, "base"), state(name, "deploy"), state(name, "migrate"))
	}

	runner.On(append([]string{"gcloud", "storage", "cat"}, all...)...).
		Returns("{").
		Fails(1, noObjects)

	for _, name := range []string{"pr-1", "pr-2"} {
		runner.On("gcloud", "storage", "cat", state(name, "base")).
			Returns(emptyState+emptyState).
			Fails(1, noObjects+state(name, "base")+"\n")
	}

	runner.On("gcloud", "storage", "cat", state("pr-3", "base")).
		Returns(emptyState + `{"version": 4, "resources": [{"type": "google_cloud_run_v2_service"}]}`)
	runner.On("gcloud", "storage", "cat", state("pr-4", "base")).Fails(
		1,
		noObjects+state(
			"pr-4",
			"base",
		)+"\n"+state(
			"pr-4",
			"deploy",
		)+"\n"+state(
			"pr-4",
			"migrate",
		)+"\n",
	)

	_, list := listNames(t, runner, config)

	for _, environment := range list.Environments {
		if want := environment.Name == "pr-1" ||
			environment.Name == "pr-2"; environment.Empty != want {
			t.Errorf("%s: empty is %v", environment.Name, environment.Empty)
		}
	}

	// When no state of the command has a resource, it is the only read.
	clean := &processtest.Runner{}
	clean.On("gcloud", "storage", "ls").Returns("gs://state/shop/pr-1/\ngs://state/shop/pr-2/\n")
	clean.On("gcloud", "storage", "cat").
		Returns(emptyState+emptyState+emptyState).
		Fails(1, noObjects+state("pr-1", "base")+"\n"+state("pr-2", "base")+"\n"+
			state("pr-2", "migrate")+"\n")

	_, list = listNames(t, clean, config)

	if lines := strings.Join(clean.Lines(), "\n"); strings.Count(lines, "storage cat") != 1 ||
		!list.Environments[1].Empty || !list.Environments[2].Empty {
		t.Fatalf("%+v\n%s", list.Environments, lines)
	}

	// --names-only reads no state and marks nothing.
	names := &processtest.Runner{}
	names.On("gcloud", "storage", "ls").Returns("gs://state/shop/pr-1/\n")

	out := invokeWith(t, names, config, "environment", "list", "--names-only", "--output", "json")

	if lines := strings.Join(names.Lines(), "\n"); out.err != nil ||
		strings.Contains(lines, "storage cat") || strings.Contains(out.stdout, `"empty"`) ||
		!strings.Contains(out.stdout, `"pr-1"`) {
		t.Fatalf("%v\n%s\n%s", out.err, out.stdout, lines)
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

func TestEnvironmentDestroyDeletesTheStatesWithoutResources(t *testing.T) {
	const config = `version: 1
deployments:
  lifecycle: {destroy: teardown}
  workflows:
    teardown:
      - terraform: app
        action: destroy
  terraform:
    app:
      directory: infra/app
      backend: {bucket: state, prefix: "shop/${env.name}/app"}
    base:
      directory: infra/base
      backend: {bucket: state, prefix: "shop/dev/base"}
    job:
      directory: infra/job
      backend: {bucket: state, prefix: "shop/${env.name}/job"}
environments:
  dev: {}
  pr-*: {}
`

	const folder = "gs://state/shop/"

	runner := &processtest.Runner{}
	runner.On("gcloud", "storage", "cat", folder+"pr-7/app/default.tfstate").
		Returns(`{"version": 4, "resources": []}`)
	runner.On("gcloud", "storage", "cat", folder+"dev/base/default.tfstate").
		Returns(`{"version": 4, "resources": [{"type": "google_sql_database_instance"}]}`)
	runner.On("gcloud", "storage", "cat", folder+"pr-7/job/default.tfstate").Fails(
		1, "ERROR: (gcloud.storage.cat) The following URLs matched no objects or files:\n",
	)

	out := invokeWith(
		t,
		runner,
		config,
		"environment",
		"destroy",
		"--env",
		"pr-7",
		"--state",
		"--yes",
	)
	lines := strings.Join(runner.Lines(), "\n")

	// The state that the destroy emptied goes, after the workflow, and
	// neither the state that dev shares nor one that does not exist.
	if out.err != nil || strings.Count(lines, "storage rm") != 1 ||
		!strings.Contains(lines, "gcloud storage rm "+folder+"pr-7/app/default.tfstate") ||
		strings.Index(lines, "storage rm") < strings.Index(lines, "terraform") ||
		!strings.Contains(out.stderr, "kept the Terraform state of base") {
		t.Fatalf("%v\n%s\n%s", out.err, lines, out.stderr)
	}

	// A plan and a dry run delete nothing.
	for _, flag := range []string{"--plan", "--dry-run"} {
		quiet := &processtest.Runner{}
		out := invokeWith(
			t,
			quiet,
			config,
			"environment",
			"destroy",
			"--env",
			"pr-7",
			"--state",
			flag,
		)

		if strings.Contains(strings.Join(quiet.Lines(), "\n"), "storage rm") {
			t.Fatalf("%s: %v\n%s", flag, out.err, strings.Join(quiet.Lines(), "\n"))
		}
	}

	plan := invokeWith(
		t,
		&processtest.Runner{},
		config,
		"environment",
		"destroy",
		"--env",
		"pr-7",
		"--state",
		"--plan",
	)

	if plan.err != nil || !strings.Contains(plan.stdout, "gcloud storage rm "+folder+"pr-7/app/") ||
		!strings.Contains(plan.stdout, "only when it holds no resources") {
		t.Fatalf("%v\n%s\n%s", plan.err, plan.stdout, plan.stderr)
	}
}
