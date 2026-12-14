package gcloud

import (
	"errors"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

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
