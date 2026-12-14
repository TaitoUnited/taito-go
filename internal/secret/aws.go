package secret

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/aws"
	"github.com/TaitoUnited/taito-go/internal/process"
)

const methodSuffix = ".METHOD"

// AWS stores secrets in AWS Secrets Manager, or in SSM Parameter Store
// when SSM is set, under keys like /LOCATION/NAMESPACE/NAME.PROPERTY. The
// method of a value is a METHOD tag in Secrets Manager and a KEY.METHOD
// parameter in Parameter Store.
type AWS struct {
	// Client selects the region and credential profile.
	Client aws.Client
	SSM    bool
}

// awsKey returns the key of a secret property.
func awsKey(location, namespace, group, property string) string {
	return "/" + location + "/" + namespace + "/" + group + "." + property
}

func (client AWS) output(ctx context.Context, args ...string) ([]byte, error) {
	return client.Client.Tool().Output(ctx, args...)
}

// input runs an aws command with its parameters as JSON on stdin, which
// keeps secret values out of the process list and the command trace, and
// away from the CLI's file:// parameter expansion.
func (client AWS) input(ctx context.Context, parameters any, args ...string) error {
	data, err := json.Marshal(parameters)

	if err != nil {
		return err
	}

	tool := client.Client.Tool()
	command := tool.Command(append(args, "--cli-input-json", "file:///dev/stdin")...).
		WithSecretInput(data)
	_, err = tool.OutputCommand(ctx, command)

	return err
}

func (client AWS) store() string {
	if client.SSM {
		return "SSM Parameter Store"
	}

	return "Secrets Manager"
}

func notFound(err error) bool {
	return process.StderrContains(err, "ResourceNotFoundException", "ParameterNotFound")
}

// pendingDeletion tells that a Secrets Manager secret was deleted but is
// kept for its recovery window, which reads as not found.
func pendingDeletion(err error) bool {
	return process.StderrContains(err, "marked for deletion")
}

// Read returns the stored value of key, or "" when it does not exist. A key
// ending in .METHOD returns the method of the value.
func (client AWS) Read(ctx context.Context, key string) (string, error) {
	if !client.SSM {
		if base, ok := strings.CutSuffix(key, methodSuffix); ok {
			return client.method(ctx, base)
		}
	}

	var args []string

	if client.SSM {
		args = []string{
			"ssm",
			"get-parameter",
			"--name",
			key,
			"--with-decryption",
			"--output",
			"json",
		}
	} else {
		args = []string{
			"secretsmanager",
			"get-secret-value",
			"--secret-id",
			key,
			"--output",
			"json",
		}
	}

	var value struct {
		SecretString string
		Parameter    struct{ Value string }
	}

	if err := client.Client.Tool().Decode(ctx, &value, args...); err != nil {
		if notFound(err) || pendingDeletion(err) {
			return "", nil
		}

		return "", fmt.Errorf("read %s secret %q: %w", client.store(), key, err)
	}

	if client.SSM {
		return value.Parameter.Value, nil
	}

	return value.SecretString, nil
}

// awsSecret is the description of a Secrets Manager secret.
type awsSecret struct {
	Tags []awsTag
	// DeletedDate is set while a deleted secret waits for its recovery
	// window to end.
	DeletedDate any
}

// describe returns the description of a secret, and whether it exists.
func (client AWS) describe(ctx context.Context, key string) (awsSecret, bool, error) {
	var secret awsSecret

	err := client.Client.Tool().Decode(
		ctx, &secret, "secretsmanager", "describe-secret", "--secret-id", key, "--output", "json",
	)

	if notFound(err) {
		return awsSecret{}, false, nil
	}

	return secret, err == nil, err
}

func (client AWS) method(ctx context.Context, key string) (string, error) {
	secret, found, err := client.describe(ctx, key)

	if err != nil {
		return "", fmt.Errorf("read Secrets Manager secret %q: %w", key, err)
	}

	if !found || secret.DeletedDate != nil {
		return "", nil
	}

	for _, tag := range secret.Tags {
		if tag.Key == "METHOD" {
			return tag.Value, nil
		}
	}

	return "", nil
}

type awsTag struct{ Key, Value string }

// Write stores value and its method under key, creating the secret when it
// does not exist. A secret that was deleted, as by env destroy, is restored
// within its recovery window, because Secrets Manager refuses both to
// update it and to create another with its name. The values go to aws on
// stdin.
func (client AWS) Write(ctx context.Context, key, method, value string) error {
	if key == "" || strings.HasPrefix(key, "-") {
		return fmt.Errorf("invalid %s secret name %q", client.store(), key)
	}

	wrap := func(err error) error {
		if err == nil {
			return nil
		}

		return fmt.Errorf("write %s secret %q: %w", client.store(), key, err)
	}

	if client.SSM {
		for _, parameter := range [][2]string{{key, value}, {key + methodSuffix, method}} {
			err := client.input(ctx, map[string]any{
				"Name":      parameter[0],
				"Value":     parameter[1],
				"Type":      "SecureString",
				"Overwrite": true,
			}, "ssm", "put-parameter")

			if err != nil {
				return wrap(err)
			}
		}

		return nil
	}

	tags := []awsTag{{"METHOD", method}}
	secret, found, err := client.describe(ctx, key)

	if err != nil {
		return wrap(err)
	}

	if !found {
		return wrap(
			client.input(
				ctx,
				map[string]any{"Name": key, "SecretString": value, "Tags": tags},
				"secretsmanager",
				"create-secret",
			),
		)
	}

	if secret.DeletedDate != nil {
		if _, err := client.output(
			ctx, "secretsmanager", "restore-secret", "--secret-id", key,
		); err != nil {
			return wrap(err)
		}
	}

	if err := client.input(
		ctx,
		map[string]any{"SecretId": key, "SecretString": value},
		"secretsmanager",
		"put-secret-value",
	); err != nil {
		return wrap(err)
	}

	return wrap(
		client.input(
			ctx,
			map[string]any{"SecretId": key, "Tags": tags},
			"secretsmanager",
			"tag-resource",
		),
	)
}

