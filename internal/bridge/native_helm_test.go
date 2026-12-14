package bridge

import (
	"bytes"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// helmProject has the chart of the preview project with a dependency, its
// values files and an empty TMPDIR, and returns a step of the dev
// environment in CI/CD mode. It records the values files of each upgrade
// with their rendered contents.
func helmProject(
	t *testing.T,
	env map[string]string,
	args ...string,
) (nativeStep, *bytes.Buffer, *processtest.Runner, *[]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())

	values := map[string]string{
		"taito_project":      "preview",
		"taito_namespace":    "fixture-namespace",
		"taito_zone":         "fixture-zone",
		"taito_provider":     "gcp",
		"kubernetes_cluster": "fixture-cluster",
		"ci_exec_build":      "true",
		"taito_mode":         "ci",
		"taito_env":          "dev",
		"taito_target_env":   "dev",
		"taito_project_path": ".",
	}
	maps.Copy(values, env)

	for name, value := range values {
		t.Setenv(name, value)
	}

	writeFile(
		t,
		"scripts/helm.yaml",
		"token: fixture-secret\nimage: ${taito_build_image_tag}\nversion: ${taito_build_version}\nliteral: $$HOME\n",
		0o600,
	)
	writeFile(
		t,
		"scripts/helm/Chart.yaml",
		"apiVersion: v2\nname: preview\ndependencies:\n  - name: common\n",
		0o600,
	)

	for _, name := range []string{"dev", "pr", "release-label"} {
		writeFile(t, "scripts/helm-"+name+".yaml", "", 0o600)
	}

	step, output, runner := testStep(t, values, args...)
	step.state = newChainState()

	var rendered []string

	runner.On("helm", "--kube-context").Respond = func(command process.Command) string {
		for index, arg := range command.Arguments {
			if arg == "-f" {
				data, err := os.ReadFile(command.Arguments[index+1])

				if err != nil {
					t.Error(err)
				}

				rendered = append(
					rendered,
					filepath.Base(command.Arguments[index+1])+": "+string(data),
				)
			}
		}

		return ""
	}

	return step, output, runner, &rendered
}

func helmStep(command string) commandStep {
	for _, added := range helmSteps() {
		if added.command == command {
			return added
		}
	}

	panic("no helm step " + command)
}

// helmLines are the helm and kubectl calls without the prompts.
func helmLines(runner *processtest.Runner) []string {
	return slices.DeleteFunc(
		runner.Lines(),
		func(line string) bool { return strings.HasPrefix(line, "/bin/bash ") },
	)
}

// failFirst makes the commands starting with prefix fail with code, ahead of
// the recording response of helmProject.
func failFirst(runner *processtest.Runner, code int, prefix ...string) {
	runner.Responses = slices.Insert(
		runner.Responses,
		0,
		&processtest.Response{Prefix: prefix, ExitCode: code},
	)
}

// tempDirIsEmpty fails when the step left rendered values behind.
func tempDirIsEmpty(t *testing.T) {
	t.Helper()

	if entries, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(entries) != 0 {
		t.Fatalf("temporary files %v, %v", entries, err)
	}
}

const helmSettingsFor = "--set-string global.env=pr-17 --set-string global.zone.name=fixture-zone --set-string global.zone.provider=gcp " +
	"--set-string global.zone.providerRegion= --set-string global.zone.providerZone= --set-string global.zone.namespace=fixture-namespace " +
	"--set-string global.zone.resourceNamespace= --set-string global.project.name=preview --set-string global.project.company= " +
	"--set-string global.project.family= --set-string global.project.application= --set-string global.project.suffix= " +
	"--set-string global.build.imageTag=0123abc-untested --set-string global.build.version=1.2.3 --set-string global.build.commit=0123abc " +
	"--set-string env=pr-17 --set-string zone.name=fixture-zone --set-string zone.provider=gcp --set-string zone.providerRegion= --set-string zone.providerZone= " +
	"--set-string zone.namespace=fixture-namespace --set-string zone.resourceNamespace= --set-string project.name=preview --set-string project.company= " +
	"--set-string project.family= --set-string project.application= --set-string project.suffix= --set-string build.imageTag=0123abc-untested " +
	"--set-string build.version=1.2.3 --set-string build.commit=0123abc"

