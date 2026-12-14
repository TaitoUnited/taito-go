package ops

import (
	"context"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

func TestAWSSecretStore(t *testing.T) {
	ctx := context.Background()
	config := fixture()
	config.Environment = "dev"
	config.Secrets["manager"] = project.Secret{
		AWS: &project.AWSSecret{Region: "eu-west-1", Name: "/shop/dev/manager"},
	}
	config.Secrets["parameter"] = project.Secret{
		AWS: &project.AWSSecret{
			Region:         "eu-west-1",
			Name:           "/shop/dev/key",
			ParameterStore: true,
			Profile:        "ops",
		},
	}

	runner := &processtest.Runner{}
	runner.On("aws", "--region", "eu-west-1", "secretsmanager", "get-secret-value").
		Returns(`{"SecretString": "s3cret"}`)
	runner.On("aws", "--region", "eu-west-1", "--profile", "ops", "ssm", "get-parameter").
		Fails(254, "An error occurred (ParameterNotFound)")

	providers := Providers{
		Runner:    runner,
		LookupEnv: func(string) (string, bool) { return "", false },
	}

	if value, found, err := providers.FindSecret(
		ctx,
		config,
		"manager",
	); err != nil || !found ||
		string(value) != "s3cret" {
		t.Errorf("manager: %v %t", err, found)
	}

	if _, found, err := providers.FindSecret(ctx, config, "parameter"); err != nil || found {
		t.Errorf("parameter: %v %t", err, found)
	}

	// What reads the secret, such as compose copy-secrets, says how to store it.
	if _, err := providers.ReadSecret(
		ctx,
		config,
		"parameter",
	); err == nil ||
		err.Error() != `secret "parameter" has no value in `+
			`the AWS SSM Parameter Store; store one with 'taito-go secret generate --env dev parameter' or 'taito-go secret write --env dev parameter'` {
		t.Errorf("read: %v", err)
	}

	if err := providers.WriteSecret(ctx, config, "parameter", []byte("new"), true); err != nil {
		t.Fatal(err)
	}

	if got := runner.Lines()[3]; got != "aws --region eu-west-1 --profile ops ssm put-parameter --cli-input-json file:///dev/stdin" ||
		strings.Contains(got, "new") ||
		!strings.Contains(runner.Inputs[3], `"Value":"new"`) {
		t.Errorf("write: %s", got)
	}

	if err := providers.WriteSecret(
		ctx,
		config,
		"manager",
		[]byte{0xff},
		true,
	); err == nil ||
		!strings.Contains(err.Error(), "not text") {
		t.Errorf("binary: %v", err)
	}

	for alias, want := range map[string]string{
		"manager":   "aws --region eu-west-1 secretsmanager get-secret-value --secret-id /shop/dev/manager --output json",
		"parameter": "aws --region eu-west-1 --profile ops ssm get-parameter --name /shop/dev/key --with-decryption --output json",
	} {
		if command, err := providers.SecretCommand(
			config,
			alias,
			false,
		); err != nil ||
			command.String() != want {
			t.Errorf("%s: %s, %v", alias, command.String(), err)
		}
	}

	if command, ok, err := providers.DeleteSecretCommand(config, "manager"); err != nil || !ok ||
		command.String() != "aws --region eu-west-1 secretsmanager delete-secret --secret-id /shop/dev/manager" {
		t.Errorf("delete: %s %v", command.String(), err)
	}
}

func TestAWSSecretStoreLeavesTheProfileToAKey(t *testing.T) {
	config := fixture()
	config.Environment = "dev"
	config.Secrets["parameter"] = project.Secret{
		AWS: &project.AWSSecret{Region: "eu-west-1", Name: "/shop/dev/key", Profile: "ops"},
	}

	for key, want := range map[string]string{
		"":          "aws --region eu-west-1 --profile ops secretsmanager get-secret-value --secret-id /shop/dev/key --output json",
		"AKIATEST0": "aws --region eu-west-1 secretsmanager get-secret-value --secret-id /shop/dev/key --output json",
	} {
		providers := Providers{
			LookupEnv: func(name string) (string, bool) { return map[string]string{"AWS_ACCESS_KEY_ID": key}[name], key != "" },
		}

		if command, err := providers.SecretCommand(
			config,
			"parameter",
			false,
		); err != nil ||
			command.String() != want {
			t.Errorf("key %q: %s, %v", key, command.String(), err)
		}
	}
}
