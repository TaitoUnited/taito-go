package gcloud

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestAuthenticateProbesAndRefreshesMissingCredentials(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud", "config", "get-value").Returns("(unset)\n")
	runner.On("gcloud", "auth", "print-access-token").Fails(1, "login required")
	runner.On("gcloud", "auth", "application-default", "print-access-token").
		Returns("simulated-token")

	var output bytes.Buffer

	client := Client{Runner: runner, Streams: process.IO{Stdout: &output, Stderr: &output}}
	initialized := false
	auth := Auth{
		Project: "fixture-project", Mode: "reset",
		Regional: true, Cluster: "fixture-cluster", Location: "europe-north1",
		BeforeInit: func() error { initialized = true; return nil },
	}

	if err := client.Authenticate(t.Context(), auth); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"gcloud auth application-default revoke",
		"gcloud auth revoke --all",
		"gcloud config get-value account --quiet --project fixture-project",
		"gcloud init --no-launch-browser --project fixture-project",
		"gcloud auth print-access-token --project fixture-project",
		"gcloud auth login --no-launch-browser --project fixture-project",
		"gcloud auth application-default print-access-token --project fixture-project",
		"gcloud auth application-default set-quota-project fixture-project",
		"gcloud container clusters get-credentials fixture-cluster --project fixture-project --region europe-north1",
	}

	if !initialized || !slices.Equal(runner.Lines(), want) ||
		strings.Contains(output.String(), "simulated-token") {
		t.Fatalf("ran %v and printed %q", runner.Lines(), output.String())
	}
}

func TestCheckProjectPreservesProviderDiagnostics(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("gcloud", "projects", "describe").Fails(3, "permission denied")
	err := (Client{Runner: runner}).CheckProject(t.Context(), "example", "tf-state")

	var child *process.Error

	if !errors.As(err, &child) || !strings.Contains(err.Error(), "permission denied") ||
		!strings.Contains(err.Error(), "tf-state") {
		t.Fatalf("error = %v", err)
	}

	// Without a known bucket the error does not name one.
	if err := (Client{Runner: runner}).CheckProject(
		t.Context(),
		"example",
		"",
	); strings.Contains(
		err.Error(),
		"bucket",
	) {
		t.Fatalf("error = %v", err)
	}
}

func TestAccountTreatsUnsetAsEmpty(t *testing.T) {
	for output, want := range map[string]string{"(unset)\n": "", "ci@example.com\n": "ci@example.com", "": ""} {
		runner := &processtest.Runner{}
		runner.On("gcloud", "config", "get-value", "account").Returns(output)
		account, err := (Client{Runner: runner}).Account(t.Context())

		if err != nil || account != want ||
			runner.Text() != "gcloud config get-value account --quiet" {
			t.Fatalf("%q: account %q, %v, ran %q", output, account, err, runner.Text())
		}
	}
}
