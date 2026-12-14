package bridge

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/extprotocol"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/pkg/ext"
)

func extensionPlan(
	manifest *extension.Manifest,
	executable func(nativeStep) extension.Executable,
) func(nativeStep) string {
	return func(run nativeStep) string {
		target := executable(run)
		invocation, err := run.extensionInvocation(manifest, "", target)

		if err != nil {
			return err.Error()
		}

		return extension.Describe(run.ctx, run.runner, invocation, manifest.Resolve(target.Plan))
	}
}

// extensionContext describes the command to an extension step.
func (step nativeStep) extensionContext(
	manifest *extension.Manifest,
	name string,
) (ext.Invocation, error) {
	context := ext.Invocation{
		Extension:   manifest.Name,
		Command:     step.getenv("taito_command"),
		Step:        name,
		Args:        slices.Clone(step.args),
		Environment: step.getenv("taito_env"),
		Target:      step.getenv("taito_target"),
		Project:     step.getenv("taito_project"),
		ProjectRoot: step.getenv("taito_project_path"),
		Options: ext.Options{
			Verbose: step.getenv("taito_verbose") == "true",
			Quiet:   step.getenv("taito_quiet") == "true",
			CI:      step.ci(),
		},
	}

	if context.Args == nil {
		context.Args = []string{}
	}

	for _, target := range strings.Fields(step.getenv("taito_databases")) {
		getenv := step.forDatabase(target).getenv
		user, secret := databaseAppUser(getenv)
		manager, managerSecret := databaseManagerUser(getenv)
		context.Databases = append(context.Databases, ext.Database{
			Target: target,
			Type:   getenv("database_type"),
			Name:   getenv("database_name"),
			Host: getenv(
				"database_host",
			),
			Port:                  getenv("database_port"),
			User:                  user,
			PasswordSecret:        secret,
			ManagerUser:           manager,
			ManagerPasswordSecret: managerSecret,
		})
	}

	values, err := extensionValues(step.getenv)
	context.Values = values

	if err != nil {
		return context, err
	}

	context.Settings, err = step.extensionSettings(manifest)

	return context, err
}

// pluginSettings are the settings of a plugin of taito.yaml and the
// manifest that declares them.
type pluginSettings struct {
	Manifest string         `json:"manifest"`
	Settings map[string]any `json:"settings"`
}

// encodeSettings encodes the settings of plugins for settingsVariable.
func encodeSettings(plugins []project.Plugin) (string, error) {
	settings := make(map[string]pluginSettings, len(plugins))

	for _, plugin := range plugins {
		settings[plugin.Name] = pluginSettings{plugin.Manifest, plugin.Settings}
	}

	data, err := json.Marshal(settings)

	return string(data), err
}

// extensionSettings returns the settings of a plugin for the environment:
// those of its entry in taito.yaml, or the defaults of its manifest.
func (step nativeStep) extensionSettings(manifest *extension.Manifest) (map[string]any, error) {
	settings := map[string]pluginSettings{}

	if data := step.getenv(settingsVariable); data != "" {
		if err := json.Unmarshal([]byte(data), &settings); err != nil {
			return nil, fmt.Errorf("read %s: %w", settingsVariable, err)
		}
	}

	if plugin, ok := settings[manifest.Name]; ok && plugin.Manifest == manifest.Path {
		return plugin.Settings, nil
	}

	return manifest.DefaultSettings(), nil
}

// extensionValues returns the values that earlier extension steps output.
func extensionValues(getenv func(string) string) (map[string]string, error) {
	values := map[string]string{}

	if data := getenv(valuesVariable); data != "" {
		if err := json.Unmarshal([]byte(data), &values); err != nil {
			return nil, fmt.Errorf("read %s: %w", valuesVariable, err)
		}
	}

	return values, nil
}

// findSecret returns the chain secret with a name.
func findSecret(secrets []chainSecret, name string) (chainSecret, bool) {
	index := slices.IndexFunc(secrets, func(s chainSecret) bool { return s.name == name })

	if index < 0 {
		return chainSecret{}, false
	}

	return secrets[index], true
}

