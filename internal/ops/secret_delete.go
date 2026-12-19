package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// DeleteSecret deletes the value of the secret with the given alias from
// its store: a Secret Manager secret with all of its versions, the key of
// a Kubernetes secret, which keeps its other keys, an AWS Secrets Manager
// secret, which AWS keeps for its recovery window, a parameter of the
// Parameter Store, or a file. A secret that has no value has nothing to
// delete.
func (providers Providers) DeleteSecret(
	ctx context.Context,
	config project.Effective,
	alias string,
) error {
	ref, err := secretRef(config, alias, "delete it")

	if err != nil {
		return err
	}

	switch {
	case ref.File != nil:
		path, err := secretFilePath(config, alias, ref.File)

		if err != nil {
			return err
		}

		providers.trace("delete secret %q at %s", alias, path)

		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("delete secret %q: %w", alias, err)
		}

		return nil
	case ref.Kubernetes != nil:
		scope, err := providers.kubernetesSecretScope(config, ref.Kubernetes)

		if err != nil {
			return err
		}

		return secret.Kubernetes{
			Scope: scope,
		}.DeleteKey(
			ctx,
			ref.Kubernetes.Name,
			ref.Kubernetes.Key,
		)
	case ref.AWS != nil:
		return providers.aws(ref.AWS).Delete(ctx, ref.AWS.Name)
	case ref.Google != nil:
		return providers.google(config, ref.Google.Project).Delete(ctx, ref.Google.Name)
	case ref.Plugin != nil:
		store, err := providers.pluginStore(config, alias, ref.Plugin)

		if err != nil {
			return err
		}

		return store.Delete(ctx, "", ref.Plugin.StoreName(alias))
	}

	return noSecretProvider(config, alias)
}

// DeleteSecretCommand returns the provider command that deletes the secret
// with the given alias, for plans, or ok false for a secret in a file,
// which no command deletes.
func (providers Providers) DeleteSecretCommand(
	config project.Effective,
	alias string,
) (command process.Command, ok bool, err error) {
	ref, err := secretRef(config, alias, "delete it")

	if err != nil {
		return process.Command{}, false, err
	}

	switch {
	case ref.File != nil:
		return process.Command{}, false, nil
	case ref.Kubernetes != nil:
		scope, err := providers.kubernetesSecretScope(config, ref.Kubernetes)

		if err != nil {
			return process.Command{}, false, err
		}

		return secret.Kubernetes{Scope: scope}.DeleteCommand(ref.Kubernetes.Name), true, nil
	case ref.AWS != nil:
		return providers.aws(ref.AWS).DeleteCommand(ref.AWS.Name), true, nil
	case ref.Google != nil:
		return providers.google(config, ref.Google.Project).
				DeleteCommand(ref.Google.Name),
			true, nil
	case ref.Plugin != nil:
		store, err := providers.pluginStore(config, alias, ref.Plugin)

		if err != nil {
			return process.Command{}, false, err
		}

		return store.Operation("delete"), true, nil
	}

	return process.Command{}, false, noSecretProvider(config, alias)
}
