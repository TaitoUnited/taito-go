package bridge

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// The steps of the kubectl plugin, which runs the project on Kubernetes.

// kubeWorkload runs a pod or deployment operation of the target with the
// arguments of the command.
func kubeWorkload(operation string) nativeHandler {
	return func(step nativeStep) error {
		return step.kubeOperation(operation, step.args)
	}
}

func (step nativeStep) kubeOperation(operation string, args []string) error {
	project, err := step.kubeProject()

	if err != nil {
		return err
	}

	if err := step.useProjectKubeContext(); err != nil {
		return err
	}

	return project.run(step.ctx, operation, args, portForwardBindAddress(step.getenv))
}

// kubeForward forwards a local port to a pod of the target container.
func (step nativeStep) kubeForward() error {
	instance, local, remote, err := workload.ParseForward(step.args)

	if err != nil {
		return err
	}

	return step.kubeOperation("forward", []string{strconv.Itoa(instance), local + ":" + remote})
}

// kubeRestartApplies restarts all pods, or the pods of a container or
// storage target.
func kubeRestartApplies(step nativeStep) bool {
	return step.getenv("taito_target") == "" || step.targetOfType("container", "storage")
}

// killPods deletes the pod at the given index, or all pods of the target
// one at a time.
func (step nativeStep) killPods() error {
	if step.first() != "" {
		return step.kubeOperation("restart", step.args[:1])
	}

	project, err := step.kubeProject()

	if err != nil {
		return err
	}

	if err := project.validate(); err != nil {
		return err
	}

	if err := step.useProjectKubeContext(); err != nil {
		return err
	}

	pods, err := project.Scope.PodNames(step.ctx, project.workload())

	if err != nil {
		return err
	}

	var failures []error

	for index, pod := range pods {
		if index > 0 {
			step.println("sleeping 30 seconds...")

			if err := step.sleep(30 * time.Second); err != nil {
				return err
			}
		}

		// The other pods are deleted even when one fails.
		if err := project.Scope.Tool().Run(step.ctx, "delete", "pod", pod); err != nil {
			if process.IsInterrupted(step.ctx, err) {
				return err
			}

			failures = append(failures, err)
		}
	}

	return statusOf(errors.Join(failures...))
}

func (step nativeStep) kubeAuth() error {
	namespace := cmp.Or(step.getenv("taito_namespace"), "kube-system")
	step.println("Setting default context for Kubernetes: " + namespace)

	return step.useKubeContext()
}

// kubeDashboard opens k9s in the context of the environment.
func (step nativeStep) kubeDashboard() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	return step.tool("k9s")
}

// restartNamespacePods deletes all pods of the namespace after
// confirmation, so that they start with the changed secrets.
func (step nativeStep) restartNamespacePods() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	namespace := step.getenv("taito_namespace")

	if !step.confirmed("Restart all pods in namespace "+namespace+"?", defaultYes) {
		return nil
	}

	step.println("Restarting pods")

	return step.kubectl("delete", "--all", "pods", "--namespace="+namespace)
}

func (step nativeStep) deleteNamespace() error {
	if err := step.require("taito_namespace"); err != nil {
		return err
	}

	namespace := step.getenv("taito_namespace")

	if !step.confirmed("Delete namespace "+namespace+" from Kubernetes", defaultYes) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	// A namespace that does not exist is already deleted.
	return step.tolerated(step.kubectl("delete", "namespace", namespace))
}

// projectResourceKinds are the kinds of resources that down deletes. Pods
// go with their controllers.
var projectResourceKinds = []string{
	"Ingress",
	"Service",
	"Deployment",
	"CronJob",
	"HorizontalPodAutoscaler",
	"PersistentVolumeClaim",
	"DaemonSet",
	"ReplicaSet",
	"rc",
	"Certificate",
	"ConfigMap",
	"LimitRange",
}

// deleteProjectResources deletes the resources of the environment, and
// its secrets after a second confirmation.
func (step nativeStep) deleteProjectResources() error {
	if err := step.require("taito_project", "taito_target_env"); err != nil {
		return err
	}

	if !step.confirmed("Forcefully clean up all project resources?", defaultNo) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	for _, kind := range projectResourceKinds {
		if err := step.tolerated(step.deleteResources(kind)); err != nil {
			return err
		}
	}

	step.println("")

	if step.confirmed("Delete also secrets?", defaultNo) {
		return step.deleteResources("Secret")
	}

	return nil
}

// deleteResources deletes the resources of kind that belong to the project
// environment.
func (step nativeStep) deleteResources(kind string) error {
	step.println("Deleting all " + kind + "s")
	output, err := step.output(process.New("", "kubectl", "get", kind), step.stderr())

	if err != nil {
		return err
	}

	var names []string

	for line := range strings.Lines(output) {
		if fields := strings.Fields(line); len(fields) > 0 && step.environmentResource(fields[0]) {
			names = append(names, fields[0])
		}
	}

	if len(names) == 0 {
		return nil
	}

	return step.kubectl(append([]string{"delete", kind}, names...)...)
}

