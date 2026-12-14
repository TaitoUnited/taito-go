package bridge

import (
	"fmt"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

type composeAction struct {
	Kind    string   `json:"kind"`
	Action  string   `json:"action"`
	Service string   `json:"service,omitempty"`
	Prod    bool     `json:"prod,omitempty"`
	Clean   bool     `json:"clean,omitempty"`
	Detach  bool     `json:"detach,omitempty"`
	Index   int      `json:"index,omitempty"`
	Command []string `json:"command,omitempty"`
}

// composeActionFromEnv builds a Compose request from the operation and the
// arguments of a step and the project settings.
func composeActionFromEnv(getenv func(string) string, args []string) (composeAction, error) {
	action := composeAction{Kind: "compose", Action: args[0]}

	if target := getenv("taito_target"); target != "" && action.Action != "down" {
		action.Service = composeService(getenv, target)
	}

	switch action.Action {
	case "exec", "logs", "copy-to", "copy-from":
		index, command, err := workload.TakeInstance(args[1:])

		if err != nil {
			return composeAction{}, err
		}

		action.Index, action.Command = index, command
	case "run":
		_, command, err := workload.TakeInstance(args[1:])

		if err != nil {
			return composeAction{}, err
		}

		action.Command = command
	case "shell":
		action.Action = "exec"
		action.Command = []string{"/bin/sh"}
	default:
		for _, option := range args[1:] {
			switch option {
			case "--prod":
				action.Prod = true
			case "--clean":
				action.Clean = true
			case "-b", "--background":
				action.Detach = true
			default:
				return composeAction{}, fmt.Errorf("unknown Compose option %q", option)
			}
		}
	}

	if action.Service == "" && (action.Action == "start" || action.Action == "restart") &&
		getenv("taito_target_env") != "local" {
		action.Detach = true
	}

	return action, nil
}

// composeService is the Compose service of target: the target prefixed
// with the project, and with the environment outside local.
func composeService(getenv func(string) string, target string) string {
	project := getenv("taito_project")

	if strings.HasPrefix(target, project+"-") {
		return target
	}

	if env := getenv("taito_env"); env != "local" {
		return project + "-" + env + "-" + target
	}

	return project + "-" + target
}

func (action composeAction) request() compose.Request {
	request := compose.Request{
		KeepContainer: action.Action == "run",
		Project:       compose.Project{Files: []string{"docker-compose.yaml"}},
		Action:        action.Action,
		Service:       action.Service,
		Index:         action.Index,
		Command:       action.Command,
		Clean:         action.Clean,
		Detach:        action.Detach,
		RemoveVolumes: true,
	}

	if action.Action == "start" || action.Action == "restart" {
		request.Dockerfile = "Dockerfile"

		if action.Prod {
			request.Dockerfile = "Dockerfile.build"
		}
	}

	return request
}