func TestHelmDeployScopesThePRReleaseAndPreservesTheValuesOrder(t *testing.T) {
	step, output, runner, rendered := helmProject(
		t,
		map[string]string{
			"taito_target_env":    "pr-17",
			"helm_deploy_options": "--atomic --timeout 5m",
		},
		"0123abc",
		"Release  Label",
		"dev",
		"PR",
	)
	writeFile(t, "taitoflag_version", "1.2.3\n", 0o600)

	if err := helmStep("deployment-deploy").step.Run(step); err != nil {
		t.Fatal(err)
	}

	values := func(name string) string { return filepath.Join(os.Getenv("TMPDIR"), "*", name+".tmp") }
	got := helmLines(runner)
	want := []string{
		"kubectl config set-context fixture-namespace --namespace=fixture-namespace --cluster=fixture-cluster --user=fixture-cluster",
		"kubectl config use-context fixture-namespace",
		"helm dependency update ./scripts/helm",
		"helm --kube-context fixture-namespace --namespace fixture-namespace upgrade --install --skip-crds " + helmSettingsFor +
			" --atomic --timeout 5m -f " + values(
			"helm.yaml",
		) + " -f " + values(
			"helm-dev.yaml",
		) + " -f " + values(
			"helm-pr.yaml",
		) +
			" -f " + values(
			"helm-release-label.yaml",
		) + " preview-pr-17 ./scripts/helm",
	}

	if len(got) != len(want) {
		t.Fatalf("ran\n%s", strings.Join(got, "\n"))
	}

	for index := range want {
		if matched, _ := filepath.Match(want[index], got[index]); !matched {
			t.Fatalf("ran\n%s\nwant\n%s", got[index], want[index])
		}
	}

	wantValues := []string{
		"helm.yaml.tmp: token: fixture-secret\nimage: 0123abc-untested\nversion: 1.2.3\nliteral: $HOME\n",
		"helm-dev.yaml.tmp: ",
		"helm-pr.yaml.tmp: ",
		"helm-release-label.yaml.tmp: ",
	}

	if !slices.Equal(*rendered, wantValues) {
		t.Fatalf("rendered %q", *rendered)
	}

	if !strings.Contains(
		output.String(),
		"Deploying 0123abc-untested of preview-pr-17 using Helm\n\n",
	) {
		t.Fatalf("printed %q", output)
	}

	tempDirIsEmpty(t)
}