// environmentResource reports whether a resource name belongs to the
// project environment: PROJECT-ENV or PROJECT-ENV-SUFFIX, but not the
// resources of another environment such as PROJECT-ENV-eu.
func (step nativeStep) environmentResource(name string) bool {
	project, env := step.getenv("taito_project"), step.getenv("taito_target_env")

	owns := func(env string) bool {
		prefix := project + "-" + env
		return name == prefix || strings.HasPrefix(name, prefix+"-")
	}

	if !owns(env) {
		return false
	}

	for _, other := range strings.Fields(step.getenv("taito_environments")) {
		if strings.HasPrefix(other, env+"-") && owns(other) {
			return false
		}
	}

	return true
}

// certificateColumns lists TLS secrets with their cert-manager issuers.
const certificateColumns = `custom-columns=NAME:.metadata.name,NAMESPACE:.metadata.namespace,` +
	`ISSUER:.metadata.annotations.cert-manager\.io/issuer-name,ISSUER2:.metadata.annotations.certmanager\.k8s\.io/issuer-name`

// deleteCertificateSecrets deletes the confirmed Let's Encrypt certificate
// secrets so that cert-manager renews them. Each is saved to tmp first.
func (step nativeStep) deleteCertificateSecrets() error {
	if !step.confirmed(
		"Warning! This command is work in progress and it is using hardcoded parameters. Do you really want to continue",
		defaultNo,
	) {
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	args := []string{"get", "secret"}

	if step.hasArg("--all-namespaces") {
		args = append(args, "--all-namespaces")
	}

	output, err := step.output(
		process.New("", "kubectl").
			With(args...).
			With("--field-selector", "type=kubernetes.io/tls", "-o", certificateColumns),
		step.stderr(),
	)

	if err != nil {
		return err
	}

	for line := range strings.Lines(output) {
		fields := strings.Fields(line)

		if !strings.Contains(line, "letsencrypt-issuer") || len(fields) < 2 {
			continue
		}

		name, namespace := fields[0], fields[1]

		step.println("")

		if !step.confirmed("Delete secret "+name+" from namespace "+namespace, defaultNo) {
			continue
		}

		if err := step.renewCertificate(name, namespace); err != nil {
			return err
		}
	}

	return nil
}

func (step nativeStep) renewCertificate(name, namespace string) error {
	if err := os.MkdirAll("tmp", 0o755); err != nil {
		return err
	}

	backup := filepath.Join("tmp", namespace+"."+name)
	step.println("Saving secret backup to " + backup)
	secret, err := step.output(
		process.New("", "kubectl", "get", "secret", name, "--namespace", namespace, "-o", "yaml"),
		step.stderr(),
	)

	if err != nil {
		return err
	}

	if err := os.WriteFile(backup, []byte(secret), 0o600); err != nil {
		return err
	}

	if err := step.kubectl("delete", "secret", name, "--namespace", namespace); err != nil {
		return err
	}

	if err := step.sleep(3 * time.Second); err != nil {
		return err
	}

	if step.kubectl("get", "secret", name, "--namespace", namespace) != nil {
		step.println("WARNING: Certificate was not renewed automatically")
	}

	return nil
}

// kubeTop lists the CPU or memory usage of the pods of the namespace, or of
// the pods of all namespaces whose lines contain a name, highest first.
func (step nativeStep) kubeTop() error {
	resource, name := step.first(), ""

	if len(step.args) > 1 {
		name = step.args[1]
	}

	column := 1

	if resource == "mem" {
		column = 2
	}

	step.println("This may take a while...", "")

	if err := step.useKubeContext(); err != nil {
		return err
	}

	list := []string{"get", "pods", "-o", "wide", "--no-headers"}

	if name != "" {
		list = append(list, "-A")
	}

	pods, err := step.output(process.New("", "kubectl").With(list...), step.stderr())

	if err != nil {
		return err
	}

	var rows [][]string

	for line := range strings.Lines(pods) {
		fields := strings.Fields(line)

		if len(fields) < 2 || strings.Contains(line, "Evicted") ||
			strings.Contains(line, "Error") ||
			strings.Contains(line, "ContainerStatusUnknown") ||
			!strings.Contains(line, name) {
			continue
		}

		top := []string{"top", "pods", "--no-headers", fields[0]}

		if name != "" {
			top = []string{"top", "pods", "--no-headers", "--namespace", fields[0], fields[1]}
		}

		// Pods without metrics are left out.
		usage, _ := step.output(process.New("", "kubectl").With(top...), step.stderr())

		for line := range strings.Lines(usage) {
			if fields := strings.Fields(line); len(fields) > 0 {
				rows = append(rows, fields)
			}
		}
	}

	slices.SortStableFunc(rows, func(a, b []string) int {
		return cmp.Compare(leadingNumber(b, column), leadingNumber(a, column))
	})

	for _, row := range rows {
		row = append(row, "", "")
		step.printf("%-60s %-6s %-6s\n", row[0], row[1], row[2])
	}

	return nil
}

// leadingNumber is the number that a column starts with, such as 12 of
// 12m or 100 of 100Mi, like sort --numeric.
func leadingNumber(row []string, column int) float64 {
	if column >= len(row) {
		return 0
	}

	value := row[column]
	end := strings.IndexFunc(value, func(r rune) bool { return (r < '0' || r > '9') && r != '.' })

	if end >= 0 {
		value = value[:end]
	}

	number, _ := strconv.ParseFloat(value, 64)

	return number
}

// podReadiness lists the readiness of the containers of each pod.
const podReadiness = "custom-columns=READY:status.containerStatuses[*].ready," +
	"TERMINATED:status.containerStatuses[*].state.terminated.reason,NAME:metadata.name,KIND:.metadata.ownerReferences[0].kind"

var podFailure = regexp.MustCompile(`BackOff|Error|Init`)

// podsNotReady reports whether a pod of the environment, other than a
// completed job, has a container that is not ready and whose line matches
// status when it is set. A failure to list the pods is an error, not
// readiness.
func (step nativeStep) podsNotReady(status *regexp.Regexp) (bool, error) {
	output, err := step.output(
		process.New("", "kubectl", "get", "pods", "-o", podReadiness),
		step.stderr(),
	)

	if err != nil {
		return false, fmt.Errorf("check the status of the pods: %w", err)
	}

	marker := "-" + step.getenv("taito_target_env") + "-"

	for line := range strings.Lines(output) {
		if strings.Contains(line, marker) && !strings.Contains(line, "Completed") &&
			!strings.Contains(line, "Job") &&
			strings.Contains(line, "false") &&
			(status == nil || status.MatchString(line)) {
			return true, nil
		}
	}

	return false, nil
}

// defaultPodWait is how long waitForPods waits for the containers to
// become ready unless ci_deploy_wait sets the seconds.
const defaultPodWait = 30 * time.Minute

// podWait is how long waitForPods waits for the containers to become ready.
func (step nativeStep) podWait() time.Duration {
	if seconds, err := strconv.Atoi(step.getenv("ci_deploy_wait")); err == nil && seconds > 0 {
		return time.Duration(seconds) * time.Second
	}

	return defaultPodWait
}

// printEnvironmentPods prints the pods of the environment.
func (step nativeStep) printEnvironmentPods() {
	output, _ := step.kubectlOutput("get", "pods")
	marker := "-" + step.getenv("taito_target_env") + "-"

	for line := range strings.Lines(output) {
		if strings.Contains(line, marker) {
			step.printf("%s", line)
		}
	}
}

// waitForPods waits until the containers of the environment are ready, and
// fails when some of them keep failing.
func (step nativeStep) waitForPods() error {
	step.println("Checking application status")

	if err := step.useKubeContext(); err != nil {
		return err
	}

	env := step.getenv("taito_target_env")
	limit := step.podWait()

	for waited := time.Duration(0); ; waited += 3 * time.Second {
		waiting, err := step.podsNotReady(nil)

		if err == nil && !waiting {
			if err := step.sleep(2 * time.Second); err != nil {
				return err
			}

			waiting, err = step.podsNotReady(nil)
		}

		if err != nil {
			return err
		}

		if !waiting {
			break
		}

		if waited >= limit {
			step.println(fmt.Sprintf("ERROR: The containers were not ready after %s", limit), "")
			step.printEnvironmentPods()

			return ExitStatus(1)
		}

		step.println(
			"Waiting until all containers have been deployed",
			"",
			"TIP: If this takes a long time, perhaps you have forgotten to set value of some",
			"newly added secret? You can investigate more with '"+commandName()+" status:"+env+"',",
			"'"+commandName()+" logs:TARGET:"+env+"', and '"+commandName()+" open logs:"+env+"' commands.",
			"",
		)
		step.printEnvironmentPods()
		step.println("")

		if err := step.sleep(3 * time.Second); err != nil {
			return err
		}
	}

	// Wait even longer in case of a temporary error.
	failing, err := step.podsNotReady(podFailure)

	for attempt := 0; err == nil && failing && attempt < 8; attempt++ {
		step.println("Some errors during deployment:", "")
		step.printEnvironmentPods()
		step.println("", "Waiting errors to resolve...")

		if err := step.sleep(15 * time.Second); err != nil {
			return err
		}

		failing, err = step.podsNotReady(podFailure)
	}

	if err != nil {
		return err
	}

	if failing {
		step.println("ERROR: Some of the containers failed to start", "")
		step.printEnvironmentPods()

		return ExitStatus(1)
	}

	step.println("")
	step.printEnvironmentPods()

	return nil
}

// ensureProjectNamespace creates the namespace of the environment before
// env apply.
func (step nativeStep) ensureProjectNamespace() error {
	if err := step.require("taito_namespace"); err != nil {
		return err
	}

	namespace := step.getenv("taito_namespace")
	step.title()
	step.println("Ensuring Kubernetes namespace exists: " + namespace)

	if err := step.useKubeContext(); err != nil {
		return err
	}

	if err := step.ensureNamespace(namespace, true); err != nil {
		return err
	}

	return step.useKubeContext()
}
