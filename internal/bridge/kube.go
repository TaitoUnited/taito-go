package bridge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
	"go.yaml.in/yaml/v3"
)

// kubeProject is the Kubernetes view of a project environment: kubectl in
// its context and namespace, and the target that operations select pods of.
type kubeProject struct {
	Scope   kube.Scope
	name    string
	env     string
	target  string
	version int
	targets []string
}

// kubeScope is kubectl in the context and namespace of the environment.
// taito.yaml can name the context; otherwise it is named after the
// namespace, or after the zone outside projects.
func (step nativeStep) kubeScope() kube.Scope {
	kubeContext, namespace := kubeContextOf(step.getenv)

	return kube.Scope{
		Context:   cmp.Or(step.getenv("TAITO_GO_KUBE_CONTEXT"), kubeContext),
		Namespace: cmp.Or(step.getenv("TAITO_GO_KUBE_NAMESPACE"), namespace),
		Runner:    step.runner,
		Streams:   step.interactiveStreams(),
	}
}

// useProjectKubeContext points kubectl at the context of the environment,
// unless taito.yaml names an existing context.
func (step nativeStep) useProjectKubeContext() error {
	if step.getenv("TAITO_GO_KUBE_CONTEXT") != "" {
		return nil
	}

	return step.useKubeContext()
}

func (step nativeStep) kubeProject() (kubeProject, error) {
	version := 0

	if value := step.getenv("taito_version"); value != "" {
		parsed, err := strconv.Atoi(value)

		if err != nil {
			return kubeProject{}, fmt.Errorf("taito_version %q is not a number", value)
		}

		version = parsed
	}

	return kubeProject{
		Scope:   step.kubeScope(),
		name:    step.getenv("taito_project"),
		env:     step.getenv("taito_target_env"),
		target:  step.getenv("taito_target"),
		version: version,
		targets: strings.Fields(
			step.getenv("taito_containers") + " " + step.getenv("taito_storages"),
		),
	}, nil
}

func (project kubeProject) validate() error {
	if project.name == "" || project.env == "" || project.Scope.Context == "" ||
		project.Scope.Namespace == "" {
		return errors.New("configure a project, environment, context, and namespace for Kubernetes")
	}

	return nil
}

func (project kubeProject) run(
	ctx context.Context,
	operation string,
	args []string,
	bindAddress string,
) error {
	if err := project.validate(); err != nil {
		return err
	}

	switch operation {
	case "status":
		marker := "-" + project.env + "-"
		options, err := kube.ParseStatusOptions(args)

		if err != nil {
			return err
		}

		options.ResourceMarker = marker

		if project.version >= 1 {
			options.PodMarker = marker
			options.IncludePodDetails = true
		}

		return project.Scope.Status(ctx, options)
	case "restart":
		if project.target == "" {
			if len(args) != 0 {
				return errors.New("an instance index requires a target")
			}

			return project.Scope.DeleteReleasePods(ctx, project.name+"-"+project.env)
		}
	case "show", "edit", "scale":
		name := project.name + "-" + project.env + "-" + project.target

		if operation == "scale" && strings.Contains(project.target, "-") {
			name = project.target
		}

		if project.target == "" {
			return errors.New("select a Kubernetes deployment")
		}

		command, err := project.Scope.ControllerCommand("deployment/"+name, operation, args)

		if err != nil {
			return err
		}

		return project.Scope.Tool().RunCommand(ctx, command)
	case "forward":
		_, rest, err := workload.TakeInstance(args)

		if err != nil {
			return err
		}

		if len(rest) != 1 || len(args) != 2 {
			return errors.New("a port mapping is required for Kubernetes forwarding")
		}
	}

	request, err := kube.ParseOperation(operation, args)

	if err != nil {
		return err
	}

	return project.Scope.Run(ctx, project.workload(), request, bindAddress)
}

