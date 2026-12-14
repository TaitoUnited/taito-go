package plugins

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"slices"
	"strconv"
	"time"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/extprotocol"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

// ErrStop tells that an executable output stop: the command ends
// successfully without running the rest of it.
var ErrStop = errors.New("a plugin ended the command")

// Session runs the items of plugins for one Go command.
type Session struct {
	Config project.Effective
	// Command is the Go command, such as "environment apply".
	Command string
	// Args are the arguments of the command, which executables get after
	// their own and in the context.
	Args    []string
	Runner  process.Runner
	Streams process.IO
	// Verbose and CI are the options of the context.
	Verbose, CI bool
	// ImageTag is the --image-tag of the command, which executables get
	// in TAITO_IMAGE_TAG.
	ImageTag string
	// ReadSecret reads a secret of taito.yaml for the secretEnv of an
	// executable, just before the executable runs.
	ReadSecret func(ctx context.Context, name string) (string, error)
	// WriteSecret stores a secret that an executable outputs.
	WriteSecret func(ctx context.Context, name string, value []byte) error

	// values are what the executables of the command output, by
	// PLUGIN.NAME.
	values map[string]string
}

// Invocation prepares an item. Without values, as for plans, the secrets
// of secretEnv are variables without a value, which plans show as ***.
func (session *Session) Invocation(
	item Item,
	values map[string]string,
) (extension.Invocation, error) {
	config := session.Config
	manifest := item.Plugin.Manifest
	line := item.Executable.Run

	if item.Kind == KindService {
		line = item.Service
	}

	command := process.New(config.Directory, manifest.Resolve(line)...).With(session.Args...)
	command.Environment = []string{"TAITO_EXTENSION_DIR=" + manifest.Directory}
	command.Label = item.Plugin.Name() + " " + item.Name

	if item.Kind == KindService {
		command.Environment = append(command.Environment, "TAITO_SERVICE=true")
	}

	if item.Executable.LegacyEnvironment {
		command.Inherited = session.legacyVariables(manifest)
	}

	// Like tasks and Docker Compose, executables get the variables section
	// of the environment and the TAITO_* values.
	provided := config.ProjectValues(session.ImageTag)

	for _, name := range slices.Sorted(maps.Keys(provided)) {
		command.Inherited = append(command.Inherited, name+"="+provided[name])
	}

	invocation := ext.Invocation{
		Extension: item.Plugin.Name(),
		Command:   extension.CommandName(session.Command),
		Step:      item.Name,
		Args: slices.Clone(
			session.Args,
		),
		Environment: config.Environment,
		ProjectRoot: config.Directory,
		Options:     ext.Options{Verbose: session.Verbose, CI: session.CI},
		Values:      maps.Clone(session.values),
		Settings:    item.Plugin.Settings,
	}

	if invocation.Args == nil {
		invocation.Args = []string{}
	}

	invocation.Project = config.ProjectName()

	for _, name := range slices.Sorted(maps.Keys(config.Secrets)) {
		invocation.Secrets = append(invocation.Secrets, ext.Secret{Name: name})
	}

	for _, pair := range item.Executable.SecretEnvPairs() {
		variable, name := pair[0], pair[1]
		index := slices.IndexFunc(
			invocation.Secrets,
			func(secret ext.Secret) bool { return secret.Name == name },
		)

		if index < 0 {
			return extension.Invocation{}, fmt.Errorf(
				"%s: %s: %w",
				manifest.Path,
				item.Name,
				extprotocol.UnknownSecretError(name),
			)
		}

		invocation.Secrets[index].Variable = cmp.Or(invocation.Secrets[index].Variable, variable)
		command.Secrets = append(command.Secrets, variable+"="+values[name])
	}

	invocation.Databases = Databases(config)

	return extension.Invocation{Command: command, Context: invocation}, nil
}

// Databases describes the databases of config to executables, at the
// address where the Go database commands reach them: for a database with
// a local or SSH proxy, the loopback address and the port of the proxy.
func Databases(config project.Effective) []ext.Database {
	var databases []ext.Database

	for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
		db := config.Databases[alias]
		host, port := db.ClientEndpoint()
		app := cmp.Or(db.Roles.App.User, db.ConnectionUser())
		manager := db.LifecycleUser(config.Environment)
		_, appSecret := db.Roles.App.Password()
		_, managerSecret := db.Roles.Manager.Password()

		if role, ok := db.Role(app); ok && appSecret == "" {
			_, appSecret = role.Password()
		}

		if role, ok := db.Role(manager); ok && managerSecret == "" {
			_, managerSecret = role.Password()
		}

		// The password of the user of the database commands.
		if app == db.ConnectionUser() {
			appSecret = cmp.Or(appSecret, db.PasswordSecret)
		}

		if manager == db.ConnectionUser() {
			managerSecret = cmp.Or(managerSecret, db.PasswordSecret)
		}

		databases = append(databases, ext.Database{
			Target:                alias,
			Type:                  db.Dialect,
			Name:                  db.Name,
			Host:                  host,
			Port:                  strconv.Itoa(port),
			User:                  app,
			PasswordSecret:        appSecret,
			ManagerUser:           manager,
			ManagerPasswordSecret: managerSecret,
		})
	}

	return databases
}

