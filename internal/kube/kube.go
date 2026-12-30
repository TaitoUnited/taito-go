package kube

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// Scope runs kubectl in one context and namespace.
type Scope struct {
	Context   string
	Namespace string
	Directory string
	Runner    process.Runner
	// Streams connect the commands that stream, such as logs and exec.
	Streams process.IO
}

type Target struct {
	Name       string
	Selector   string
	Container  string
	Containers []string
	MatchPod   func(string) bool
}

type kubePod struct {
	Metadata kubePodMetadata `json:"metadata"`
	Spec     kubePodSpec     `json:"spec"`
	Status   kubePodStatus   `json:"status"`
}

type kubePodMetadata struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	// DeletionTimestamp is set while the pod is being deleted. Its
	// phase stays Running until its containers have stopped.
	DeletionTimestamp string `json:"deletionTimestamp"`
}

type kubePodSpec struct {
	Containers []kubePodContainer `json:"containers"`
}

type kubePodContainer struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

type kubePodStatus struct {
	Phase      string                `json:"phase"`
	Conditions []kubePodCondition    `json:"conditions"`
	Containers []kubeContainerStatus `json:"containerStatuses"`
}

type kubePodCondition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
	Reason string `json:"reason"`
}

type kubeContainerStatus struct {
	State kubeContainerState `json:"state"`
}

type kubeContainerState struct {
	Waiting *struct {
		Reason string `json:"reason"`
	} `json:"waiting"`
	Terminated *struct {
		ExitCode int `json:"exitCode"`
	} `json:"terminated"`
}

type Operation struct {
	Action  string
	Index   int
	Indexed bool
	Args    []string
	// NoFollow ends the logs action after the past lines.
	NoFollow bool
}

func ParseOperation(operation string, args []string) (Operation, error) {
	index, rest, err := workload.TakeInstance(args)

	if err != nil {
		return Operation{}, err
	}

	indexSet := len(rest) != len(args)

	switch operation {
	case "forward":
		if len(rest) != 1 {
			return Operation{}, errors.New("a port mapping is required for Kubernetes forwarding")
		}

		local, remote, ok := strings.Cut(rest[0], ":")

		if !ok {
			return Operation{}, fmt.Errorf(
				"expected Kubernetes port forwarding in LOCAL:REMOTE form, got %q",
				rest[0],
			)
		}

		for _, port := range []string{local, remote} {
			if _, err := workload.ParseTCPPort(port); err != nil {
				return Operation{}, err
			}
		}
	case "copy-to", "copy-from":
		if err := workload.ValidateCopyPaths(rest); err != nil {
			return Operation{}, err
		}
	case "exec":
		if len(rest) == 0 {
			return Operation{}, errors.New("a command is required for Kubernetes exec")
		}
	case "shell", "restart":
		if len(rest) != 0 {
			return Operation{}, fmt.Errorf(
				"only an optional instance index is accepted for Kubernetes %s",
				operation,
			)
		}
	case "logs":
		if len(rest) > 1 {
			return Operation{}, errors.New(
				"only an optional instance index and container name are accepted for Kubernetes logs",
			)
		}
	default:
		return Operation{}, fmt.Errorf("unknown Kubernetes command %q", operation)
	}

	return Operation{Action: operation, Index: index, Indexed: indexSet, Args: rest}, nil
}

func (scope Scope) Run(
	ctx context.Context,
	target Target,
	request Operation,
	bindAddress string,
) error {
	operation, rest := request.Action, request.Args

	if target.Name == "" || target.Selector == "" && target.MatchPod == nil {
		return fmt.Errorf("a target is required for Kubernetes %s", operation)
	}

	pod, err := scope.selectPod(ctx, target, operation, request.Index, request.Indexed)

	if err != nil {
		return err
	}

	if operation == "restart" {
		return scope.stream(ctx, "delete", "pod", pod.Metadata.Name)
	}

	if operation == "forward" {
		return scope.stream(
			ctx,
			"port-forward",
			pod.Metadata.Name,
			rest[0],
			"--address",
			bindAddress,
		)
	}

	container := target.container(pod)

	if operation == "copy-to" || operation == "copy-from" {
		paths, err := workload.ContainerCopyArgs(operation, pod.Metadata.Name, rest, true)

		if err != nil {
			return err
		}

		args := []string{"cp", "--retries=5"}

		if container != "" {
			args = append(args, "--container", container)
		}

		return scope.stream(ctx, append(append(args, "--"), paths...)...)
	}

	if operation == "logs" {
		if len(rest) > 0 && rest[0] != "-" && rest[0] != "--" {
			container = rest[0]
		}

		if err := scope.stream(ctx, "describe", "pod", pod.Metadata.Name); err != nil {
			return err
		}

		cmd := []string{"logs", "--follow", "--tail=100", pod.Metadata.Name}

		if request.NoFollow {
			cmd = []string{"logs", "--tail=100", pod.Metadata.Name}
		}

		if container != "" {
			cmd = append(cmd, "--container", container)
		}

		return scope.stream(ctx, cmd...)
	}

	if operation == "shell" {
		rest = []string{"/bin/sh"}
	}

	cmd := []string{"exec", "--stdin"}

	if process.Interactive(scope.Streams.Stdout) {
		cmd = append(cmd, "--tty")
	}

	cmd = append(cmd, pod.Metadata.Name)

	if container != "" {
		cmd = append(cmd, "--container", container)
	}

	cmd = append(cmd, "--")

	return scope.stream(ctx, append(cmd, rest...)...)
}

