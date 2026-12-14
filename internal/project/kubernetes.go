package project

import (
	"errors"
	"fmt"
	"strings"
)

// Kubernetes selects the cluster, namespace and workloads of a project.
type Kubernetes struct {
	// Context is the kubectl context of the cluster.
	Context string `yaml:"context" schema:"required"`
	// Namespace is the Kubernetes namespace of the project.
	Namespace string `yaml:"namespace" schema:"required,pattern=dnsLabel,maxLength=63"`
	// Selector is a label selector that `taito-go kubernetes status` lists, and
	// that is added to the selector of every target.
	Selector string `yaml:"selector"`
	// Targets are the workloads that the `taito-go kubernetes` commands
	// address, by target name.
	Targets map[string]KubernetesTarget `yaml:"targets" schema:"keys=name"`
}

// KubernetesTarget is a workload that the `taito-go kubernetes` commands address.
type KubernetesTarget struct {
	// Selector is the label selector of the pods of the target.
	Selector string `yaml:"selector" schema:"required"`
	// Container is the container of the pod that commands run in.
	Container string `yaml:"container" schema:"pattern=name" default:"the default container of the pod"`
	// Controller is the controller of the pods, which `taito-go kubernetes
	// show`, `edit`, `scale` and `wait` address.
	Controller string `yaml:"controller" schema:"pattern=controller"`
}

func (config *Kubernetes) validate() error {
	if config == nil {
		return nil
	}

	var problems []error

	if strings.TrimSpace(config.Context) == "" {
		problems = append(
			problems,
			entry(errors.New("kubernetes requires a context"), "kubernetes"),
		)
	}

	if !validDNSLabel(config.Namespace, 63) {
		problem := fmt.Errorf(
			"kubernetes.namespace %q must be a lowercase DNS label of up to 63 characters",
			config.Namespace,
		)
		problems = append(problems, entry(problem, "kubernetes", "namespace"))
	}

	problems = append(
		problems,
		validateEach(
			config.Targets,
			"Kubernetes target",
			[]string{"kubernetes", "targets"},
			KubernetesTarget.validate,
		),
	)

	return errors.Join(problems...)
}

func (target KubernetesTarget) validate(name string) error {
	if strings.TrimSpace(target.Selector) == "" {
		return fmt.Errorf("kubernetes.targets entry %q requires a label selector", name)
	}

	if target.Container != "" && !ValidName(target.Container) {
		return fmt.Errorf("kubernetes.targets entry %q has an invalid container name", name)
	}

	if target.Controller != "" {
		kind, resource, _ := strings.Cut(target.Controller, "/")

		if !ValidName(resource) ||
			kind != "deployment" && kind != "statefulset" && kind != "daemonset" {
			return fmt.Errorf(
				"kubernetes.targets entry %q needs a controller in deployment/NAME, statefulset/NAME, or daemonset/NAME form",
				name,
			)
		}
	}

	return nil
}

func (config Kubernetes) Target(name string) (KubernetesTarget, error) {
	target, ok := config.Targets[name]

	if !ok {
		return KubernetesTarget{}, fmt.Errorf("kubernetes target %q is not configured", name)
	}

	target.Selector = strings.TrimSpace(target.Selector)

	if selector := strings.TrimSpace(config.Selector); selector != "" {
		target.Selector = selector + "," + target.Selector
	}

	return target, nil
}
