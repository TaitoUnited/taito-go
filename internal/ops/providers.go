package ops

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cloudrun"
	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/kube"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
)

// Providers builds provider clients for a resolved configuration.
type Providers struct {
	Runner process.Runner
	// Output receives provider output that is not a command's own.
	Output io.Writer
	// LookupEnv reads password variables. It defaults to os.LookupEnv.
	LookupEnv func(string) (string, bool)
}

func (providers Providers) lookupEnv(name string) (string, bool) {
	if providers.LookupEnv != nil {
		return providers.LookupEnv(name)
	}

	return os.LookupEnv(name)
}

// Kubernetes returns the Kubernetes scope configured for config.
func (providers Providers) Kubernetes(config project.Effective) (kube.Scope, error) {
	if config.Kubernetes == nil {
		return kube.Scope{}, fmt.Errorf("configure kubernetes.context and kubernetes.namespace in %s", config.Path)
	}

	return kube.Scope{
		Context: config.Kubernetes.Context, Namespace: config.Kubernetes.Namespace,
		Directory: config.Directory, Streams: process.Terminal(providers.Output), Runner: providers.Runner,
	}, nil
}

// CloudRun returns the Cloud Run client configured for config.
func (providers Providers) CloudRun(config project.Effective) (cloudrun.Client, error) {
	if config.CloudRun == nil {
		return cloudrun.Client{}, fmt.Errorf("configure cloudRun in %s to use the host Cloud Run commands", config.Path)
	}

	return cloudrun.Client{
		Client:  gcloud.Client{Directory: config.Directory, Runner: providers.Runner, Streams: process.Terminal(providers.Output)},
		Project: config.CloudRun.Project, Region: config.CloudRun.Region,
	}, nil
}

func (providers Providers) google(config project.Effective, project string) secret.Google {
	return secret.Google{Client: gcloud.Client{Directory: config.Directory, Runner: providers.Runner}, Project: project}
}

// ReadSecret reads the secret with the given alias from its provider.
func (providers Providers) ReadSecret(ctx context.Context, config project.Effective, alias string) ([]byte, error) {
	value, found, err := providers.FindSecret(ctx, config, alias)

	if err != nil {
		return nil, err
	}

	if !found {
		return nil, fmt.Errorf("secret target %q has no value in its configured provider", alias)
	}

	return value, nil
}

// FindSecret reads the secret with the given alias from its provider, and
// tells whether it has a value there.
func (providers Providers) FindSecret(ctx context.Context, config project.Effective, alias string) ([]byte, bool, error) {
	ref, ok := config.Secrets[alias]

	if !ok {
		return nil, false, fmt.Errorf("configure secret target %q in %s", alias, config.Path)
	}

	if kube := ref.Kubernetes; kube != nil {
		scope, err := providers.Kubernetes(config)

		if err != nil {
			return nil, false, err
		}

		client := secret.Kubernetes{Scope: scope}
		values, _, err := client.Read(ctx, kube.Name)

		if err != nil {
			return nil, false, err
		}

		value, found := values[kube.Key]

		return value, found, nil
	}

	client := providers.google(config, ref.Google.Project)

	return client.Read(ctx, ref.Google.Name)
}

// SecretCommand returns the provider command that reads the secret with
// the given alias, or the one that writes it, for plans. The write command
// reads the new value on stdin.
func (providers Providers) SecretCommand(config project.Effective, alias string, write bool) (process.Command, error) {
	ref, ok := config.Secrets[alias]

	if !ok {
		return process.Command{}, fmt.Errorf("configure secret target %q in %s", alias, config.Path)
	}

	if kube := ref.Kubernetes; kube != nil {
		scope, err := providers.Kubernetes(config)

		if err != nil {
			return process.Command{}, err
		}

		client := secret.Kubernetes{Scope: scope}

		if write {
			return client.PatchCommand(kube.Name), nil
		}

		return client.ReadCommand(kube.Name), nil
	}

	if ref.Google == nil {
		return process.Command{}, fmt.Errorf("secret target %q has no provider in %s", alias, config.Path)
	}

	client := providers.google(config, ref.Google.Project)

	if write {
		return client.AddCommand(ref.Google.Name), nil
	}

	return client.ReadCommand(ref.Google.Name), nil
}

// SecretVariable reads a secret for use as an environment variable value.
func (providers Providers) SecretVariable(ctx context.Context, config project.Effective, alias string) (string, error) {
	value, err := providers.ReadSecret(ctx, config, alias)

	if err != nil {
		return "", err
	}

	text := string(value)

	if strings.ContainsRune(text, 0) {
		return "", fmt.Errorf("secret %q contains a null byte and cannot be used as an environment variable", alias)
	}

	return text, nil
}

// WriteSecret replaces the value of the secret with the given alias. With
// create it first creates a secret that its provider does not have.
func (providers Providers) WriteSecret(ctx context.Context, config project.Effective, alias string, value []byte, create bool) error {
	ref, ok := config.Secrets[alias]

	if !ok {
		return fmt.Errorf("configure secret target %q in %s", alias, config.Path)
	}

	if kube := ref.Kubernetes; kube != nil {
		scope, err := providers.Kubernetes(config)

		if err != nil {
			return err
		}

		client := secret.Kubernetes{Scope: scope, ExistingNamespace: true}

		return client.Write(ctx, kube.Name, map[string][]byte{kube.Key: value}, create)
	}

	client := providers.google(config, ref.Google.Project)

	return client.Write(ctx, ref.Google.Name, value, create)
}

