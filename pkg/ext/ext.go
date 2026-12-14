// Package ext is the Go SDK for Taito CLI extensions.
//
// An extension step is an executable. Taito runs it with two environment
// variables:
//
//   - TAITO_CONTEXT names a JSON file that describes the command
//     (Invocation).
//   - TAITO_OUTPUT names a file that the step appends JSON lines to
//     (Output): values for later steps, secret values for the secret
//     store, and stop to end the command successfully.
//
// Exit status 0 continues the command; any other status fails it. When the
// command is cancelled, taito passes SIGTERM, SIGHUP or a SIGINT that did
// not come from the terminal on to the step, and the terminal delivers
// Ctrl-C to it directly; Run turns each of them into the cancellation of
// the step's context. Steps written in other languages follow the same
// protocol, and can use the helper commands of 'taito-go ext' for prompts and
// output.
//
// # Secret store providers
//
// A secret store provider is an executable that gets an operation (read,
// write or delete) as its last argument, after any arguments that the
// manifest gives it, and a request as JSON on stdin:
//
//	{"protocol": 1, "name": "db.password", "namespace": "app-dev",
//	 "method": "random", "location": "...", "project": "app",
//	 "environment": "dev", "value": "...", "encoding": "base64"}
//
// It answers with JSON on stdout: {"value": "...", "encoding": "base64",
// "found": true}. Found tells whether a read or delete found the secret; a
// write answers true. Values that are not UTF-8 text are base64-encoded
// and marked with "encoding": "base64". Errors go to stderr with a non-zero
// exit status.
//
// A provider keeps the method of each value: a write of NAME stores its
// method, and taito reads it back as the secret NAME.METHOD, which the
// provider answers with the method as the value, or as not found. Without
// it taito assumes the default method of the secret, so a file secret
// would come back as text.
//
// ServeSecretStore implements the protocol for a SecretStore.
//
// Package exttest runs steps in unit tests.
package ext

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/TaitoUnited/taito-go/internal/extprotocol"
)

// ProtocolVersion is the version of the step and provider protocols. Newer
// versions add fields, which older readers ignore; a breaking change
// raises it.
const ProtocolVersion = 1

// Environment variables of the step protocol.
const (
	ContextVariable = "TAITO_CONTEXT"
	OutputVariable  = "TAITO_OUTPUT"
)

// Invocation describes the command that runs a step. It is the content of
// the context file.
type Invocation struct {
	Protocol int `json:"protocol"`
	// Extension is the name of the extension plugin.
	Extension string `json:"extension"`
	// Command is the command, such as env-apply, and Step the name of the
	// step in it.
	Command string   `json:"command"`
	Step    string   `json:"step,omitempty"`
	Args    []string `json:"args"`
	// Environment is the target environment, such as dev, and Target the
	// command target, such as a service name.
	Environment string  `json:"environment,omitempty"`
	Target      string  `json:"target,omitempty"`
	Project     string  `json:"project,omitempty"`
	ProjectRoot string  `json:"projectRoot,omitempty"`
	Options     Options `json:"options"`
	// Values holds the values that earlier steps output, by
	// EXTENSION.NAME.
	Values map[string]string `json:"values,omitempty"`
	// Secrets lists the secrets of the project configuration. Their values
	// are never in the context: a step gets them as environment variables
	// that it declares in secretEnv.
	Secrets []Secret `json:"secrets,omitempty"`
	// Databases are the connection settings of the project databases,
	// without passwords.
	Databases []Database `json:"databases,omitempty"`
	// Settings holds the settings that the manifest declares, as the
	// project gives them in taito.yaml for the environment, defaults
	// included. They are decoded from JSON: a string is a string, a number
	// a float64, a boolean a bool and a list a []any of strings. The
	// typed accessors, such as StringSetting, convert them.
	Settings map[string]any `json:"settings,omitempty"`
}

// Setting returns a setting of the plugin.
func (invocation *Invocation) Setting(name string) (any, bool) {
	value, ok := invocation.Settings[name]
	return value, ok
}

// StringSetting returns a setting of type string, or an empty string when it
// is not set.
func (invocation *Invocation) StringSetting(name string) string {
	value, _ := invocation.Settings[name].(string)
	return value
}

// BoolSetting returns a setting of type boolean, or false when it is not
// set.
func (invocation *Invocation) BoolSetting(name string) bool {
	value, _ := invocation.Settings[name].(bool)
	return value
}

// NumberSetting returns a setting of type number, or 0 when it is not set.
func (invocation *Invocation) NumberSetting(name string) float64 {
	value, _ := invocation.Settings[name].(float64)
	return value
}

