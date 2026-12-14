package ext

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/TaitoUnited/taito-go/internal/extprotocol"
)

// Secret store operations.
const (
	OperationRead   = "read"
	OperationWrite  = "write"
	OperationDelete = "delete"
)

// SecretRequest asks a secret store provider for an operation on a secret.
type SecretRequest struct {
	// Name is the name of the secret in the project configuration, such as
	// db.password, and Namespace the Kubernetes namespace or zone that the
	// project keeps it under. A read of NAME.METHOD asks for the method
	// that a write of NAME stored; see the package documentation.
	Name      string
	Namespace string
	// Method is how the value was made, such as random, manual or file.
	// A write gives it, and a read gives the method it expects, if any.
	Method string
	// Location is the store location of the project, such as a vault
	// path, from taito_provider_secrets_location.
	Location    string
	Project     string
	Environment string
}

// ErrNotFound tells that a secret does not exist.
var ErrNotFound = errors.New("secret not found")

// SecretStore is implemented by secret store providers. Read returns
// ErrNotFound for a missing secret, and Delete may return it.
type SecretStore interface {
	Read(ctx context.Context, request SecretRequest) ([]byte, error)
	Write(ctx context.Context, request SecretRequest, value []byte) error
	Delete(ctx context.Context, request SecretRequest) error
}

// ServeSecretStore runs the provider protocol with the operation in the
// last argument, stdin and stdout, and exits with status 1 on errors. Taito
// appends the operation to the provider command line of the manifest, which
// may give the provider arguments of its own. The context of the store is
// cancelled on SIGTERM, SIGINT or SIGHUP.
func ServeSecretStore(store SecretStore) {
	operation := lastArgument(os.Args)
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
	err := handleSecretStore(ctx, store, operation, os.Stdin, os.Stdout)

	stop()

	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

// lastArgument returns the last of args after the program name, or "".
func lastArgument(args []string) string {
	if len(args) < 2 {
		return ""
	}

	return args[len(args)-1]
}

// handleSecretStore answers one provider request.
func handleSecretStore(
	ctx context.Context,
	store SecretStore,
	operation string,
	input io.Reader,
	output io.Writer,
) error {
	var message extprotocol.SecretRequest

	if err := json.NewDecoder(input).Decode(&message); err != nil {
		return fmt.Errorf("read request: %w", err)
	}

	if message.Protocol > ProtocolVersion {
		return fmt.Errorf(
			"request protocol %d is newer than this SDK (%d)",
			message.Protocol,
			ProtocolVersion,
		)
	}

	request := SecretRequest{
		Name: message.Name, Namespace: message.Namespace, Method: message.Method,
		Location: message.Location, Project: message.Project, Environment: message.Environment,
	}

	var response extprotocol.SecretResponse

	switch operation {
	case OperationRead:
		value, err := store.Read(ctx, request)

		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}

		response.Found = err == nil

		if response.Found {
			response.Value, response.Encoding = extprotocol.EncodeValue(value)
		}
	case OperationWrite:
		value, err := extprotocol.DecodeValue(message.Value, message.Encoding)

		if err != nil {
			return fmt.Errorf("read request: %w", err)
		}

		if err := store.Write(ctx, request, value); err != nil {
			return err
		}

		response.Found = true
	case OperationDelete:
		err := store.Delete(ctx, request)

		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}

		response.Found = err == nil
	default:
		return fmt.Errorf("unknown operation %q; use read, write or delete", operation)
	}

	return json.NewEncoder(output).Encode(response)
}
