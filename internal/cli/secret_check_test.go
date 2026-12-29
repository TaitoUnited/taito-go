package cli

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// The secrets are looked up at the same time and reported in their order;
// a remote store is announced before the lookups, with the hint.
func TestSecretsWithValues(t *testing.T) {
	previous := secretCheckWorkers
	secretCheckWorkers = 8

	t.Cleanup(func() { secretCheckWorkers = previous })

	directory := t.TempDir()
	config := "version: 1\nname: demo\nsecrets:\n"

	var items []secretMethod

	for index := range 20 {
		name := fmt.Sprintf("s%02d", index)
		config += fmt.Sprintf("  %s: {file: {path: secrets/%s}}\n", name, name)

		if index%2 == 0 {
			writeFile(t, filepath.Join(directory, "secrets", name), "value")
		}
	}

	writeFile(t, filepath.Join(directory, "taito.yaml"), config)

	var stderr bytes.Buffer

	app := &App{Stderr: &stderr, Runner: &processtest.Runner{}, Dir: directory}
	resolved, err := app.resolve()

	if err != nil {
		t.Fatal(err)
	}

	for index := range 20 {
		name := fmt.Sprintf("s%02d", index)
		items = append(items, secretMethod{alias: name, ref: resolved.Secrets[name]})
	}

	existing, missing, announced, err := app.secretsWithValues(
		context.Background(), resolved, items, "")

	if err != nil || announced || len(existing) != 10 || len(missing) != 10 ||
		existing[1].alias != "s02" || missing[9].alias != "s19" || stderr.Len() > 0 {
		t.Fatalf("%v, announced %v, %d and %d\n%s", err, announced, len(existing), len(missing),
			stderr.String())
	}
}

// environment apply says that it checks the secrets of a remote store, and
// how to leave the check out, before the lookups.
func TestApplyAnnouncesTheSecretCheck(t *testing.T) {
	t.Setenv("taito_mode", "")

	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), `version: 1
name: demo
secrets:
  token: {google: {project: demo, name: token}, type: string}
  other: {google: {project: demo, name: other}, type: string}
environments:
  dev: {}
`)

	applied := namedRun(
		t,
		directory,
		failingInput{t},
		"environment",
		"apply",
		"--env",
		"dev",
		"--yes",
	)

	if !strings.Contains(applied.stderr,
		"Checking the values of 2 secrets of dev (leave out with --skip-secrets)...") {
		t.Errorf("%v\n%s", applied.err, applied.stderr)
	}

	// The secrets that have no value are not looked up a second time.
	if count := strings.Count(applied.stderr, "Checking the values"); count != 1 {
		t.Errorf("checked %d times\n%s", count, applied.stderr)
	}
}
