package bridge

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/helm"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/render"
)

// The steps of the helm plugin, which deploys the Helm chart of the project
// in scripts/helm as the release PROJECT-ENV.

// helmChart is the chart of the project.
const helmChart = "./scripts/helm"

func helmSteps() []commandStep {
	return []commandStep{
		newStep("deployment-deploy", "helm", "release.deploy", 50,
			"Deploy the Helm chart, or render it with --dry-run", (nativeStep).helmDeployment),
		newStep("deployment-patch", "helm", "kubernetes.context", 50,
			"Set the Kubernetes context", (nativeStep).useKubeContext),
		newStep("deployment-revert", "helm", "release.rollback", 50,
			"Roll the Helm release back to a revision, by default to the previous one",
			(nativeStep).helmRevert),
		newStep(
			"deployment-revisions",
			"helm",
			"release.history",
			50,
			"List the revisions of the Helm release",
			func(step nativeStep) error {
				return step.helmRelease("history", step.helmReleaseName())
			},
		),
		newStep("down", "helm", "release.delete", 50,
			"Delete the Helm release", (nativeStep).helmDown),
		newStep("env-destroy", "helm", "release.delete", 20,
			"Delete the Helm release", (nativeStep).helmDestroy),
		newStep(
			"start",
			"helm",
			"release.deploy",
			50,
			"Deploy the Helm chart",
			func(step nativeStep) error {
				// The other start options, such as --clean, are not images.
				image := step.first()

				if strings.HasPrefix(image, "-") {
					image = ""
				}

				return step.helmDeployImage(image, nil)
			},
		),
		newStep(
			"status",
			"helm",
			"releases.list",
			80,
			"List the Helm releases with --all",
			func(step nativeStep) error {
				if !step.hasArg("--all") {
					step.println("See helm releases with '--all'")
					return nil
				}

				return step.helmRelease("list")
			},
		),
		newStep("stop", "helm", "release.scale", 50,
			"Scale the workloads of the Helm release to zero", (nativeStep).helmStop),
	}
}

// helmScope is Helm in the kube context and namespace of the environment,
// with --debug in verbose mode.
func (step nativeStep) helmScope() helm.Release {
	kubeContext, namespace := kubeContextOf(step.getenv)
	return helm.Release{Context: kubeContext, Namespace: namespace, Debug: step.verbose()}
}

// helmReleaseName is the release of the environment.
func (step nativeStep) helmReleaseName() string {
	return step.getenv("taito_project") + "-" + step.getenv("taito_target_env")
}

// helmRelease sets the kube context and runs a release operation of
// internal/helm in the scope of the environment.
func (step nativeStep) helmRelease(operation string, args ...string) error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	return step.runHelm(step.helmScope(), operation, args)
}

func (step nativeStep) runHelm(release helm.Release, operation string, args []string) error {
	commands, err := release.Commands(operation, args)

	if err != nil {
		return err
	}

	for _, command := range commands {
		if err := step.run(command); err != nil {
			return err
		}
	}

	return nil
}

// helmRevert rolls the release back to the revision of the argument. The
// default revision 0 is the previous one, as in Helm 3.
func (step nativeStep) helmRevert() error {
	revision := cmp.Or(step.first(), "0")

	if _, err := strconv.ParseUint(revision, 10, 32); err != nil || len(step.args) > 1 {
		return step.usageError(
			"deployment revert[:ENV] [REVISION]  (REVISION 0, the default, is the previous revision)",
			step.args,
		)
	}

	return step.helmRelease("rollback", step.helmReleaseName(), revision)
}

// helmStop scales the deployments and stateful sets of the release to
// zero replicas. They carry the release label of the Taito charts, which
// kubernetes restart also selects. start deploys the release again, which
// restores the replicas of the chart.
func (step nativeStep) helmStop() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	release := step.helmReleaseName()
	kubeContext, namespace := kubeContextOf(step.getenv)
	step.println("Scaling the deployments and stateful sets of " + release + " to zero replicas")

	scope := kube.Scope{Context: kubeContext, Namespace: namespace}

	return step.run(scope.Tool().Command(
		"scale", "deployment,statefulset", "--selector", "release="+release, "--replicas=0",
	))
}

// helmDown deletes the release after confirmation, which CI/CD gives
// without asking.
func (step nativeStep) helmDown() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	release := step.helmReleaseName()
	step.println(
		"Deleting "+release+" helm app. This may also delete data that",
		"has been stored on a persistent volume.",
	)

	if !step.ci() && !step.confirmed("Do you really want to delete the helm app?", defaultNo) {
		return nil
	}

	step.println("Deleting... This may take a while...")
	found, err := step.helmUninstall()

	if err == nil && !found {
		step.println("Helm release " + release + " does not exist.")
	}

	return err
}