// legacyVariables are the taito_* variables that an executable with
// legacyEnvironment gets in a Go command: those that taito.yaml gives,
// without the Bash library, which only the compatibility runtime has.
func (session *Session) legacyVariables(manifest *extension.Manifest) []string {
	config := session.Config
	variables := map[string]string{}

	if config.Legacy != nil {
		maps.Copy(variables, config.Legacy.Variables)
		variables["taito_project"] = config.Legacy.Project
		variables["taito_organization"] = config.Legacy.Organization
	}

	// As the runtime gets it: legacy.project, or else name.
	if variables["taito_project"] == "" && config.Name != "" {
		variables["taito_project"] = config.Name
	}

	env := config.Environment

	if config.Legacy != nil && config.Legacy.Environment != "" {
		env = config.Legacy.Environment
	}

	variables["taito_env"], variables["taito_target_env"] = env, config.Environment
	variables["taito_project_path"] = config.Directory
	variables["taito_command"] = extension.CommandName(session.Command)
	variables["taito_plugin_path"] = manifest.Directory
	variables["taito_verbose"] = strconv.FormatBool(session.Verbose)
	variables["taito_quiet"] = "false"

	if session.CI {
		variables["taito_mode"] = "ci"
	}

	entries := make([]string, 0, len(variables))

	for _, name := range slices.Sorted(maps.Keys(variables)) {
		entries = append(entries, name+"="+variables[name])
	}

	return entries
}

// secretValues reads the secrets of the secretEnv of an executable.
func (session *Session) secretValues(ctx context.Context, item Item) (map[string]string, error) {
	values := map[string]string{}

	for _, pair := range item.Executable.SecretEnvPairs() {
		name := pair[1]

		if _, read := values[name]; read {
			continue
		}

		if _, declared := session.Config.Secrets[name]; !declared {
			return nil, fmt.Errorf(
				"%s: %s: %w",
				item.Plugin.Manifest.Path,
				item.Name,
				extprotocol.UnknownSecretError(name),
			)
		}

		if session.ReadSecret == nil {
			return nil, fmt.Errorf(
				"%s: %s: secret %q: %w",
				item.Plugin.Manifest.Path,
				item.Name,
				name,
				ext.ErrSecretNotFetched,
			)
		}

		value, err := session.ReadSecret(ctx, name)

		if err != nil {
			return nil, fmt.Errorf("%s: %s: %w", item.Plugin.Manifest.Path, item.Name, err)
		}

		values[name] = value
	}

	return values, nil
}

// PlanCommand is the command of an item as plans show it.
func (session *Session) PlanCommand(item Item) (process.Command, error) {
	invocation, err := session.Invocation(item, nil)

	return invocation.Command, err
}

// Describe returns the line that the plan command of an item prints, or
// "" for an item without one. The plan command runs with options.plan set
// in the context; the executable itself never runs.
func (session *Session) Describe(ctx context.Context, item Item) string {
	if len(item.Executable.Plan) == 0 {
		return ""
	}

	invocation, err := session.Invocation(item, nil)

	if err != nil {
		return err.Error()
	}

	return extension.Describe(
		ctx,
		session.Runner,
		invocation,
		append(item.Plugin.Manifest.Resolve(item.Executable.Plan), session.Args...),
	)
}

// Pending is an item whose command is prepared to run in a sequence of
// commands. Finish applies what it output after it ran.
type Pending struct {
	session  *Session
	item     Item
	prepared extension.Prepared
}

// Prepare reads the secrets of an item and prepares its command.
func (session *Session) Prepare(ctx context.Context, item Item) (*Pending, error) {
	values, err := session.secretValues(ctx, item)

	if err != nil {
		return nil, err
	}

	invocation, err := session.Invocation(item, values)

	if err != nil {
		return nil, err
	}

	prepared, err := extension.Prepare(invocation)

	if err != nil {
		return nil, err
	}

	return &Pending{session: session, item: item, prepared: prepared}, nil
}

// Command is the command to run.
func (pending *Pending) Command() process.Command { return pending.prepared.Command }

