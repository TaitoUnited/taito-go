package secret

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// Kubernetes keeps secrets as Kubernetes Secrets in the namespace of Scope.
type Kubernetes struct {
	Scope kube.Scope
	// ExistingNamespace makes Write create a Secret only in a namespace that
	// exists, instead of creating the namespace too.
	ExistingNamespace bool
}

func (client Kubernetes) tool() process.Tool {
	return client.Scope.Tool()
}

// failure describes a failed kubectl call on a Secret.
func (client Kubernetes) failure(action, name string, err error) error {
	if process.StderrContains(err, "(Forbidden)") {
		return fmt.Errorf(
			"%s Kubernetes Secret %q in namespace %q: permission denied",
			action,
			name,
			client.Scope.Namespace,
		)
	}

	return fmt.Errorf(
		"%s Kubernetes Secret %q in namespace %q: %w",
		action,
		name,
		client.Scope.Namespace,
		err,
	)
}

// Read returns the data of a Secret, and whether it exists.
func (client Kubernetes) Read(ctx context.Context, name string) (map[string][]byte, bool, error) {
	tool := client.tool()
	output, err := tool.OutputCommand(ctx, client.ReadCommand(name))

	if err != nil {
		return nil, false, client.failure("read", name, err)
	}

	if len(bytes.TrimSpace(output)) == 0 {
		return nil, false, nil
	}

	var secret struct {
		Data map[string][]byte `json:"data"`
	}

	if err := json.Unmarshal(output, &secret); err != nil {
		return nil, false, fmt.Errorf(
			"decode Kubernetes Secret %q in namespace %q: %w",
			name,
			client.Scope.Namespace,
			err,
		)
	}

	return secret.Data, true, nil
}

// ReadCommand returns the kubectl command that Read runs.
func (client Kubernetes) ReadCommand(name string) process.Command {
	return client.tool().Command("get", "secret", "--ignore-not-found", "-o", "json", "--", name)
}

// Google keeps secrets in Google Secret Manager of Project.
type Google struct {
	Client  gcloud.Client
	Project string
}

func (client Google) tool() process.Tool {
	return client.Client.Tool().With("--project=" + client.Project)
}

// failure describes a failed gcloud call on a secret.
func (client Google) failure(action, id string, err error) error {
	switch {
	case process.StderrContains(err, "PERMISSION_DENIED:"):
		return fmt.Errorf(
			"%s Secret Manager secret %q in project %q: permission denied",
			action,
			id,
			client.Project,
		)
	case process.StderrContains(err, "NOT_FOUND:"):
		return fmt.Errorf(
			"%s Secret Manager secret %q in project %q: secret not found",
			action,
			id,
			client.Project,
		)
	default:
		return fmt.Errorf(
			"%s Secret Manager secret %q in project %q: %w",
			action,
			id,
			client.Project,
			err,
		)
	}
}

func googleNotFound(err error) bool {
	return process.StderrContains(err, "NOT_FOUND:")
}

// Read returns the latest version of a secret, and whether it exists.
func (client Google) Read(ctx context.Context, id string) ([]byte, bool, error) {
	tool := client.tool()
	output, err := tool.OutputCommand(ctx, client.ReadCommand(id))

	if err != nil {
		if googleNotFound(err) {
			return nil, false, nil
		}

		return nil, false, client.failure("read", id, err)
	}

	encoded := string(bytes.TrimSpace(output))
	value, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))

	if err != nil {
		return nil, false, fmt.Errorf(
			"decode Secret Manager secret %q in project %q: %w",
			id,
			client.Project,
			err,
		)
	}

	return value, true, nil
}

// ReadCommand returns the gcloud command that Read runs.
func (client Google) ReadCommand(id string) process.Command {
	return client.tool().Command(
		"secrets", "versions", "access", "latest", "--secret="+id, "--format=get(payload.data)",
	)
}