// databaseForward is the port-forward to the pods of the target, or to the
// proxy pods of a database instance in the db-proxy namespace without a
// target.
func (project kubeProject) databaseForward(
	ctx context.Context,
	instance, mapping, address string,
) (process.Command, error) {
	if project.target != "" {
		if err := project.validate(); err != nil {
			return process.Command{}, err
		}

		return project.Scope.PortForwardCommand(ctx, project.workload(), mapping, address)
	}

	if instance == "" {
		return process.Command{}, errors.New(
			"configure a database instance for the Kubernetes database proxy",
		)
	}

	scope := project.Scope
	scope.Namespace = "db-proxy"

	return scope.PortForwardCommand(ctx, kube.Target{
		Name:     instance,
		MatchPod: func(name string) bool { return name == instance || strings.HasPrefix(name, instance+"-") },
	}, mapping, address)
}

func (project kubeProject) workload() kube.Target {
	scope := project.name

	if project.version >= 1 {
		scope += "-" + project.env
	}

	prefix := scope + "-" + project.target

	return kube.Target{
		Name:       project.target,
		Containers: []string{project.name + "-" + project.target, project.target},
		MatchPod: func(name string) bool {
			if name == project.target && strings.HasPrefix(name, scope+"-") {
				return true
			}

			if name != prefix && !strings.HasPrefix(name, prefix+"-") {
				return false
			}

			for _, alternative := range project.targets {
				other := scope + "-" + alternative

				if len(alternative) > len(project.target) &&
					(name == other || strings.HasPrefix(name, other+"-")) {
					return false
				}
			}

			return true
		},
	}
}

// kubeContextOf returns the kube context and namespace of the environment.
// Taito names each kube context after its namespace, or after the zone
// outside projects.
func kubeContextOf(getenv func(string) string) (kubeContext, namespace string) {
	if namespace := getenv("taito_namespace"); namespace != "" {
		return namespace, namespace
	}

	return getenv("taito_zone"), "kube-system"
}

// useKubeContext points kubectl at the zone or namespace context, and
// the user of kubeUser. The context is not saved between container runs.
func (step nativeStep) useKubeContext() error {
	if err := step.require("kubernetes_cluster"); err != nil {
		return err
	}

	context, namespace := kubeContextOf(step.getenv)

	if err := step.toolTo(
		"taito_dout",
		"kubectl",
		"config",
		"set-context",
		context,
		"--namespace="+namespace,
		"--cluster="+step.getenv("kubernetes_cluster"),
		"--user="+step.kubeUser(),
	); err != nil {
		return err
	}

	return step.toolTo("taito_dout", "kubectl", "config", "use-context", context)
}

// kubeUser is the kubeconfig user of the cluster: kubernetes_admin,
// kubernetes_user, or the cluster name.
func (step nativeStep) kubeUser() string {
	return cmp.Or(
		step.getenv("kubernetes_admin"),
		step.getenv("kubernetes_user"),
		step.getenv("kubernetes_cluster"),
	)
}

// kubeconfigPath is the kubeconfig file that kubectl uses: the first file
// of KUBECONFIG, or ~/.kube/config.
func (step nativeStep) kubeconfigPath() (string, error) {
	if files := filepath.SplitList(step.getenv("KUBECONFIG")); len(files) > 0 && files[0] != "" {
		return files[0], nil
	}

	return homePath(".kube", "config")
}

// kubeconfigHasUser reports whether the kubeconfig file defines user.
func (step nativeStep) kubeconfigHasUser(user string) bool {
	config, err := step.kubeconfigPath()

	if err != nil || user == "" {
		return false
	}

	data, err := os.ReadFile(config)

	if err != nil {
		return false
	}

	type named struct {
		Name string `yaml:"name"`
	}

	var kubeconfig struct {
		Users []named `yaml:"users"`
	}

	if yaml.Unmarshal(data, &kubeconfig) != nil {
		return false
	}

	return slices.ContainsFunc(
		kubeconfig.Users,
		func(entry named) bool { return strings.EqualFold(entry.Name, user) },
	)
}

// kubectl runs kubectl with the chain environment.
func (step nativeStep) kubectl(args ...string) error {
	return step.tool("kubectl", args...)
}

// kubectlOutput returns the stdout of kubectl, discarding its errors.
func (step nativeStep) kubectlOutput(args ...string) (string, error) {
	return step.toolOutput("kubectl", args...)
}
