package ops

import (
	"fmt"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// EnvironmentRequired is the error of a command without --env that would
// reach a remote provider. A command that names no environment runs in
// local, and never reaches one.
type EnvironmentRequired struct {
	// Reason tells what is remote, such as `secret "x" is stored in Google
	// Secret Manager`.
	Reason string
	// Purpose is what --env is for, such as "read it".
	Purpose string
}

func (err EnvironmentRequired) Error() string {
	return fmt.Sprintf("%s; pass --env to %s", err.Reason, err.Purpose)
}

// secretRef returns the configuration of the secret with the given alias.
// Without --env it fails for a secret in a remote store; purpose tells
// what the command does with the secret, such as "read it".
func secretRef(config project.Effective, alias, purpose string) (project.Secret, error) {
	ref, ok := config.Secrets[alias]

	if !ok {
		return project.Secret{}, fmt.Errorf("configure secret target %q in %s", alias, config.Path)
	}

	if store := ref.RemoteStore(); store != "" && config.Implicit {
		return project.Secret{}, EnvironmentRequired{Reason: fmt.Sprintf("secret %q is stored in %s", alias, store), Purpose: purpose}
	}

	return ref, nil
}

// CheckSecret fails like the commands that read the secret with the given
// alias would, for a plan that does not read it: the secret is not
// configured, or it is in a remote store and the command has no --env.
func CheckSecret(config project.Effective, alias string) error {
	_, err := secretRef(config, alias, "read it")

	return err
}

// localDatabase fails without --env for a database that the commands reach
// through a Cloud SQL or Kubernetes proxy or an SSH tunnel. A database that Taito reaches
// directly, at a remote host without a proxy, it cannot tell from a local
// one.
func localDatabase(config project.Effective, alias string, db project.Database) error {
	if proxy := db.RemoteProxy(); proxy != "" && config.Implicit {
		return EnvironmentRequired{Reason: fmt.Sprintf("database %q is reached through %s", alias, proxy), Purpose: "reach it"}
	}

	return nil
}

// remoteScope fails without --env for a provider that is remote by nature,
// such as a Kubernetes cluster, which the commands that always need --env
// check before they start. It guards the other routes to it.
func remoteScope(config project.Effective, what string) error {
	if config.Implicit {
		return EnvironmentRequired{Reason: "the command uses " + what, Purpose: "select its environment"}
	}

	return nil
}
