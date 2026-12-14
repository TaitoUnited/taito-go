package secret

import (
	"maps"
	"slices"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/aws"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func awsStore(runner *processtest.Runner, ssm bool) AWS {
	return AWS{Client: aws.Client{Runner: runner, Region: "r"}, SSM: ssm}
}

func TestAWSKey(t *testing.T) {
	if got := awsKey("acme", "app-dev", "db", "password"); got != "/acme/app-dev/db.password" {
		t.Fatalf("key = %q", got)
	}
}

func TestAWSReadsSecretsManagerValuesAndMethods(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "secretsmanager", "get-secret-value").
		Returns(`{"SecretString": "value"}`)
	runner.On("aws", "--region", "r", "secretsmanager", "describe-secret").
		Returns(`{"Tags": [{"Key": "Other", "Value": "x"}, {"Key": "METHOD", "Value": "random"}]}`)
	store := awsStore(runner, false)

	if value, err := store.Read(ctx, "/l/n/db.password"); err != nil || value != "value" {
		t.Fatalf("value = %q, %v", value, err)
	}

	if method, err := store.Read(ctx, "/l/n/db.password.METHOD"); err != nil || method != "random" {
		t.Fatalf("method = %q, %v", method, err)
	}

	if runner.Lines()[1] != "aws --region r secretsmanager describe-secret --secret-id /l/n/db.password --output json" {
		t.Fatalf("ran %q", runner.Lines())
	}

	runner = &processtest.Runner{}
	runner.On("aws").Fails(254, "An error occurred (ResourceNotFoundException)")

	if value, err := awsStore(runner, false).Read(ctx, "/l/n/x.y"); err != nil || value != "" {
		t.Fatalf("missing = %q, %v", value, err)
	}

	runner = &processtest.Runner{}
	runner.On("aws").Fails(254, "An error occurred (AccessDeniedException)")

	if _, err := awsStore(runner, false).Read(ctx, "/l/n/x.y"); err == nil {
		t.Fatal("access denied was not reported")
	}
}

func TestAWSReadsParameters(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "ssm", "get-parameter").
		Returns(`{"Parameter": {"Value": "manual"}}`)

	if value, err := awsStore(
		runner,
		true,
	).Read(ctx, "/l/n/db.password.METHOD"); err != nil ||
		value != "manual" {
		t.Fatalf("value = %q, %v", value, err)
	}

	if runner.Text() != "aws --region r ssm get-parameter --name /l/n/db.password.METHOD --with-decryption --output json" {
		t.Fatalf("ran %q", runner.Text())
	}
}

func TestAWSWriteCreatesOrUpdatesSecrets(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "secretsmanager", "describe-secret").
		Fails(254, "ResourceNotFoundException")

	if err := awsStore(
		runner,
		false,
	).Write(ctx, "/l/n/db.password", "random", "file://v"); err != nil {
		t.Fatal(err)
	}

	if want := `aws --region r secretsmanager create-secret --cli-input-json file:///dev/stdin`; runner.Lines()[1] != want {
		t.Fatalf("ran %q", runner.Lines())
	}

	if want := `{"Name":"/l/n/db.password","SecretString":"file://v","Tags":[{"Key":"METHOD","Value":"random"}]}`; runner.Inputs[1] != want {
		t.Fatalf("input %s", runner.Inputs[1])
	}

	runner = &processtest.Runner{}
	runner.On("aws", "--region", "r", "secretsmanager", "describe-secret").
		Returns(`{"Name": "/l/n/db.password"}`)

	if err := awsStore(runner, false).Write(ctx, "/l/n/db.password", "random", "v"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"aws --region r secretsmanager describe-secret --secret-id /l/n/db.password --output json",
		"aws --region r secretsmanager put-secret-value --cli-input-json file:///dev/stdin",
		"aws --region r secretsmanager tag-resource --cli-input-json file:///dev/stdin",
	}

	if !slices.Equal(runner.Lines(), want) ||
		runner.Inputs[1] != `{"SecretId":"/l/n/db.password","SecretString":"v"}` ||
		runner.Inputs[2] != `{"SecretId":"/l/n/db.password","Tags":[{"Key":"METHOD","Value":"random"}]}` {
		t.Fatalf("ran %q with %v", runner.Lines(), runner.Inputs)
	}

	runner = &processtest.Runner{}

	if err := awsStore(runner, true).Write(ctx, "/l/n/db.password", "manual", "v"); err != nil {
		t.Fatal(err)
	}

	want = []string{
		"aws --region r ssm put-parameter --cli-input-json file:///dev/stdin",
		"aws --region r ssm put-parameter --cli-input-json file:///dev/stdin",
	}
	inputs := map[int]string{
		0: `{"Name":"/l/n/db.password","Overwrite":true,"Type":"SecureString","Value":"v"}`,
		1: `{"Name":"/l/n/db.password.METHOD","Overwrite":true,"Type":"SecureString","Value":"manual"}`,
	}

	if !slices.Equal(runner.Lines(), want) || !maps.Equal(runner.Inputs, inputs) {
		t.Fatalf("ran %q with %v", runner.Lines(), runner.Inputs)
	}

	for _, call := range runner.Calls {
		if slices.Contains(call.Arguments, "v") {
			t.Fatalf("the value is on the command line: %s", call)
		}
	}
}

func TestAWSRecreatesSecretsAfterDeletion(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "secretsmanager", "get-secret-value").
		Fails(254, "An error occurred (InvalidRequestException): You can't perform this operation on the secret because it was marked for deletion.")
	runner.On("aws", "--region", "r", "secretsmanager", "describe-secret").
		Returns(`{"Name": "/l/n/db.password", "DeletedDate": "2026-12-01T10:00:00+00:00", "Tags": [{"Key": "METHOD", "Value": "random"}]}`)
	store := awsStore(runner, false)

	for _, key := range []string{"/l/n/db.password", "/l/n/db.password.METHOD"} {
		if value, err := store.Read(ctx, key); err != nil || value != "" {
			t.Fatalf("a deleted secret reads %q, %v", value, err)
		}
	}

	runner.Calls = nil

	if err := store.Write(ctx, "/l/n/db.password", "random", "v"); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"aws --region r secretsmanager describe-secret --secret-id /l/n/db.password --output json",
		"aws --region r secretsmanager restore-secret --secret-id /l/n/db.password",
		"aws --region r secretsmanager put-secret-value --cli-input-json file:///dev/stdin",
		"aws --region r secretsmanager tag-resource --cli-input-json file:///dev/stdin",
	}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestAWSDeleteRemovesValueAndMethod(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "ssm", "delete-parameter", "--name", "/l/n/a.b.METHOD").
		Fails(254, "ParameterNotFound")

	// The store of the compatibility runtime wrote both parameters.
	if err := awsStore(runner, true).DeleteWithMethod(ctx, "/l/n/a.b"); err != nil ||
		len(runner.Calls) != 2 {
		t.Fatalf("delete: %v, %q", err, runner.Lines())
	}

	// A native secret is one parameter: another name is not its own.
	runner = &processtest.Runner{}

	if err := awsStore(runner, true).Delete(ctx, "/l/n/a.b"); err != nil ||
		!slices.Equal(
			runner.Lines(), []string{"aws --region r ssm delete-parameter --name /l/n/a.b"},
		) {
		t.Fatalf("native delete: %v, %q", err, runner.Lines())
	}
}