func TestHelmSettingsAreEscapedStrings(t *testing.T) {
	step, _, runner, _ := helmProject(
		t,
		map[string]string{"taito_company": `Acme, Inc {x}\`, "taito_suffix": "true"},
		"0123abc",
	)

	if err := helmStep("deployment-deploy").step.Run(step); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{`--set-string 'project.company=Acme\, Inc \{x}\\' `, "--set-string project.suffix=true "} {
		if !strings.Contains(runner.Text(), want) {
			t.Fatalf("ran\n%s\nwant %s", runner.Text(), want)
		}
	}
}

func TestHelmCommitIsTheCommitSHAOfTheImage(t *testing.T) {
	for image, want := range map[string]string{
		"0123abc": "0123abc", "0123abc-untested": "0123abc", strings.Repeat("a", 40): strings.Repeat("a", 40),
		"1.2.3": "", "012345": "", "0123ABC": "", "DRY_RUN": "",
	} {
		if got := helmCommit(image); got != want {
			t.Errorf("helmCommit(%q) = %q, want %q", image, got, want)
		}
	}
}

func TestHelmDebugsOnlyInVerboseMode(t *testing.T) {
	step, _, runner, _ := helmProject(t, map[string]string{"taito_verbose": "true"}, "0123abc")

	if err := helmStep("deployment-deploy").step.Run(step); err != nil ||
		!strings.Contains(
			runner.Text(),
			"helm --kube-context fixture-namespace --namespace fixture-namespace --debug upgrade --install ",
		) {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}

	// A dry run never debugs, as --debug prints the values.
	step, _, runner, _ = helmProject(t, map[string]string{"taito_verbose": "true"}, "--dry-run")
	runner.On("helm", "upgrade", "--help").Returns("--dry-run string\n--hide-secret\n")

	if err := helmStep(
		"deployment-deploy",
	).step.Run(
		step,
	); err != nil ||
		strings.Contains(runner.Text(), "--debug") {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}
}

func TestHelmDeployDryRunRendersOnTheClientWithoutTheKubeContext(t *testing.T) {
	step, output, runner, _ := helmProject(
		t,
		map[string]string{"taito_target_image": "1.2.3"},
		"--dry-run",
	)
	runner.On("helm", "upgrade", "--help").Returns("--dry-run string\n--hide-secret\n")

	if err := helmStep("deployment-deploy").step.Run(step); err != nil {
		t.Fatal(err)
	}

	got := helmLines(runner)

	if len(got) != 2 || got[0] != "helm upgrade --help" ||
		!strings.HasPrefix(
			got[1],
			"helm --kube-context fixture-namespace --namespace fixture-namespace upgrade --dry-run=client --hide-secret --install --skip-crds ",
		) ||
		!strings.Contains(got[1], "--set-string build.imageTag=1.2.3 ") {
		t.Fatalf("ran\n%s", strings.Join(got, "\n"))
	}

	if !strings.Contains(output.String(), "Planning 1.2.3 of preview-dev using Helm") {
		t.Fatalf("printed %q", output)
	}

	tempDirIsEmpty(t)

	// Without an image the dry run plans DRY_RUN.
	step, _, runner, _ = helmProject(t, nil, "--dry-run")
	runner.On("helm", "upgrade", "--help").Returns("--dry-run string\n--hide-secret\n")

	if err := helmStep(
		"deployment-deploy",
	).step.Run(
		step,
	); err != nil ||
		!strings.Contains(runner.Text(), "--set-string build.imageTag=DRY_RUN ") {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}
}

func TestHelmDeployDryRunRejectsUnsupportedHelmAndConflictingOptions(t *testing.T) {
	for _, test := range []struct{ help, options, message string }{
		{"--dry-run\n", "", "requires client dry-run and --hide-secret support"},
		{"--dry-run string\n--hide-secret\n", "--wait --dry-run=none", "conflicts with Helm dry-run: --dry-run=none"},
		{"--dry-run string\n--hide-secret\n", "--debug", "conflicts with Helm dry-run: --debug"},
		{"--dry-run string\n--hide-secret\n", "-- extra", "conflicts with Helm dry-run: --"},
	} {
		step, output, runner, _ := helmProject(
			t,
			map[string]string{"helm_deploy_options": test.options},
			"--dry-run",
		)
		runner.On("helm", "upgrade", "--help").Returns(test.help)

		err := helmStep("deployment-deploy").step.Run(step)

		if exitCode(err) != 1 || !strings.Contains(output.String(), test.message) {
			t.Fatalf("%q: %v, printed %q", test.options, err, output)
		}

		if got := helmLines(runner); !slices.Equal(got, []string{"helm upgrade --help"}) {
			t.Fatalf("%q: ran %q", test.options, got)
		}
	}
}

func TestHelmDeployForwardsFailures(t *testing.T) {
	// A failed dependency update stops before the upgrade.
	step, _, runner, _ := helmProject(t, nil, "tested-commit")
	runner.On("helm", "dependency", "update").Fails(45, "")

	err := helmStep("deployment-deploy").step.Run(step)

	if exitCode(err) != 45 || strings.Contains(runner.Text(), " upgrade ") {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}

	// A failed upgrade does not print the rendered values.
	step, output, runner, _ := helmProject(t, nil, "tested-commit")
	failFirst(runner, 46, "helm", "--kube-context")

	if err := helmStep(
		"deployment-deploy",
	).step.Run(
		step,
	); exitCode(err) != 46 ||
		strings.Contains(output.String(), "fixture-secret") {
		t.Fatalf("%v, printed %q", err, output)
	}

	tempDirIsEmpty(t)

	// Values that cannot be rendered stop the release operations.
	step, _, runner, _ = helmProject(t, nil, "tested-commit")

	if err := os.Remove("scripts/helm.yaml"); err != nil {
		t.Fatal(err)
	}

	if err := helmStep(
		"deployment-deploy",
	).step.Run(
		step,
	); err == nil ||
		strings.Contains(runner.Text(), "helm ") {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}

	tempDirIsEmpty(t)
}

func TestHelmStartFollowsTheDeployRules(t *testing.T) {
	for _, command := range []string{"start", "deployment-deploy"} {
		step, output, runner, _ := helmProject(t, nil)

		if err := helmStep(
			command,
		).step.Run(
			step,
		); exitCode(err) != 1 ||
			output.String() != "ERROR: image tag not given\n" ||
			strings.Contains(runner.Text(), "helm") {
			t.Fatalf("%s: %v, printed %q, ran\n%s", command, err, output, runner.Text())
		}

		// CI/CD only sets the context when it does not deploy.
		step, _, runner, _ = helmProject(t, map[string]string{"ci_exec_deploy": "false"}, "0123abc")

		if err := helmStep(
			command,
		).step.Run(
			step,
		); err != nil ||
			strings.Contains(runner.Text(), "helm") {
			t.Fatalf("%s: %v, ran\n%s", command, err, runner.Text())
		}

		// The image of the argument comes before taito_target_image.
		step, _, runner, _ = helmProject(
			t,
			map[string]string{"taito_mode": "", "taito_target_image": "target"},
			"0123abc",
		)

		if err := helmStep(
			command,
		).step.Run(
			step,
		); err != nil ||
			!strings.Contains(runner.Text(), "--set-string build.imageTag=0123abc ") {
			t.Fatalf("%s: %v, ran\n%s", command, err, runner.Text())
		}
	}

	// start takes taito_target_image over its options.
	step, _, runner, _ := helmProject(
		t,
		map[string]string{"taito_mode": "", "taito_target_image": "target"},
		"--clean",
	)

	if err := helmStep(
		"start",
	).step.Run(
		step,
	); err != nil ||
		!strings.Contains(runner.Text(), "--set-string build.imageTag=target ") {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}
}

func TestHelmDeployNeedsAnImageAndSkipsWithoutAChart(t *testing.T) {
	step, output, _, _ := helmProject(t, nil)

	if err := helmStep(
		"start",
	).step.Run(
		step,
	); exitCode(err) != 1 ||
		!strings.Contains(output.String(), "ERROR: image tag not given") {
		t.Fatalf("%v, printed %q", err, output)
	}

	// Without a chart there is nothing to deploy.
	step, output, runner, _ := helmProject(t, nil, "0123abc")

	if err := os.RemoveAll("scripts/helm"); err != nil {
		t.Fatal(err)
	}

	if err := helmStep(
		"deployment-deploy",
	).step.Run(
		step,
	); err != nil ||
		strings.Contains(runner.Text(), "helm") ||
		output.String() != "No Helm chart in scripts/helm. Skipping the Helm deployment.\n" {
		t.Fatalf("%v, printed %q, ran\n%s", err, output, runner.Text())
	}
}

func TestHelmReleaseCommandsScopeTheRelease(t *testing.T) {
	step, _, runner, _ := helmProject(t, map[string]string{"taito_target_env": "pr-17"})

	if err := helmStep("deployment-revisions").step.Run(step); err != nil {
		t.Fatal(err)
	}

	step.args = []string{"8"}

	failFirst(
		runner,
		47,
		"helm",
		"--kube-context",
		"fixture-namespace",
		"--namespace",
		"fixture-namespace",
		"rollback",
	)

	if err := helmStep("deployment-revert").step.Run(step); exitCode(err) != 47 {
		t.Fatal(err)
	}

	step.args = nil
	_ = helmStep("deployment-revert").step.Run(step)
	step.args = []string{"--all"}
	_ = helmStep("status").step.Run(step)
	want := []string{
		"helm --kube-context fixture-namespace --namespace fixture-namespace history preview-pr-17",
		"helm --kube-context fixture-namespace --namespace fixture-namespace rollback preview-pr-17 8",
		"helm --kube-context fixture-namespace --namespace fixture-namespace rollback preview-pr-17 0",
		"helm --kube-context fixture-namespace --namespace fixture-namespace list",
	}

	got := slices.DeleteFunc(
		helmLines(runner), func(line string) bool { return strings.HasPrefix(line, "kubectl ") },
	)

	if !slices.Equal(got, want) {
		t.Fatalf("ran %q", got)
	}
}

func TestHelmRevertRejectsInvalidRevisions(t *testing.T) {
	for _, args := range [][]string{{"-1"}, {"abc"}, {"1.5"}, {"3", "4"}} {
		step, output, runner, _ := helmProject(t, nil, args...)

		if err := helmStep(
			"deployment-revert",
		).step.Run(
			step,
		); exitCode(err) != 2 ||
			len(runner.Calls) != 0 ||
			!strings.Contains(
				output.String(),
				"Usage: taito deployment revert[:ENV] [REVISION]  (REVISION 0, the default, is the previous revision)",
			) {
			t.Fatalf("%q: %v, printed %q, ran\n%s", args, err, output, runner.Text())
		}
	}
}

func TestHelmStopScalesTheReleaseToZero(t *testing.T) {
	step, output, runner, _ := helmProject(t, nil)

	if err := helmStep("stop").step.Run(step); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"kubectl config set-context fixture-namespace --namespace=fixture-namespace --cluster=fixture-cluster --user=fixture-cluster",
		"kubectl config use-context fixture-namespace",
		"kubectl --context fixture-namespace --namespace fixture-namespace scale deployment,statefulset --selector release=preview-dev --replicas=0",
	}

	if got := runner.Lines(); !slices.Equal(got, want) {
		t.Fatalf("ran %q", got)
	}

	if output.String() != "Scaling the deployments and stateful sets of preview-dev to zero replicas\n" {
		t.Fatalf("printed %q", output)
	}

	step, _, runner, _ = helmProject(t, nil)
	runner.On("kubectl", "--context").Fails(3, "")

	if err := helmStep("stop").step.Run(step); exitCode(err) != 3 {
		t.Fatal(err)
	}
}

const helmNotFound = "Error: uninstall: Release not loaded: preview-dev: release: not found\n"

func TestHelmDownDeletesWithoutPromptingInCI(t *testing.T) {
	step, output, runner, _ := helmProject(t, nil)
	want := []string{
		"kubectl config set-context fixture-namespace --namespace=fixture-namespace --cluster=fixture-cluster --user=fixture-cluster",
		"kubectl config use-context fixture-namespace",
		"helm --kube-context fixture-namespace --namespace fixture-namespace uninstall preview-dev",
	}

	if err := helmStep("down").step.Run(step); err != nil || !slices.Equal(runner.Lines(), want) {
		t.Fatalf("%v, ran %q", err, runner.Lines())
	}

	if want := "Deleting preview-dev helm app. This may also delete data that\n" +
		"has been stored on a persistent volume.\nDeleting... This may take a while...\n"; output.String() != want {
		t.Fatalf("printed %q", output)
	}

	// A missing release is already deleted.
	step, output, runner, _ = helmProject(t, nil)
	failFirst(runner, 1, "helm", "--kube-context")
	runner.Responses[0].Stderr = helmNotFound

	if err := helmStep(
		"down",
	).step.Run(
		step,
	); err != nil ||
		!strings.HasSuffix(output.String(), "Helm release preview-dev does not exist.\n") {
		t.Fatalf("%v, printed %q", err, output)
	}

	// Other failures fail with their diagnostics.
	step, output, runner, _ = helmProject(t, nil)
	failFirst(runner, 1, "helm", "--kube-context")
	runner.Responses[0].Stderr = "Error: Kubernetes cluster unreachable\n"

	if err := helmStep(
		"down",
	).step.Run(
		step,
	); exitCode(err) != 1 ||
		!strings.HasSuffix(output.String(), "Error: Kubernetes cluster unreachable\n") {
		t.Fatalf("%v, printed %q", err, output)
	}
}

func TestHelmDownDefaultsToNoLocally(t *testing.T) {
	step, _, runner, _ := helmProject(t, map[string]string{"taito_mode": ""})
	runner.On("/bin/bash").Fails(130, "")

	if err := helmStep(
		"down",
	).step.Run(
		step,
	); err != nil ||
		strings.Contains(runner.Text(), "helm --") ||
		!strings.HasSuffix(runner.Text(), `'Do you really want to delete the helm app?' no`) {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}
}

func TestHelmDestroyWarnsOnlyWhenTheReleaseIsMissing(t *testing.T) {
	step, output, runner, _ := helmProject(t, nil)
	failFirst(runner, 1, "helm", "--kube-context")
	runner.Responses[0].Stderr = helmNotFound

	if err := helmStep("env-destroy").step.Run(step); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(
		runner.Text(),
		"'Delete and purge helm release preview-dev'\nkubectl config",
	) ||
		!strings.HasSuffix(
			runner.Text(),
			"\nhelm --kube-context fixture-namespace --namespace fixture-namespace uninstall preview-dev",
		) ||
		output.String() != "WARNING: Helm release preview-dev not found. Have you ever deployed?\n" {
		t.Fatalf("ran\n%s\nprinted %q", runner.Text(), output)
	}

	// Other failures fail.
	step, output, runner, _ = helmProject(t, nil)
	failFirst(runner, 5, "helm", "--kube-context")

	if err := helmStep(
		"env-destroy",
	).step.Run(
		step,
	); exitCode(err) != 5 ||
		strings.Contains(output.String(), "WARNING") {
		t.Fatalf("%v, printed %q", err, output)
	}

	// Declining skips before the context is set.
	step, _, runner, _ = helmProject(t, nil)
	runner.On("/bin/bash").Fails(1, "")

	if err := helmStep("env-destroy").step.Run(step); err != nil || len(runner.Calls) != 1 {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}
}

func TestHelmStatusListsReleasesOnlyWithAll(t *testing.T) {
	step, output, runner, _ := helmProject(t, nil)

	if err := helmStep("status").step.Run(step); err != nil || len(runner.Calls) != 0 ||
		output.String() != "See helm releases with '--all'\n" {
		t.Fatalf("%v, printed %q", err, output)
	}

	step, _, runner, _ = helmProject(t, nil, "--all")
	failFirst(runner, 6, "helm", "--kube-context")

	if err := helmStep("status").step.Run(step); exitCode(err) != 6 {
		t.Fatalf("%v, ran\n%s", err, runner.Text())
	}
}

func TestHelmLabel(t *testing.T) {
	for label, want := range map[string]string{"Release  Label": "release-label", "a - B": "a-b", "ÄB": "Äb"} {
		if got := helmLabel(label); got != want {
			t.Errorf("helmLabel(%q) = %q, want %q", label, got, want)
		}
	}
}