// helmDestroy deletes the release after confirmation, warning when it does
// not exist.
func (step nativeStep) helmDestroy() error {
	if !step.confirmed("Delete and purge helm release "+step.helmReleaseName(), defaultYes) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	found, err := step.helmUninstall()

	if err == nil && !found {
		step.println(
			"WARNING: Helm release " + step.helmReleaseName() + " not found. Have you ever deployed?",
		)
	}

	return err
}

// helmUninstall deletes the release and reports whether it existed. Its
// diagnostics are captured to tell a missing release from a failure.
func (step nativeStep) helmUninstall() (bool, error) {
	commands, err := step.helmScope().Commands("uninstall", []string{step.helmReleaseName()})

	if err != nil {
		return false, err
	}

	command := commands[0]
	command.Inherited = append(step.variables(), command.Inherited...)
	output, err := step.runner.Output(step.ctx, command, nil)
	step.printf("%s", output)

	switch {
	case err == nil:
		return true, nil
	case process.StderrContains(err, "release: not found"):
		return false, nil
	}

	_, _ = fmt.Fprint(step.stderr(), process.Stderr(err))

	return false, statusOf(err)
}

// helmDeployment deploys the image and labels of the arguments, or renders
// the release with --dry-run.
func (step nativeStep) helmDeployment() error {
	var labels []string

	if len(step.args) > 1 {
		labels = step.args[1:]
	}

	if step.first() == "--dry-run" {
		return step.helmDeploy("--dry-run", labels)
	}

	return step.helmDeployImage(step.first(), labels)
}

// helmDeployImage deploys image, by default taito_target_image, with the
// values files of labels. CI/CD skips the deployment when ci_exec_deploy
// is false.
func (step nativeStep) helmDeployImage(image string, labels []string) error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	if step.ci() && step.getenv("ci_exec_deploy") == "false" {
		return nil
	}

	return step.helmDeploy(cmp.Or(image, step.getenv("taito_target_image")), labels)
}

// helmDeploy installs or upgrades the release from the chart in
// scripts/helm with image. The values come from
// scripts/helm.yaml and the scripts/helm-NAME.yaml files of the
// environment, of the PR or canary prefix of the target environment, and of
// each label, rendered with the settings. With --dry-run as the image the
// release is only rendered on the client.
func (step nativeStep) helmDeploy(image string, labels []string) error {
	if image == "" {
		return step.fail("image tag not given")
	}

	scope, mode, verb := step.helmScope(), []string(nil), "Deploying"

	if image == "--dry-run" {
		if err := step.helmDryRunSupported(); err != nil {
			return err
		}

		// --debug would print the values with their secrets.
		scope.Debug, mode, verb = false, []string{"--dry-run=client", "--hide-secret"}, "Planning"
		image = cmp.Or(step.getenv("taito_target_image"), "DRY_RUN")
	} else {
		image = step.untestedImage(image)
	}

	if !directoryExists(helmChart) {
		step.println(
			"No Helm chart in " + strings.TrimPrefix(
				helmChart,
				"./",
			) + ". Skipping the Helm deployment.",
		)

		return nil
	}

	version, err := step.buildVersion()

	if err != nil {
		return err
	}

	step = step.exporting("taito_build_image_tag="+image, "taito_build_version="+version)

	rendered, err := os.MkdirTemp("", "")

	if err != nil {
		return err
	}

	defer os.RemoveAll(rendered)

	var values []string

	for _, file := range step.helmValueFiles(labels) {
		destination := filepath.Join(rendered, filepath.Base(file)+".tmp")

		if err := step.renderHelmValues(file, destination); err != nil {
			return err
		}

		values = append(values, "-f", destination)
	}

	release := step.helmReleaseName()
	step.println(verb+" "+image+" of "+release+" using Helm", "")
	vout, done := step.verboseOutput()
	_, _ = fmt.Fprint(vout, "\n\n")

	done()

	return step.runHelm(scope, "upgrade", slices.Concat(mode, []string{"--install", "--skip-crds"},
		step.helmSettings(image), strings.Fields(step.getenv("helm_deploy_options")), values,
		[]string{release, helmChart}))
}