// Put stores value under key without a method, for the secrets of
// taito.yaml. Without create the secret or parameter must exist. A Secrets
// Manager secret that was deleted, and waits for its recovery window to
// end, is restored, as in Write. The value goes to aws on stdin.
func (client AWS) Put(ctx context.Context, key, value string, create bool) error {
	if key == "" || strings.HasPrefix(key, "-") {
		return fmt.Errorf("invalid %s secret name %q", client.store(), key)
	}

	wrap := func(err error) error {
		if err == nil {
			return nil
		}

		return fmt.Errorf("write %s secret %q: %w", client.store(), key, err)
	}

	missing := fmt.Errorf("%s has no secret %q; pass --create to create it", client.store(), key)

	if client.SSM {
		if !create {
			current, err := client.Read(ctx, key)

			if err != nil {
				return err
			}

			if current == "" {
				return missing
			}
		}

		return wrap(
			client.input(
				ctx,
				map[string]any{
					"Name":      key,
					"Value":     value,
					"Type":      "SecureString",
					"Overwrite": true,
				},
				"ssm",
				"put-parameter",
			),
		)
	}

	secret, found, err := client.describe(ctx, key)

	switch {
	case err != nil:
		return wrap(err)
	case !found && !create:
		return missing
	case !found:
		return wrap(
			client.input(
				ctx,
				map[string]any{"Name": key, "SecretString": value},
				"secretsmanager",
				"create-secret",
			),
		)
	case secret.DeletedDate != nil:
		if _, err := client.output(
			ctx, "secretsmanager", "restore-secret", "--secret-id", key,
		); err != nil {
			return wrap(err)
		}
	}

	return wrap(
		client.input(
			ctx,
			map[string]any{"SecretId": key, "SecretString": value},
			"secretsmanager",
			"put-secret-value",
		),
	)
}

// ReadCommand returns the command that reads key, for plans.
func (client AWS) ReadCommand(key string) process.Command {
	if client.SSM {
		return client.Client.Tool().
			Command("ssm", "get-parameter", "--name", key, "--with-decryption", "--output", "json")
	}

	return client.Client.Tool().
		Command("secretsmanager", "get-secret-value", "--secret-id", key, "--output", "json")
}

// PutCommand returns the command that stores a new value of an existing
// secret, which it reads as JSON on stdin, for plans.
func (client AWS) PutCommand() process.Command {
	if client.SSM {
		return client.Client.Tool().
			Command("ssm", "put-parameter", "--cli-input-json", "file:///dev/stdin")
	}

	return client.Client.Tool().
		Command("secretsmanager", "put-secret-value", "--cli-input-json", "file:///dev/stdin")
}

// DeleteCommand returns the command that deletes key, for plans.
func (client AWS) DeleteCommand(key string) process.Command {
	if client.SSM {
		return client.Client.Tool().Command("ssm", "delete-parameter", "--name", key)
	}

	return client.Client.Tool().Command("secretsmanager", "delete-secret", "--secret-id", key)
}

// Delete removes key, and nothing else: a parameter of another name is
// not this secret's. A Secrets Manager secret is kept for the default
// recovery window, so that a destroyed environment can be recovered; Write
// restores it when the environment is applied again.
func (client AWS) Delete(ctx context.Context, key string) error {
	return client.delete(ctx, key)
}

// DeleteWithMethod removes key and the KEY.METHOD parameter that Write
// stores beside a parameter of SSM Parameter Store, for the store of the
// compatibility runtime, which wrote both.
func (client AWS) DeleteWithMethod(ctx context.Context, key string) error {
	if client.SSM {
		return client.delete(ctx, key, key+methodSuffix)
	}

	return client.delete(ctx, key)
}

func (client AWS) delete(ctx context.Context, keys ...string) error {
	if client.SSM {
		for _, name := range keys {
			if _, err := client.output(
				ctx, "ssm", "delete-parameter", "--name", name,
			); err != nil && !notFound(err) {
				return fmt.Errorf("delete SSM Parameter Store secret %q: %w", name, err)
			}
		}

		return nil
	}

	key := keys[0]

	if _, err := client.output(
		ctx, "secretsmanager", "delete-secret", "--secret-id", key,
	); err != nil && !notFound(err) {
		return fmt.Errorf("delete Secrets Manager secret %q: %w", key, err)
	}

	return nil
}
