package secret

import (
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestAWSPutStoresAValueWithoutAMethod(t *testing.T) {
	notFound := func(runner *processtest.Runner, prefix ...string) {
		runner.On(prefix...).Fails(254, "An error occurred (ResourceNotFoundException)")
	}

	// A missing secret needs create.
	runner := &processtest.Runner{}
	notFound(runner, "aws", "--region", "r", "secretsmanager", "describe-secret")

	if err := awsStore(
		runner,
		false,
	).Put(ctx, "/shop/dev/key", "v", false); err == nil ||
		!strings.Contains(err.Error(), "pass --create") {
		t.Fatalf("missing: %v", err)
	}

	runner = &processtest.Runner{}
	notFound(runner, "aws", "--region", "r", "secretsmanager", "describe-secret")

	if err := awsStore(runner, false).Put(ctx, "/shop/dev/key", "s3cret", true); err != nil {
		t.Fatal(err)
	}

	if got := runner.Lines()[1]; got != "aws --region r secretsmanager create-secret --cli-input-json file:///dev/stdin" {
		t.Errorf("create: %s", got)
	}

	if input := runner.Inputs[1]; input != `{"Name":"/shop/dev/key","SecretString":"s3cret"}` {
		t.Errorf("input: %s", input)
	}

	// An existing secret gets a new version; a deleted one is restored.
	runner = &processtest.Runner{}
	runner.On("aws", "--region", "r", "secretsmanager", "describe-secret").
		Returns(`{"DeletedDate": 1700000000}`)

	if err := awsStore(runner, false).Put(ctx, "/shop/dev/key", "s3cret", false); err != nil {
		t.Fatal(err)
	}

	want := "aws --region r secretsmanager describe-secret --secret-id /shop/dev/key --output json\n" +
		"aws --region r secretsmanager restore-secret --secret-id /shop/dev/key\n" +
		"aws --region r secretsmanager put-secret-value --cli-input-json file:///dev/stdin"

	if runner.Text() != want || strings.Contains(runner.Text(), "s3cret") {
		t.Errorf("update:\n%s", runner.Text())
	}

	// A parameter is a SecureString, without a METHOD parameter.
	runner = &processtest.Runner{}

	if err := awsStore(runner, true).Put(ctx, "/shop/dev/key", "s3cret", true); err != nil {
		t.Fatal(err)
	}

	if runner.Text() != "aws --region r ssm put-parameter --cli-input-json file:///dev/stdin" ||
		runner.Inputs[0] != `{"Name":"/shop/dev/key","Overwrite":true,"Type":"SecureString","Value":"s3cret"}` {
		t.Errorf("parameter: %s %v", runner.Text(), runner.Inputs)
	}

	runner = &processtest.Runner{}
	notFound(runner, "aws", "--region", "r", "ssm", "get-parameter")

	if err := awsStore(
		runner,
		true,
	).Put(ctx, "/shop/dev/key", "v", false); err == nil ||
		!strings.Contains(err.Error(), "SSM Parameter Store has no secret") {
		t.Errorf("missing parameter: %v", err)
	}
}

func TestAWSPlanCommands(t *testing.T) {
	store := awsStore(nil, false)

	for command, want := range map[string]string{
		store.ReadCommand("/k").String():   "aws --region r secretsmanager get-secret-value --secret-id /k --output json",
		store.PutCommand().String():        "aws --region r secretsmanager put-secret-value --cli-input-json file:///dev/stdin",
		store.DeleteCommand("/k").String(): "aws --region r secretsmanager delete-secret --secret-id /k",
	} {
		if command != want {
			t.Errorf("%s, want %s", command, want)
		}
	}
}
