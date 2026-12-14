package bridge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// The launchers own the environment of this process: Bash plugin handlers
// inherit it unchanged, as they did when the Bash dispatcher exported it.

func setenv(name, value string) {
	_ = os.Setenv(name, value)
}

// exportTool sets a variable of an external tool, such as AWS_PROFILE or
// UPCLOUD_TOKEN, in the process environment rather than the chain state:
// tool clients built outside the chain, such as the secret stores and
// the provider helpers that Bash handlers call, read it from there.
func exportTool(name, value string) error {
	return os.Setenv(name, value)
}

// loadEnvironment runs a stage of a Bash configuration loader, such as
// legacy/src/config.bash, and replaces this process's environment with the
// environment that the loader writes to the file given as its second
// argument.
func loadEnvironment(
	ctx context.Context,
	runner process.Runner,
	streams process.IO,
	loader, stage string,
	extra ...string,
) error {
	snapshot, err := os.CreateTemp("", "taito-environment-*")

	if err != nil {
		return err
	}

	name := snapshot.Name()
	_ = snapshot.Close()

	defer os.Remove(name)

	command := process.New("", "/bin/bash", loader, stage, name).With(extra...)

	if err := process.Use(runner).Run(ctx, command, streams); err != nil {
		return statusOf(err)
	}

	data, err := os.ReadFile(name)

	if err != nil {
		return err
	}

	return replaceEnvironment(data)
}

// replaceEnvironment replaces this process's environment with the
// NUL-terminated NAME=VALUE entries of data.
func replaceEnvironment(data []byte) error {
	entries := strings.Split(string(data), "\x00")

	if len(entries) < 2 || entries[len(entries)-1] != "" {
		return errors.New("the Taito configuration loader returned an invalid environment")
	}

	// Keep this process's shell level and last-argument variables.
	shellLevel := os.Getenv("SHLVL")

	os.Clearenv()

	defer func() {
		if shellLevel != "" {
			setenv("SHLVL", shellLevel)
		}

		_ = os.Unsetenv("_")
	}()

	for _, entry := range entries[:len(entries)-1] {
		name, value, ok := strings.Cut(entry, "=")

		if !ok || name == "" {
			continue
		}

		setenv(name, value)
	}

	return nil
}

// projectDirectory returns the nearest directory with a project
// configuration, or the working directory without one.
func projectDirectory() (string, error) {
	cwd, err := os.Getwd()

	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}

	return project.Directory(cwd)
}

// enterProject changes to the project directory and exports it.
func enterProject() (string, error) {
	directory, err := projectDirectory()

	if err != nil {
		return "", err
	}

	setenv("taito_project_path", directory)

	if err := os.Chdir(directory); err != nil {
		return "", err
	}

	setenv("PWD", directory)

	return directory, nil
}

// taitoHome is the home directory of the user configuration: TAITO_HOME,
// or HOME.
func taitoHome() string {
	return cmp.Or(os.Getenv("TAITO_HOME"), os.Getenv("HOME"))
}

// launcherMode is the taito_mode of the launchers: normal unless the
// environment selects another one.
func launcherMode() string {
	return cmp.Or(os.Getenv("taito_mode"), "normal")
}
