package secret

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Write updates only the supplied keys. Existing Secret types and unrelated
// data are preserved by the merge patch.
func (client Kubernetes) Write(
	ctx context.Context,
	name string,
	values map[string][]byte,
	create bool,
) error {
	if create {
		_, found, err := client.Read(ctx, name)

		if err != nil {
			return err
		}

		if !found {
			return client.create(ctx, name, values)
		}
	}

	if err := client.patch(ctx, name, values); err != nil {
		return client.failure("update", name, err)
	}

	return nil
}

// patch merges data into the data of a Secret. A nil value removes a key.
func (client Kubernetes) patch(ctx context.Context, name string, data any) error {
	payload, err := json.Marshal(map[string]any{"data": data})

	if err != nil {
		return err
	}

	patch := client.PatchCommand(name)
	patch.Stdin = bytes.NewReader(payload)
	_, err = client.tool().OutputCommand(ctx, patch)

	return err
}

// PatchCommand returns the kubectl command that updates the data of a
// Secret. It reads the patch on stdin.
func (client Kubernetes) PatchCommand(name string) process.Command {
	return client.tool().
		Command("patch", "secret", "--type=merge", "--patch-file=/dev/stdin", "--", name)
}

func (client Kubernetes) create(ctx context.Context, name string, values map[string][]byte) error {
	tool := client.tool()
	// Compatibility rotation can create secrets in an alternate namespace.
	// Keep the existing default service account hardening for newly created namespaces.
	if !client.ExistingNamespace {
		_, err := tool.Output(ctx, "create", "namespace", "--", client.Scope.Namespace)

		switch {
		case process.IsInterrupted(ctx, err):
			return err
		case err == nil:
			if err := client.restrictServiceAccount(ctx); err != nil {
				return err
			}
		}
	}

	payload, err := json.Marshal(struct {
		APIVersion string            `json:"apiVersion"`
		Kind       string            `json:"kind"`
		Metadata   map[string]string `json:"metadata"`
		Data       map[string][]byte `json:"data"`
	}{"v1", "Secret", map[string]string{"name": name, "namespace": client.Scope.Namespace}, values})

	if err != nil {
		return err
	}

	create := tool.Command("create", "--filename=-")
	create.Stdin = bytes.NewReader(payload)
	_, err = tool.OutputCommand(ctx, create)

	switch {
	case err == nil:
		return nil
	case process.StderrContains(err, "(AlreadyExists)"):
		return client.Write(ctx, name, values, false)
	default:
		return client.failure("create", name, err)
	}
}

// restrictServiceAccount stops the default service account of a new
// namespace from mounting its token. The account appears shortly after the
// namespace, so a missing one is waited for.
func (client Kubernetes) restrictServiceAccount(ctx context.Context) error {
	for attempt := 1; ; attempt++ {
		_, err := client.tool().Output(ctx, "patch", "serviceaccount", "default", "--type=merge",
			"--patch", `{"automountServiceAccountToken":false}`)

		if err == nil {
			return nil
		}

		if attempt == serviceAccountAttempts || !process.StderrContains(err, "(NotFound)") ||
			process.IsInterrupted(ctx, err) {
			return fmt.Errorf(
				"restrict the default service account of namespace %q: %w",
				client.Scope.Namespace,
				err,
			)
		}

		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-time.After(serviceAccountRetryDelay):
		}
	}
}

// How long restrictServiceAccount waits for the default service account.
var (
	serviceAccountAttempts   = 10
	serviceAccountRetryDelay = 200 * time.Millisecond
)

// DeleteKey removes key from a Secret and keeps its other data, which
// other secrets of taito.yaml may hold. A missing Secret has nothing to
// delete.
func (client Kubernetes) DeleteKey(ctx context.Context, name, key string) error {
	if err := client.deleteKeys(ctx, name, key); err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}

	return nil
}

// DeleteCommand returns the command that removes keys from a Secret, for
// plans. It reads the patch on stdin.
func (client Kubernetes) DeleteCommand(name string) process.Command {
	return client.PatchCommand(name)
}

// DeleteCommand returns the gcloud command that deletes a secret, for
// plans.
func (client Google) DeleteCommand(id string) process.Command {
	return client.tool().Command("secrets", "delete", id, "--quiet")
}

// deleteKeys removes keys from a Secret and keeps its other data. It
// returns ErrNotFound when the Secret does not exist.
func (client Kubernetes) deleteKeys(ctx context.Context, name string, keys ...string) error {
	data := make(map[string]any, len(keys))

	for _, key := range keys {
		data[key] = nil
	}

	err := client.patch(ctx, name, data)

	switch {
	case err == nil:
		return nil
	case process.StderrContains(err, "(NotFound)"):
		return fmt.Errorf(
			"delete keys of Kubernetes Secret %q in namespace %q: %w",
			name,
			client.Scope.Namespace,
			ErrNotFound,
		)
	default:
		return client.failure("delete keys of", name, err)
	}
}

// Write adds a version to a Secret Manager secret, creating the secret
// first when create is set and it does not exist.
func (client Google) Write(ctx context.Context, id string, data []byte, create bool) error {
	if id == "" || strings.HasPrefix(id, "-") {
		return fmt.Errorf("invalid Secret Manager secret name %q", id)
	}

	tool := client.tool()
	run := func(args ...string) error {
		command := tool.Command(args...)
		command.Stdin = bytes.NewReader(data)
		_, err := tool.OutputCommand(ctx, command)

		return err
	}
	add := func() error { return run(client.addArguments(id)...) }
	err := add()

	if create && googleNotFound(err) {
		err = run("secrets", "create", id, "--replication-policy=automatic", "--data-file=-")

		if process.StderrContains(err, "ALREADY_EXISTS:") {
			err = add()
		}
	}

	if err != nil {
		return client.failure("write", id, err)
	}

	return nil
}

func (Google) addArguments(id string) []string {
	return []string{"secrets", "versions", "add", id, "--data-file=-"}
}

// AddCommand returns the gcloud command that adds a version to a secret. It
// reads the value on stdin.
func (client Google) AddCommand(id string) process.Command {
	return client.tool().Command(client.addArguments(id)...)
}

// Delete deletes a Secret Manager secret with all of its versions.
func (client Google) Delete(ctx context.Context, id string) error {
	if id == "" || strings.HasPrefix(id, "-") {
		return fmt.Errorf("invalid Secret Manager secret name %q", id)
	}

	_, err := client.tool().Output(ctx, "secrets", "delete", id, "--quiet")

	if err == nil || googleNotFound(err) {
		return nil
	}

	return client.failure("delete", id, err)
}