// ListSetting returns a setting of type list, or nil when it is not set.
// Items that are not strings are left out.
func (invocation *Invocation) ListSetting(name string) []string {
	switch value := invocation.Settings[name].(type) {
	case []string:
		return value
	case []any:
		list := make([]string, 0, len(value))

		for _, item := range value {
			if text, ok := item.(string); ok {
				list = append(list, text)
			}
		}

		return list
	default:
		return nil
	}
}

// Secret is a secret of the project configuration.
type Secret struct {
	Name string `json:"name"`
	// Variable is the environment variable that holds the value, when the
	// step declares the secret in secretEnv.
	Variable string `json:"variable,omitempty"`
}

// Database holds the connection settings of a project database.
type Database struct {
	// Target is the database target, such as database.
	Target string `json:"target"`
	Type   string `json:"type,omitempty"`
	Name   string `json:"name,omitempty"`
	Host   string `json:"host,omitempty"`
	Port   string `json:"port,omitempty"`
	// User is the application user, and PasswordSecret the secret that
	// holds its password.
	User           string `json:"user,omitempty"`
	PasswordSecret string `json:"passwordSecret,omitempty"`
	// ManagerUser is the manager user, which owns the schema and runs
	// migrations, and ManagerPasswordSecret the secret of its password.
	ManagerUser           string `json:"managerUser,omitempty"`
	ManagerPasswordSecret string `json:"managerPasswordSecret,omitempty"`
}

// ErrSecret tells that a step outputs or asks for a secret that the
// project does not declare.
var ErrSecret = extprotocol.ErrSecret

// ErrSecretNotFetched tells that the command did not fetch a secret that
// the step declares, so its variable is not set.
var ErrSecretNotFetched = errors.New("secret not fetched")

// LookupSecret returns a secret of the project configuration.
func (invocation *Invocation) LookupSecret(name string) (Secret, error) {
	for _, secret := range invocation.Secrets {
		if secret.Name == name {
			return secret, nil
		}
	}

	return Secret{}, extprotocol.UnknownSecretError(name)
}

// Value returns the value of a secret that the step declares in secretEnv.
// An empty value is a value; a secret that the command did not fetch is an
// ErrSecretNotFetched error.
func (secret Secret) Value() (string, error) {
	if secret.Variable == "" {
		return "", fmt.Errorf(
			"the step does not get secret %q: add VARIABLE=%s to its secretEnv",
			secret.Name,
			secret.Name,
		)
	}

	value, ok := os.LookupEnv(secret.Variable)

	if !ok {
		return "", fmt.Errorf(
			"%w: the command did not fetch secret %q, so %s is not set",
			ErrSecretNotFetched,
			secret.Name,
			secret.Variable,
		)
	}

	return value, nil
}

// LookupDatabase returns the settings of a database target. Without a
// target it returns the command target when that is a database, then the
// database called database, then the only database.
func (invocation *Invocation) LookupDatabase(target string) (Database, error) {
	find := func(name string) (Database, bool) {
		for _, database := range invocation.Databases {
			if database.Target == name {
				return database, true
			}
		}

		return Database{}, false
	}

	if target != "" {
		if database, ok := find(target); ok {
			return database, nil
		}

		return Database{}, fmt.Errorf("the project has no database %q", target)
	}

	for _, name := range []string{invocation.Target, "database"} {
		if database, ok := find(name); name != "" && ok {
			return database, nil
		}
	}

	if len(invocation.Databases) == 1 {
		return invocation.Databases[0], nil
	}

	return Database{}, errors.New(
		"give the database target: the project has no single default database",
	)
}

// Options are the global options of the command.
type Options struct {
	Verbose bool `json:"verbose,omitempty"`
	Quiet   bool `json:"quiet,omitempty"`
	CI      bool `json:"ci,omitempty"`
	// Plan asks the step to describe what it would do on stdout instead of
	// doing it. Only steps that declare a plan command run in plan mode.
	Plan bool `json:"plan,omitempty"`
}

// Output types.
const (
	OutputValue  = "value"
	OutputSecret = "secret"
	OutputStop   = "stop"
)

// Output is a line of a step's output file.
type Output struct {
	Type string `json:"type"`
	// Name is the value name, unique within the extension and without
	// dots, as values are keyed EXTENSION.NAME, or the name of a secret in
	// the project configuration.
	Name  string `json:"name,omitempty"`
	Value string `json:"value,omitempty"`
}

// validate checks an output line.
func (output Output) validate() error {
	switch output.Type {
	case OutputValue, OutputSecret:
		invalid := "= \n"

		if output.Type == OutputValue {
			invalid += "."
		}

		if output.Name == "" || strings.ContainsAny(output.Name, invalid) {
			return fmt.Errorf("invalid %s name %q", output.Type, output.Name)
		}
	case OutputStop:
	default:
		return fmt.Errorf("unknown output type %q", output.Type)
	}

	return nil
}

