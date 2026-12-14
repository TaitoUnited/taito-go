package kube

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func (scope Scope) ControllerCommand(
	controller, action string,
	options []string,
) (process.Command, error) {
	kind, name, ok := strings.Cut(controller, "/")

	if !ok || name == "" || strings.HasPrefix(name, "-") || strings.ContainsAny(name, "/ \r\n\t") {
		return process.Command{}, fmt.Errorf("select a Kubernetes controller for %s", action)
	}

	switch kind {
	case "deployment", "statefulset", "daemonset":
	default:
		return process.Command{}, fmt.Errorf("unsupported Kubernetes controller kind %q", kind)
	}

	var argv []string

	switch action {
	case "show":
		if len(options) == 0 {
			argv = []string{"get", controller, "-o", "yaml"}
		}
	case "edit":
		if len(options) == 0 {
			argv = []string{"edit", controller}
		}
	case "scale":
		if kind == "daemonset" {
			return process.Command{}, fmt.Errorf(
				"select a Kubernetes Deployment or StatefulSet to scale",
			)
		}

		if len(options) == 1 {
			replicas, err := strconv.ParseUint(options[0], 10, 31)

			if err != nil {
				return process.Command{}, fmt.Errorf("invalid replica count %q", options[0])
			}

			argv = []string{"scale", "--replicas=" + strconv.FormatUint(replicas, 10), controller}
		}
	case "wait":
		timeout := 2 * time.Minute

		if len(options) == 1 {
			var err error

			timeout, err = time.ParseDuration(options[0])

			if err != nil || timeout <= 0 {
				return process.Command{}, fmt.Errorf(
					"invalid Kubernetes rollout timeout %q",
					options[0],
				)
			}
		}

		if len(options) <= 1 {
			argv = []string{"rollout", "status", controller, "--timeout=" + timeout.String()}
		}
	}

	if len(argv) == 0 {
		return process.Command{}, fmt.Errorf("invalid arguments for Kubernetes %s", action)
	}

	return scope.Tool().Command(argv...), nil
}
