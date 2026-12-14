package bridge

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/aws"
	"github.com/TaitoUnited/taito-go/internal/azure"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// secretStore is the store of a secret plugin. It checks the variables that
// the store needs when it is used, like the Bash plugins did.
type secretStore struct {
	provider string
	// location is the Kubernetes context, the Google Cloud project or the
	// AWS location of the secrets.
	location string
	step     nativeStep
}

// secretProviders names the stores of the secret plugins in messages.
var secretProviders = map[string]string{ //nolint:gosec // names, not credentials
	"kubectl":        "Kubernetes",
	"docker-compose": "./secrets",
	"gcp":            "Google Cloud Platform",
	"aws-secrets":    "AWS Secrets Manager",
	"aws-ssm":        "AWS SSM Parameter Store",
	"azure":          "Azure database access token",
}

// secretProviderLabel names a secret provider in messages.
func secretProviderLabel(provider string) string {
	if label, ok := secretProviders[provider]; ok {
		return label
	}

	if _, item, ok := strings.Cut(provider, "#"+secretStoreItem); ok {
		return "secret store " + item
	}

	return provider
}

func (step nativeStep) secretStore(provider string) secretStore {
	location := step.getenv("taito_provider_secrets_location")

	if provider == "kubectl" {
		location, _ = kubeContextOf(step.getenv)
	}

	return secretStore{provider: provider, location: location, step: step}
}

// open returns the store, or an error naming the variable it lacks.
func (store secretStore) open() (secret.Store, error) {
	step := store.step
	located := func() error {
		if store.location != "" {
			return nil
		}

		variable := "taito_provider_secrets_location"

		if store.provider == "kubectl" {
			variable = "taito_namespace"
		}

		return fmt.Errorf("%s: parameter null or not set", variable)
	}
	backup := step.getenv("taito_provider_secrets_mode") == "backup"

	if strings.HasPrefix(store.provider, extensionPrefix) {
		return store.openExtensionStore()
	}

	switch store.provider {
	case "kubectl":
		return secret.KubernetesStore{Context: store.location, Runner: step.runner}, located()
	case "gcp":
		return secret.GoogleStore{
			Project: store.location,
			Runner:  step.runner,
			Backup:  backup,
		}, located()
	case "aws-secrets", "aws-ssm":
		client := aws.Client{Runner: step.runner, Region: step.getenv("taito_provider_region")}

		client.Profile, _ = aws.Profile(step.getenv)

		aws := secret.AWSStore{
			Location: store.location, Backup: backup,
			Client: secret.AWS{Client: client, SSM: store.provider == "aws-ssm"},
		}

		if step.ci() {
			aws.Fallback = "devops"
		}

		return aws, located()
	case "azure":
		return secret.AzureStore{
			Token: azure.Client{
				Runner:  step.runner,
				Streams: process.IO{Stderr: step.stderr()},
			}.DatabaseAccessToken,
		}, nil
	case "docker-compose":
		if err := step.require("taito_project_path", "taito_env"); err != nil {
			return nil, err
		}

		env := step.getenv("taito_env")
		files := secret.FileStore{
			Directory: filepath.Join(step.getenv("taito_project_path"), "secrets"),
			Env:       env,
		}

		if env != "local" && step.getenv("taito_host") != "" &&
			step.getenv("taito_host_dir") != "" {
			files.Fetch = func(ctx context.Context, name, file string) error {
				// A secret that the host does not have is left out. No pty
				// (-T), which would turn the line breaks of the value into
				// CRLF; ssh's own errors stay visible.
				remote := step.getenv("taito_host_dir") + "/secrets/" + env + "/" + name
				err := step.bash(`taito::expose_ssh_opts; ssh -T ${ssh_opts} "$1" "$2" > "$3"`,
					step.getenv("taito_host"), "cat "+process.Quote(remote)+" 2> /dev/null", file)

				if process.IsInterrupted(ctx, err) {
					return err
				}

				return nil
			}
		}

		return files, nil
	default:
		return nil, fmt.Errorf("unknown secret provider %q", store.provider)
	}
}

// opened checks secret NAME.PROPERTY and opens the store for it.
func (store secretStore) opened(name string) (secret.Store, error) {
	if _, _, err := secret.SplitName(name); err != nil {
		return nil, err
	}

	return store.open()
}

// read returns the value of secret NAME.PROPERTY in namespace.
func (store secretStore) read(namespace, name, method string) (string, error) {
	opened, err := store.opened(name)

	if err != nil {
		return "", err
	}

	return opened.Read(store.step.ctx, namespace, name, method)
}

// write stores data, the plain value or file contents, with its method.
func (store secretStore) write(namespace, name, method string, data []byte) error {
	opened, err := store.opened(name)

	if err != nil {
		return err
	}

	err = opened.Write(store.step.ctx, namespace, name, method, data)

	if errors.Is(err, secret.ErrUnsupported) {
		return fmt.Errorf(
			"saving secrets to %s is not supported",
			secretProviderLabel(store.provider),
		)
	}

	return err
}

func (store secretStore) delete(namespace, name string) error {
	opened, err := store.opened(name)

	if err != nil {
		return err
	}

	err = opened.Delete(store.step.ctx, namespace, name)

	if errors.Is(err, secret.ErrUnsupported) {
		return fmt.Errorf(
			"deleting secrets from %s is not supported",
			secretProviderLabel(store.provider),
		)
	}

	return err
}