// Finish applies the outputs of the item after it ran, and removes its
// files. It returns ErrStop when the item output stop.
func (pending *Pending) Finish(ctx context.Context) error {
	defer pending.Close()

	outputs, err := pending.prepared.Outputs()

	if err != nil {
		return err
	}

	return pending.session.apply(ctx, pending.item, outputs)
}

// Close removes the files of the item.
func (pending *Pending) Close() { _ = pending.prepared.Close() }

// Run runs a hook, step or command and applies its outputs.
func (session *Session) Run(ctx context.Context, item Item) error {
	pending, err := session.Prepare(ctx, item)

	if err != nil {
		return err
	}

	if err := process.Use(session.Runner).Run(ctx, pending.Command(), session.Streams); err != nil {
		pending.Close()
		return fmt.Errorf("plugin %s %s: %w", item.Plugin.Name(), item.Name, err)
	}

	return pending.Finish(ctx)
}

// RunAll runs items in order. It stops at the first that fails or outputs
// stop.
func (session *Session) RunAll(ctx context.Context, items []Item) error {
	for _, item := range items {
		if err := session.Run(ctx, item); err != nil {
			return err
		}
	}

	return nil
}

// apply records the values that an item output, stores its secrets and
// reports stop.
func (session *Session) apply(ctx context.Context, item Item, outputs []ext.Output) error {
	stop := false

	for _, output := range outputs {
		switch output.Type {
		case ext.OutputValue:
			if session.values == nil {
				session.values = map[string]string{}
			}

			session.values[item.Plugin.Name()+"."+output.Name] = output.Value
		case ext.OutputSecret:
			if _, declared := session.Config.Secrets[output.Name]; !declared {
				return fmt.Errorf(
					"%s: %s: %w",
					item.Plugin.Manifest.Path,
					item.Name,
					extprotocol.UnknownSecretError(output.Name),
				)
			}

			if session.WriteSecret == nil {
				return fmt.Errorf(
					"%s: %s: cannot store secret %q in %s",
					item.Plugin.Manifest.Path,
					item.Name,
					output.Name,
					session.Command,
				)
			}

			if err := session.WriteSecret(ctx, output.Name, []byte(output.Value)); err != nil {
				return fmt.Errorf(
					"%s: %s: store secret %q: %w",
					item.Plugin.Manifest.Path,
					item.Name,
					output.Name,
					err,
				)
			}
		case ext.OutputStop:
			stop = true
		}
	}

	if stop {
		return ErrStop
	}

	return nil
}

// serviceGrace is how long a service has to exit after SIGTERM.
const serviceGrace = 5 * time.Second

// errServiceExited tells that a service exited before it was ready.
var errServiceExited = errors.New("exited before it was ready")

// Start starts services and waits until each is ready. The returned stop
// function stops those that started; call it when the command ends.
func (session *Session) Start(ctx context.Context, services []Item) (func(), error) {
	var started []*process.Background

	stop := func() {
		for _, service := range slices.Backward(started) {
			service.Stop(serviceGrace)
		}
	}

	for _, item := range services {
		invocation, err := session.Invocation(item, nil)

		if err != nil {
			stop()
			return func() {}, err
		}

		streams := process.IO{Stdout: session.Streams.Stderr, Stderr: session.Streams.Stderr}
		service, err := process.StartWith(session.Runner, invocation.Command, streams)

		if err != nil {
			stop()
			return func() {}, fmt.Errorf("start service %s: %w", item.Service[0], err)
		}

		started = append(started, service)

		if item.Ready == nil {
			continue
		}

		if err := WaitForPort(ctx, item.Ready, service.Done()); err != nil {
			if errors.Is(err, errServiceExited) {
				err = fmt.Errorf("%w: %w", err, service.Err())
			}

			stop()

			return func() {}, fmt.Errorf("service %s: %w", item.Service[0], err)
		}
	}

	return stop, nil
}

// WaitForPort waits until the port of a service accepts connections. It
// stops when ctx is done or the service exits.
func WaitForPort(ctx context.Context, ready *extension.Ready, done <-chan struct{}) error {
	timeout := cmp.Or(time.Duration(ready.Timeout)*time.Second, 30*time.Second)
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(ready.Port))
	deadline := time.Now().Add(timeout)
	dialer := net.Dialer{Timeout: time.Second}
	ticker := time.NewTicker(200 * time.Millisecond)

	defer ticker.Stop()

	for {
		connection, err := dialer.DialContext(ctx, "tcp", address)

		if err == nil {
			return connection.Close()
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("port %d not ready after %s", ready.Port, timeout)
		}

		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-done:
			return errServiceExited
		case <-ticker.C:
		}
	}
}