// DatabaseConnection describes how to reach the database with the given
// alias. Without credentials the password is left empty.
func (providers Providers) DatabaseConnection(ctx context.Context, config project.Effective, alias string, credentials bool) (database.Connection, error) {
	db, ok := config.Databases[alias]

	if !ok {
		return database.Connection{}, fmt.Errorf("configure database target %q in %s", alias, config.Path)
	}

	connection := database.Connection{
		Directory: config.Directory, Name: db.Name, Host: db.Host, Port: strconv.Itoa(db.TCPPort()),
		Credentials: database.Credentials{User: db.ConnectionUser()},
	}

	if credentials {
		switch {
		case db.PasswordEnv != "":
			password, ok := providers.lookupEnv(db.PasswordEnv)

			if !ok {
				return database.Connection{}, fmt.Errorf("database target %q requires environment variable %s", alias, db.PasswordEnv)
			}

			connection.Password = password
		case db.PasswordSecret != "":
			value, err := providers.SecretVariable(ctx, config, db.PasswordSecret)

			if err != nil {
				return database.Connection{}, err
			}

			connection.Password = value
		}
	}

	path := func(path string) string {
		if path == "" {
			return ""
		}

		return filepath.Join(config.Directory, path)
	}

	if tls := db.MySQLTLS; tls != nil {
		connection.MySQLTLS = &database.MySQLTLS{CA: path(tls.CA), Certificate: path(tls.Certificate), Key: path(tls.Key)}
	}

	if tls := db.PostgresTLS; tls != nil {
		connection.Environment = []string{"PGSSLMODE=" + tls.Mode}

		if tls.CA != "" {
			connection.Environment = append(connection.Environment, "PGSSLROOTCERT="+path(tls.CA))
		}

		if tls.Certificate != "" {
			connection.Environment = append(connection.Environment, "PGSSLCERT="+path(tls.Certificate), "PGSSLKEY="+path(tls.Key))
		}
	}

	return connection, nil
}

func (providers Providers) DatabaseLifecycle(ctx context.Context, config project.Effective, alias, operation string, credentials bool) (process.Command, error) {
	connection, err := providers.DatabaseConnection(ctx, config, alias, credentials)

	if err != nil {
		return process.Command{}, err
	}

	db := config.Databases[alias]
	request := database.Lifecycle{
		Dialect: db.Dialect, Operation: operation, MaintenanceDatabase: db.MaintenanceDatabase,
	}

	return request.Command(connection)
}

// DatabaseProxy returns the command that forwards the database with the
// given alias to port on the loopback address, and the output line that
// marks it as ready.
func (providers Providers) DatabaseProxy(ctx context.Context, config project.Effective, alias, port string) (process.Command, string, error) {
	db, ok := config.Databases[alias]

	if !ok || db.Proxy == nil || db.Proxy.Local != nil {
		return process.Command{}, "", fmt.Errorf("configure a proxy for database target %q in %s", alias, config.Path)
	}

	if cloud := db.Proxy.CloudSQL; cloud != nil {
		proxy := database.CloudSQLProxy{
			Project: cloud.Project, Region: cloud.Region, Instance: cloud.Instance,
			Port: port, Address: database.LoopbackAddress, Directory: config.Directory,
		}

		if cloud.CredentialsFile != "" {
			proxy.CredentialsFile = filepath.Join(config.Directory, cloud.CredentialsFile)
		}

		cmd, err := proxy.Command()

		return cmd, database.CloudSQLReadyMessage, err
	}

	scope, workload, mapping, err := providers.kubernetesProxy(config, db, port)

	if err != nil {
		return process.Command{}, "", err
	}

	cmd, err := scope.PortForwardCommand(ctx, workload, mapping, database.LoopbackAddress)

	return cmd, "Forwarding from ", err
}

// KubernetesProxyPlan returns the commands of a Kubernetes database proxy
// for a plan: the pod lookup, and the port-forward with kube.PodPlaceholder
// for the pod. It runs nothing.
func (providers Providers) KubernetesProxyPlan(config project.Effective, alias, port string) ([]process.Command, error) {
	db, ok := config.Databases[alias]

	if !ok || db.Proxy == nil || db.Proxy.Kubernetes == nil {
		return nil, fmt.Errorf("configure a Kubernetes proxy for database target %q in %s", alias, config.Path)
	}

	scope, workload, mapping, err := providers.kubernetesProxy(config, db, port)

	if err != nil {
		return nil, err
	}

	return scope.PortForwardPlan(workload, mapping, database.LoopbackAddress), nil
}

// kubernetesProxy returns the scope, pod target and port mapping of the
// Kubernetes proxy of db.
func (providers Providers) kubernetesProxy(config project.Effective, db project.Database, port string) (kube.Scope, kube.Target, string, error) {
	settings := db.Proxy.Kubernetes
	scope, err := providers.Kubernetes(config)

	if err != nil {
		return kube.Scope{}, kube.Target{}, "", err
	}

	target, err := config.Kubernetes.Target(settings.Target)

	if err != nil {
		return kube.Scope{}, kube.Target{}, "", err
	}

	workload := kube.Target{Name: settings.Target, Selector: target.Selector, Container: target.Container}

	return scope, workload, port + ":" + strconv.Itoa(settings.Port), nil
}