// Tool returns kubectl with the context and namespace options.
func (scope Scope) Tool() process.Tool {
	return process.Tool{
		Name: "kubectl", Args: []string{"--context", scope.Context, "--namespace", scope.Namespace},
		Directory: scope.Directory, Runner: scope.Runner, Streams: scope.Streams,
	}
}

func (scope Scope) stream(ctx context.Context, args ...string) error {
	return scope.Tool().Run(ctx, args...)
}

// pods lists pods. kubectl's diagnostics are captured into the error, as
// Status lists pods concurrently with other tables.
func (scope Scope) pods(ctx context.Context, flags ...string) ([]kubePod, error) {
	var list struct {
		Items []kubePod `json:"items"`
	}

	if err := scope.Tool().
		Decode(ctx, &list, append([]string{"get", "pods", "-o", "json"}, flags...)...); err != nil {
		return nil, fmt.Errorf("list Kubernetes pods: %w", err)
	}

	return list.Items, nil
}

func (scope Scope) selectPod(
	ctx context.Context,
	target Target,
	operation string,
	index int,
	indexSet bool,
) (kubePod, error) {
	items, err := scope.pods(ctx, selectorArgs(target.Selector)...)

	if err != nil {
		return kubePod{}, err
	}

	var running, other []kubePod

	for _, pod := range items {
		if target.MatchPod != nil && !target.MatchPod(pod.Metadata.Name) {
			continue
		}

		// A pod that is being deleted, such as the old pod of a rollout,
		// is not a pod of the target any more.
		if pod.Metadata.DeletionTimestamp != "" {
			continue
		}

		if pod.healthy() {
			running = append(running, pod)
		} else {
			other = append(other, pod)
		}
	}

	order := func(left, right kubePod) int { return strings.Compare(left.Metadata.Name, right.Metadata.Name) }
	slices.SortFunc(running, order)
	slices.SortFunc(other, order)

	pods := running

	if operation == "logs" && !indexSet {
		pods = slices.Concat(other, running)
	} else if operation == "restart" || operation == "logs" {
		pods = slices.Concat(running, other)
	}

	if index >= len(pods) {
		return kubePod{}, fmt.Errorf(
			"no Kubernetes pod at index %d for target %q in namespace %q",
			index,
			target.Name,
			scope.Namespace,
		)
	}

	return pods[index], nil
}

func (pod kubePod) healthy() bool {
	if pod.Status.Phase != "Running" {
		return false
	}

	for _, container := range pod.Status.Containers {
		if waiting := container.State.Waiting; waiting != nil && waiting.Reason != "" {
			return false
		}

		// A container that failed stays terminated for a moment before
		// it waits for its next start, while the phase of the pod is
		// still Running.
		if ended := container.State.Terminated; ended != nil && ended.ExitCode != 0 {
			return false
		}
	}

	return true
}

func (target Target) container(pod kubePod) string {
	if target.Container != "" {
		return target.Container
	}

	for _, container := range pod.Spec.Containers {
		if slices.Contains(target.Containers, container.Name) {
			return container.Name
		}
	}

	if len(pod.Spec.Containers) > 0 {
		return pod.Spec.Containers[0].Name
	}

	return ""
}

func selectorArgs(selector string) []string {
	if selector == "" {
		return nil
	}

	return []string{"--selector", selector}
}

// PodNames lists the names of the pods of target in name order.
func (scope Scope) PodNames(ctx context.Context, target Target) ([]string, error) {
	items, err := scope.pods(ctx, selectorArgs(target.Selector)...)

	if err != nil {
		return nil, err
	}

	var names []string

	for _, pod := range items {
		if target.MatchPod == nil || target.MatchPod(pod.Metadata.Name) {
			names = append(names, pod.Metadata.Name)
		}
	}

	slices.Sort(names)

	return names, nil
}

// PortForwardCommand selects a pod for target and returns the long-running
// port-forward command for it.
func (scope Scope) PortForwardCommand(
	ctx context.Context,
	target Target,
	mapping, address string,
) (process.Command, error) {
	pod, err := scope.selectPod(ctx, target, "forward", 0, false)

	if err != nil {
		return process.Command{}, err
	}

	return scope.portForward(pod.Metadata.Name, mapping, address), nil
}

// PodPlaceholder stands for the name of a pod in a plan, where the pod is
// not known before the command runs.
const PodPlaceholder = "POD"

// PortForwardPlan returns the commands of PortForwardCommand for a plan,
// without running anything: the pod lookup, and the port-forward with
// PodPlaceholder for the pod that the lookup selects.
func (scope Scope) PortForwardPlan(target Target, mapping, address string) []process.Command {
	lookup := append([]string{"get", "pods", "-o", "json"}, selectorArgs(target.Selector)...)

	return []process.Command{
		scope.Tool().Command(lookup...),
		scope.portForward(PodPlaceholder, mapping, address),
	}
}

func (scope Scope) portForward(pod, mapping, address string) process.Command {
	return scope.Tool().Command("port-forward", pod, mapping, "--address", address)
}
