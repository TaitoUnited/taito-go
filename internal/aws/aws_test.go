package aws

import (
	"context"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestProfile(t *testing.T) {
	for _, test := range []struct {
		env               map[string]string
		name, description string
	}{
		{map[string]string{"AWS_ACCESS_KEY_ID": "AKIA", "taito_organization": "acme"}, "", "env var key"},
		{map[string]string{"taito_mode": "ci", "taito_ci_provider": "aws"}, "", "default"},
		{map[string]string{"taito_provider_user_profile": "me", "taito_organization": "acme"}, "me", "me"},
		{map[string]string{"taito_organization": "acme"}, "acme", "acme"},
		{map[string]string{}, "default", "default"},
	} {
		name, description := Profile(func(key string) string { return test.env[key] })

		if name != test.name || description != test.description {
			t.Errorf("Profile(%v) = %q, %q", test.env, name, description)
		}
	}
}

func TestLoginToRegistryPassesThePasswordOnStdin(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "ecr", "get-login-password").Returns("s3cret\n")

	if err := (Client{Runner: runner, Region: "r"}).LoginToRegistry(
		context.Background(),
		"1.dkr.ecr",
	); err != nil {
		t.Fatal(err)
	}

	if strings.Contains(runner.Text(), "s3cret") || runner.Inputs[1] != "s3cret\n" {
		t.Fatalf("ran %q with %v", runner.Lines(), runner.Inputs)
	}

	if want := "docker login --username AWS --password-stdin 1.dkr.ecr"; runner.Lines()[1] != want {
		t.Fatalf("ran %q", runner.Lines())
	}
}

func TestDistributionMatchesAliasesExactly(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("aws", "--region", "r", "--profile", "p", "--output", "json", "cloudfront", "list-distributions").
		Returns(`{"DistributionList": {"Items": [
		{"Id": "A", "Aliases": {"Items": ["www.example.com"]}},
		{"Id": "B", "Aliases": {"Items": ["example.com", "cdn.example.com"]}}
	]}}`)
	client := Client{Runner: runner, Region: "r", Profile: "p"}

	for alias, want := range map[string]string{"example.com": "B", "www.example.com": "A", "other.com": "", "": ""} {
		if got, err := client.Distribution(context.Background(), alias); err != nil || got != want {
			t.Errorf("Distribution(%q) = %q, %v", alias, got, err)
		}
	}
}