// extensionInvocation prepares an executable. Migrated scripts with
// legacyEnvironment get the chain variables and the Bash library, with an
// empty chain so that taito::call_next does nothing.
func (step nativeStep) extensionInvocation(
	manifest *extension.Manifest,
	name string,
	executable extension.Executable,
) (extension.Invocation, error) {
	line := manifest.Resolve(executable.Run)
	command := process.New(step.getenv("taito_project_path"), line...)
	command.Environment = []string{"TAITO_EXTENSION_DIR=" + manifest.Directory}

	if executable.LegacyEnvironment {
		command = process.Bash(`exec "$@"`, line...)
		command.Directory = step.getenv("taito_project_path")
		command.Inherited = step.variables()
		command.Environment = []string{
			"taito_plugin_path=" + manifest.Directory,
			"taito_command_chain=",
			"TAITO_GO_CALL_CHAIN=",
		}
	}

	context, err := step.extensionContext(manifest, name)

	if err != nil {
		return extension.Invocation{}, err
	}

	secrets := chainSecrets(step.getenv)

	for _, secret := range secrets {
		context.Secrets = append(context.Secrets, ext.Secret{Name: secret.name})
	}

	for _, entry := range executable.SecretEnv {
		variable, name, _ := strings.Cut(entry, "=")
		found, ok := findSecret(secrets, name)

		if !ok {
			return extension.Invocation{}, extprotocol.UnknownSecretError(name)
		}

		// A secret that the command did not fetch has no variable, so that
		// taito ext secret get tells it from an empty value.
		indexed, _ := found.variable("value")

		if value, fetched := step.lookupenv(indexed); fetched {
			command.Secrets = append(command.Secrets, variable+"="+value)
		}

		// The secrets are in the order of taito_secret_names.
		context.Secrets[found.index].Variable = cmp.Or(
			context.Secrets[found.index].Variable,
			variable,
		)
	}

	command.Directory = cmp.Or(command.Directory, ".")

	return extension.Invocation{Command: command.With(step.args...), Context: context}, nil
}

// runExtension runs an executable with the step protocol and applies its
// outputs.
func (step nativeStep) runExtension(
	manifest *extension.Manifest,
	name string,
	executable extension.Executable,
) error {
	invocation, err := step.extensionInvocation(manifest, name, executable)

	if err != nil {
		return err
	}

	outputs, err := extension.Run(step.ctx, step.runner, step.streams, invocation)

	if err != nil {
		return err
	}

	return step.applyOutputs(manifest, outputs)
}

func (step nativeStep) applyOutputs(manifest *extension.Manifest, outputs []ext.Output) error {
	values, err := extensionValues(step.getenv)

	if err != nil {
		return err
	}

	secrets := chainSecrets(step.getenv)
	stop := false

	for _, output := range outputs {
		switch output.Type {
		case ext.OutputValue:
			values[manifest.Name+"."+output.Name] = output.Value
		case ext.OutputSecret:
			found, ok := findSecret(secrets, output.Name)

			if !ok {
				return extprotocol.UnknownSecretError(output.Name)
			}

			value, _ := found.variable("value")
			changed, _ := found.variable("changed")

			step.set(value, output.Value)
			step.set(changed, "true")
		case ext.OutputStop:
			stop = true
		}
	}

	if len(values) > 0 {
		data, err := json.Marshal(values)

		if err != nil {
			return err
		}

		step.set(valuesVariable, string(data))
	}

	if stop {
		return errStopChain
	}

	return nil
}

// runService starts a service, waits until it is ready, runs the rest of
// the command and stops the service.
func (step nativeStep) runService(manifest *extension.Manifest, hook extension.Hook) error {
	invocation, err := step.extensionInvocation(
		manifest,
		"",
		extension.Executable{Run: hook.Service},
	)

	if err != nil {
		return err
	}

	command := invocation.Command
	command.Environment = append(command.Environment, "TAITO_SERVICE=true")
	service, err := process.StartWith(
		step.runner,
		command,
		process.IO{Stdout: step.stderr(), Stderr: step.stderr()},
	)

	if err != nil {
		return fmt.Errorf("start service %s: %w", hook.Service[0], err)
	}

	// Runs on an interrupt too: the context of taito is then cancelled.
	defer service.Stop(serviceGrace)

	if hook.Ready != nil {
		if err := waitForPort(step.ctx, hook.Ready, service.Done()); err != nil {
			if errors.Is(err, errServiceExited) {
				err = fmt.Errorf("%w: %w", err, service.Err())
			}

			return fmt.Errorf("service %s: %w", hook.Service[0], err)
		}
	}

	return step.next(step.args)
}

// serviceGrace is how long a service has to exit after SIGTERM.
const serviceGrace = 5 * time.Second

var errServiceExited = errors.New("exited before it was ready")

// waitForPort waits until the port of a service accepts connections.
// It stops when ctx is done or the service exits.
func waitForPort(ctx context.Context, ready *extension.Ready, done <-chan struct{}) error {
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