// ReadContext reads the context file of the running step.
func ReadContext() (*Invocation, error) {
	path := os.Getenv(ContextVariable)

	if path == "" {
		return nil, errors.New(ContextVariable + " is not set; run the step from Taito")
	}

	return LoadContext(path)
}

// LoadContext reads a context file, such as one that ReadContext names.
func LoadContext(path string) (*Invocation, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, err
	}

	var invocation Invocation

	if err := json.Unmarshal(data, &invocation); err != nil {
		return nil, fmt.Errorf("read context %s: %w", path, err)
	}

	if invocation.Protocol > ProtocolVersion {
		return nil, fmt.Errorf(
			"context protocol %d is newer than this SDK (%d)",
			invocation.Protocol,
			ProtocolVersion,
		)
	}

	return &invocation, nil
}

// Writer writes the outputs of a step. It is not safe for concurrent use.
type Writer struct {
	out    io.Writer
	closer io.Closer
}

// NewWriter returns a writer that writes output lines to out. Its Close
// does not close out.
func NewWriter(out io.Writer) *Writer {
	return &Writer{out: out}
}

// OpenOutput opens the output file of the running step. Close the writer
// when the step is done.
func OpenOutput() (*Writer, error) {
	path := os.Getenv(OutputVariable)

	if path == "" {
		return nil, errors.New(OutputVariable + " is not set; run the step from Taito")
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)

	if err != nil {
		return nil, err
	}

	return &Writer{out: file, closer: file}, nil
}

// Close closes the output file that OpenOutput opened.
func (writer *Writer) Close() error {
	if writer.closer == nil {
		return nil
	}

	return writer.closer.Close()
}

func (writer *Writer) write(output Output) error {
	if err := output.validate(); err != nil {
		return err
	}

	line, err := json.Marshal(output)

	if err != nil {
		return err
	}

	_, err = writer.out.Write(append(line, '\n'))

	return err
}

// Value passes a value to later steps, which see it as
// EXTENSION.NAME in Invocation.Values.
func (writer *Writer) Value(name, value string) error {
	return writer.write(Output{Type: OutputValue, Name: name, Value: value})
}

// Secret hands a secret value to the secret store of the command, for
// example a generated password that env apply saves. How the value was
// made is not part of it: the store keeps the value only, and the
// generate setting of the secret in taito.yaml says how it is made.
func (writer *Writer) Secret(name, value string) error {
	return writer.write(Output{Type: OutputSecret, Name: name, Value: value})
}

// Stop ends the command successfully after this step: the step handled
// it, like a taito-COMMAND script in package.json.
func (writer *Writer) Stop() error {
	return writer.write(Output{Type: OutputStop})
}

// ParseOutputs reads output lines, as taito and package exttest do. Empty
// lines are ignored, and so are fields that this SDK does not know, which
// newer SDKs may add.
func ParseOutputs(input io.Reader) ([]Output, error) {
	reader := bufio.NewReader(input)

	var outputs []Output

	for number := 1; ; number++ {
		line, err := reader.ReadBytes('\n')
		ended := errors.Is(err, io.EOF)

		if err != nil && !ended {
			return nil, err
		}

		if len(bytes.TrimSpace(line)) > 0 {
			var output Output

			if err := json.Unmarshal(line, &output); err != nil {
				return nil, fmt.Errorf("output line %d: %w", number, err)
			}

			if err := output.validate(); err != nil {
				return nil, fmt.Errorf("output line %d: %w", number, err)
			}

			outputs = append(outputs, output)
		}

		if ended {
			return outputs, nil
		}
	}
}

// StepFunc is the code of a step. ctx is cancelled when taito cancels the
// command.
type StepFunc func(ctx context.Context, invocation *Invocation, out *Writer) error

// stopSignals cancel the context of a step or provider. Taito forwards
// SIGTERM and SIGHUP, and Ctrl-C reaches the step from the terminal.
var stopSignals = []os.Signal{syscall.SIGTERM, syscall.SIGHUP, os.Interrupt}

// Run runs a step function as a step executable: it reads the context,
// opens the output file and exits with status 1 when step fails. The
// context of the step is cancelled on SIGTERM, SIGINT or SIGHUP.
func Run(step StepFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), stopSignals...)
	err := run(ctx, step)

	stop()

	if err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, step StepFunc) error {
	invocation, err := ReadContext()

	if err != nil {
		return err
	}

	writer, err := OpenOutput()

	if err != nil {
		return err
	}

	return errors.Join(step(ctx, invocation, writer), writer.Close())
}
