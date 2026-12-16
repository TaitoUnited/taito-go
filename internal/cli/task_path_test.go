package cli

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// TestPluginTaskCommandStaysInThePluginDirectory refuses a relative
// command of a plugin task that leaves the plugin directory, as the
// executables of manifests are refused, and resolves one that stays in it.
func TestPluginTaskCommandStaysInThePluginDirectory(t *testing.T) {
	root := t.TempDir()
	manifest := filepath.Join(root, "plugins", "acme", "taito-plugin.yaml")
	config := func(command ...string) project.Effective {
		return project.Effective{
			Path: filepath.Join(root, "taito.yaml"), Directory: root, Environment: "local",
			Tasks: map[string]project.ResolvedTask{
				"acme:lint": {
					Task:     project.Task{Command: project.ListCommand(command...)},
					Manifest: manifest,
				},
			},
		}
	}

	for _, command := range []string{"../acme-other/lint", "./../../bin/sh", "./bin/../../x", "bin/../../../etc/x"} {
		_, err := planTask(config(command), []string{"acme:lint"})

		if err == nil || !strings.Contains(err.Error(), "outside the directory of its plugin") {
			t.Errorf("command %q: error %v, want a refusal", command, err)
		}
	}

	plan, err := planTask(config("./bin/lint", "--fix"), []string{"acme:lint", "a"})

	if err != nil {
		t.Fatal(err)
	}

	if want := filepath.Join(
		root, "plugins", "acme", "bin", "lint",
	); plan.command[0] != want || strings.Join(plan.command[1:], " ") != "--fix a" {
		t.Fatalf("command %q, want %s --fix a", plan.command, want)
	}

	// Absolute commands and commands found on PATH stay as they are.
	for _, command := range []string{"/usr/bin/env", "make"} {
		if plan, err := planTask(
			config(command),
			[]string{"acme:lint"},
		); err != nil ||
			plan.command[0] != command {
			t.Errorf("command %q: %q, error %v", command, plan.command, err)
		}
	}
}
