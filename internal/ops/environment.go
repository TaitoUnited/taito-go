package ops

import (
	"fmt"
	"net"
	"strconv"
	"strings"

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

	store := ref.RemoteStore()

	if store != "" && config.Implicit {
		return project.Secret{}, EnvironmentRequired{
			Reason:  fmt.Sprintf("secret %q is stored in %s", alias, store),
			Purpose: purpose,
		}
	}

	if store != "" && inheritedByLocal(config, ref.Inherited, ref.SharedWith) {
		return project.Secret{}, InheritedByLocal{
			What:    fmt.Sprintf("secret %q is stored in %s", alias, store),
			Shared:  ref.SharedWith,
			Fix:     "give it a file entry under environments.local.secrets, or a store of its own in environments.local.secretDefaults",
			Purpose: purpose,
		}
	}

	if kube := ref.Kubernetes; kube != nil && purpose != readPurpose &&
		foreignNamespace(config, kube) {
		return project.Secret{}, fmt.Errorf(
			"secret %q is in Kubernetes namespace %q, which Taito only reads; "+
				"%s in that namespace instead",
			alias,
			kube.Namespace,
			purpose,
		)
	}

	return ref, nil
}

// readPurpose is the purpose of secretRef for a command that only reads
// the secret.
const readPurpose = "read it"

// ReadOnlyNamespace returns the Kubernetes namespace of ref when it is
// another namespace than that of the environment of config, where Taito
// only reads the secret, or "".
func ReadOnlyNamespace(config project.Effective, ref project.Secret) string {
	if ref.Kubernetes != nil && foreignNamespace(config, ref.Kubernetes) {
		return ref.Kubernetes.Namespace
	}

	return ""
}

// foreignNamespace reports whether kube is a Kubernetes secret of another
// namespace than that of the environment, which Taito only reads.
func foreignNamespace(config project.Effective, kube *project.KubernetesSecret) bool {
	return kube.Namespace != "" &&
		(config.Kubernetes == nil || kube.Namespace != config.Kubernetes.Namespace)
}

// inheritedByLocal reports whether a remote secret or database of config
// is one that local takes from the base settings, which other
// environments share.
func inheritedByLocal(config project.Effective, inherited bool, shared string) bool {
	return config.Environment == project.LocalEnvironment && inherited && shared != ""
}

// InheritedByLocal is the error of a command in local that would reach a
// remote secret or database that local inherits from the base settings
// and shares with another environment, such as the base of a migrated
// project, whose settings are those of dev: local would use the secret or
// the database of that environment. Local reaches a remote store only for
// what environments.local sets itself.
type InheritedByLocal struct {
	// What is remote, such as `secret "x" is stored in Google Secret
	// Manager`.
	What string
	// Shared names the environments that share it.
	Shared string
	// Fix tells what to set under environments.local.
	Fix string
	// Purpose is what the command does with it, such as "read it".
	Purpose string
}

func (err InheritedByLocal) Error() string {
	// The environments come first, then the patterns, such as pr-*, which
	// --env cannot name.
	first, _, _ := strings.Cut(err.Shared, ", ")
	env := "--env " + first

	if project.IsEnvironmentPattern(first) {
		env = "--env with a name that " + first + " matches"
	}

	return fmt.Sprintf(
		"%s, which local inherits from the base settings like %s does; %s, or pass %s to %s",
		err.What,
		err.Shared,
		err.Fix,
		env,
		err.Purpose,
	)
}

// CheckSecret fails like the commands that read the secret with the given
// alias would, for a plan that does not read it: the secret is not
// configured, or it is in a remote store and the command has no --env.
func CheckSecret(config project.Effective, alias string) error {
	return CheckSecretFor(config, alias, readPurpose)
}

// CheckSecretFor is CheckSecret for a command that does what purpose
// tells with the secret, such as "write it".
func CheckSecretFor(config project.Effective, alias, purpose string) error {
	_, err := secretRef(config, alias, purpose)

	return err
}

// localDatabase fails without --env for a database that the commands reach
// through a Cloud SQL or Kubernetes proxy or an SSH tunnel. A database that Taito reaches
// directly, at a remote host without a proxy, it cannot tell from a local
// one.
//
// In local, explicit or not, it also fails for a remote database that
// local inherits from the base settings and that another environment
// reaches too, such as a database at a remote host that the base of a
// migrated project, whose settings are those of dev, reaches directly.
func localDatabase(config project.Effective, alias string, db project.Database) error {
	if proxy := db.RemoteProxy(); proxy != "" && config.Implicit {
		return EnvironmentRequired{
			Reason:  fmt.Sprintf("database %q is reached through %s", alias, proxy),
			Purpose: "reach it",
		}
	}

	if db.Remote() && inheritedByLocal(config, db.Inherited, db.SharedWith) {
		host, port := db.ClientEndpoint()
		what := fmt.Sprintf(
			"database %q at %s is remote",
			alias,
			net.JoinHostPort(host, strconv.Itoa(port)),
		)

		if proxy := db.RemoteProxy(); proxy != "" {
			what = fmt.Sprintf("database %q is reached through %s", alias, proxy)
		}

		return InheritedByLocal{
			What:    what,
			Shared:  db.SharedWith,
			Fix:     "give local a database of its own under environments.local.databases",
			Purpose: "reach it",
		}
	}

	return nil
}

// remoteScope fails without --env for a provider that is remote by nature,
// such as a Kubernetes cluster, which the commands that always need --env
// check before they start. It guards the other routes to it.
func remoteScope(config project.Effective, what string) error {
	if config.Implicit {
		return EnvironmentRequired{
			Reason:  "the command uses " + what,
			Purpose: "select its environment",
		}
	}

	return nil
}
