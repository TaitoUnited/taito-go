package secret

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/TaitoUnited/taito-cli/internal/extprotocol"
	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/pkg/ext"
)

// ExtensionStore keeps secrets with an extension's provider executable,
// which speaks the provider protocol of package ext.
type ExtensionStore struct {
	// Command is the provider command line; the operation is appended.
	Command process.Command
	Runner  process.Runner
	// Location, Project and Environment are passed on in every request.
	Location, Project, Environment string
}

func (store ExtensionStore) call(ctx context.Context, operation string, request extprotocol.SecretRequest) (extprotocol.SecretResponse, error) {
	request.Protocol = ext.ProtocolVersion
	request.Location, request.Project, request.Environment = store.Location, store.Project, store.Environment
	input, err := json.Marshal(request)

	if err != nil {
		return extprotocol.SecretResponse{}, err
	}

	command := store.Command.With(operation)
	command.Stdin = bytes.NewReader(input)
	output, err := process.Use(store.Runner).Output(ctx, command, nil)

	if err != nil {
		return extprotocol.SecretResponse{}, fmt.Errorf("secret provider %s %s: %w", command.Arguments[0], operation, err)
	}

	var response extprotocol.SecretResponse

	if err := json.Unmarshal(output, &response); err != nil {
		return extprotocol.SecretResponse{}, fmt.Errorf("secret provider %s %s: invalid response: %w", command.Arguments[0], operation, err)
	}

	return response, nil
}

func (store ExtensionStore) Read(ctx context.Context, namespace, name, method string) (string, error) {
	response, err := store.call(ctx, ext.OperationRead, extprotocol.SecretRequest{Name: name, Namespace: namespace, Method: method})

	if err != nil || !response.Found {
		return "", err
	}

	data, err := extprotocol.DecodeValue(response.Value, response.Encoding)

	if err != nil {
		return "", fmt.Errorf("secret provider: value of %s: %w", name, err)
	}

	return Encode(data, method), nil
}

func (store ExtensionStore) Write(ctx context.Context, namespace, name, method string, data []byte) error {
	request := extprotocol.SecretRequest{Name: name, Namespace: namespace, Method: method}
	request.Value, request.Encoding = extprotocol.EncodeValue(data)
	_, err := store.call(ctx, ext.OperationWrite, request)

	return err
}

func (store ExtensionStore) Delete(ctx context.Context, namespace, name string) error {
	_, err := store.call(ctx, ext.OperationDelete, extprotocol.SecretRequest{Name: name, Namespace: namespace})
	return err
}
