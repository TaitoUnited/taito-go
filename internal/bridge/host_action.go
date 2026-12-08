package bridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/TaitoUnited/taito-cli/internal/git"
	"github.com/TaitoUnited/taito-cli/internal/process"
)

type branchAction struct {
	Kind   string     `json:"kind"`
	Branch git.Branch `json:"branch"`
}

// queueHostAction queues action for the host, which runs it after the
// container exits.
func queueHostAction(getenv func(string) string, action any) error {
	host := getenv("taito_go_host_executable")
	queue := getenv("taito_run_fg")

	if host == "" || queue == "" {
		return errors.New("a Go launcher and foreground request file are required for host actions")
	}

	payload, err := json.Marshal(action)

	if err != nil {
		return err
	}

	// The legacy foreground log also carries requests from Bash plugins.
	// Keep their order, but transport Go requests as data in a fixed call.
	file, err := os.OpenFile(queue, os.O_APPEND|os.O_WRONLY, 0)

	if err != nil {
		return fmt.Errorf("open host request queue: %w", err)
	}

	_, writeErr := fmt.Fprintf(file, "%s %s '%s'\n", singleQuote(host), HostActionCommand, base64.StdEncoding.EncodeToString(payload))

	return errors.Join(writeErr, file.Close())
}

// RunHostAction implements HostActionCommand: it runs a request that the
// tools container queued for the host.
func RunHostAction(ctx context.Context, runner process.Runner, streams process.IO, args []string) error {
	if len(args) != 1 {
		return errors.New("expected one encoded host request")
	}

	payload, err := base64.StdEncoding.DecodeString(args[0])

	if err != nil {
		return fmt.Errorf("decode host request: %w", err)
	}

	var action struct {
		Kind string `json:"kind"`
	}

	if err := json.Unmarshal(payload, &action); err != nil {
		return fmt.Errorf("read host request: %w", err)
	}

	switch action.Kind {
	case "git-branch":
		var action branchAction

		if err := json.Unmarshal(payload, &action); err != nil {
			return fmt.Errorf("read Git branch request: %w", err)
		}

		return git.Repository{Runner: runner, Streams: streams}.Checkout(ctx, action.Branch)
	case "compose", "":
		// Runners before contract version 1 sent Compose requests without
		// a kind. Drop "" once no deployed image predates version 1.
		var action composeAction

		if err := json.Unmarshal(payload, &action); err != nil {
			return fmt.Errorf("read Compose host request: %w", err)
		}

		request := action.request()
		request.Runner, request.Streams = runner, streams

		return request.Run(ctx)
	default:
		return fmt.Errorf("unknown host request kind %q", action.Kind)
	}
}