// helmDryRunSupported checks that helm can render on the client without
// showing secrets, and that helm_deploy_options does not change the dry
// run.
func (step nativeStep) helmDryRunSupported() error {
	help, err := step.output(process.New("", "helm", "upgrade", "--help"), step.stderr())

	if err != nil {
		return err
	}

	if !strings.Contains(help, "--dry-run string") || !strings.Contains(help, "--hide-secret") {
		return step.fail("Helm dry-run requires client dry-run and --hide-secret support.")
	}

	for _, option := range strings.Fields(step.getenv("helm_deploy_options")) {
		name, _, _ := strings.Cut(option, "=")

		if option == "--" ||
			slices.Contains([]string{"--dry-run", "--hide-secret", "--debug"}, name) {
			return step.fail("helm_deploy_options conflicts with Helm dry-run: " + option)
		}
	}

	return nil
}

// helmValueFiles are the values files of the deployment in the order that
// they override each other. Only scripts/helm.yaml is required.
func (step nativeStep) helmValueFiles(labels []string) []string {
	env, target := step.getenv("taito_env"), step.getenv("taito_target_env")
	names := []string{env}

	if target != env {
		names = append(names, environmentBase(target))
	}

	for _, label := range labels {
		names = append(names, helmLabel(label))
	}

	files := []string{"scripts/helm.yaml"}

	for _, name := range names {
		// A label may name the values file of the environment or prefix.
		if file := "scripts/helm-" + name + ".yaml"; fileExists(file) &&
			!slices.Contains(files, file) {
			files = append(files, file)
		}
	}

	return files
}

// helmLabel lower-cases a label and replaces its spaces with single
// dashes.
func helmLabel(label string) string {
	label = strings.Map(func(r rune) rune {
		switch {
		case r == ' ':
			return '-'
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}

		return r
	}, label)

	for strings.Contains(label, "--") {
		label = strings.ReplaceAll(label, "--", "-")
	}

	return label
}

// renderHelmValues replaces the variable references of a values file with
// the settings, as Helm does not support environment variables. $$ stays a
// literal $.
func (step nativeStep) renderHelmValues(source, destination string) error {
	vout, done := step.verboseOutput()

	defer done()

	_, _ = fmt.Fprintf(
		vout,
		"\nHelm does not support environment variables\n-> Substituting all environment variables in %s\n",
		source,
	)
	err := render.Template(
		source,
		destination,
		render.TemplateOptions{EscapeDollar: true, Lookup: environLookup(step.environ())},
	)

	if err != nil {
		return err
	}

	_, _ = fmt.Fprint(vout, "Substitution DONE\n\n")

	return nil
}

// helmSettings sets the environment, zone, project and build values, both
// under global and at the top level. They are strings, escaped for the
// --set syntax. The build commit is known when the image is tagged with a
// commit SHA, as CI/CD does.
func (step nativeStep) helmSettings(image string) []string {
	values := [][2]string{
		{"env", step.getenv("taito_target_env")},
		{"zone.name", step.getenv("taito_zone")},
		{
			"zone.provider",
			cmp.Or(step.getenv("taito_orig_provider"), step.getenv("taito_provider")),
		},
		{"zone.providerRegion", step.getenv("taito_provider_region")},
		{"zone.providerZone", step.getenv("taito_provider_zone")},
		{"zone.namespace", step.getenv("taito_namespace")},
		{"zone.resourceNamespace", step.getenv("taito_resource_namespace")},
		{"project.name", step.getenv("taito_project")},
		{"project.company", step.getenv("taito_company")},
		{"project.family", step.getenv("taito_family")},
		{"project.application", step.getenv("taito_application")},
		{"project.suffix", step.getenv("taito_suffix")},
		{"build.imageTag", image},
		{"build.version", step.getenv("taito_build_version")},
		{"build.commit", helmCommit(image)},
	}

	var args []string

	for _, prefix := range []string{"global.", ""} {
		for _, value := range values {
			args = append(
				args,
				"--set-string",
				prefix+value[0]+"="+helmSetEscaper.Replace(value[1]),
			)
		}
	}

	return args
}

// helmSetEscaper escapes the separators of the --set syntax in a value: a
// backslash escapes the next character, commas separate values and braces
// start lists.
var helmSetEscaper = strings.NewReplacer(`\`, `\\`, `,`, `\,`, `{`, `\{`)

// commitSHA matches an abbreviated or full Git commit SHA.
var commitSHA = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// helmCommit is the commit of an image tagged with its commit SHA, and
// empty for other tags such as semantic versions.
func helmCommit(image string) string {
	if commit := strings.TrimSuffix(image, "-untested"); commitSHA.MatchString(commit) {
		return commit
	}

	return ""
}
