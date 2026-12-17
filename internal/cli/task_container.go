package cli

import (
	"cmp"
	"encoding/csv"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// invocation returns the command line for the task. Container tasks get a
// TTY when tty is set.
func (plan taskPlan) invocation(tty bool) ([]string, error) {
	if plan.compose != nil {
		return plan.composeInvocation(tty), nil
	}

	if plan.image == "" {
		return plan.command, nil
	}

	relativeDir, err := filepath.Rel(plan.config.Directory, plan.directory)

	if err != nil {
		return nil, fmt.Errorf("resolve container working directory: %w", err)
	}

	// Docker parses --mount values as CSV. Encode the bind options so commas
	// and quotes in the project path stay part of the mount source.
	var mount strings.Builder

	writer := csv.NewWriter(&mount)

	if err := writer.Write(
		[]string{"type=bind", "source=" + plan.config.Directory, "target=/project"},
	); err != nil {
		return nil, fmt.Errorf("encode project mount: %w", err)
	}

	writer.Flush()

	if err := writer.Error(); err != nil {
		return nil, fmt.Errorf("encode project mount: %w", err)
	}

	args := []string{"docker", "run", "--rm", "--interactive"}

	if tty {
		args = append(args, "--tty")
	}

	args = append(args,
		"--user", strconv.Itoa(os.Geteuid())+":"+strconv.Itoa(os.Getegid()),
		// The host user usually has no home directory in the image.
		"--env", "HOME=/tmp",
	)

	for _, variable := range plan.taskVariables() {
		args = append(args, "--env", variable)
	}

	// Docker takes the values of these from its own environment.
	for _, name := range plan.variableNames() {
		args = append(args, "--env", name)
	}

	args = append(args,
		"--mount", strings.TrimSuffix(mount.String(), "\n"),
		"--workdir", path.Join("/project", filepath.ToSlash(relativeDir)),
	)

	if len(plan.secretFiles) > 0 {
		var secrets strings.Builder

		writer := csv.NewWriter(&secrets)

		if err := writer.Write([]string{
			"type=bind",
			"source=" + cmp.Or(plan.secretDirectory, secretFilesPlaceholder),
			"target=" + secretFilesMount,
			"readonly",
		}); err != nil {
			return nil, fmt.Errorf("encode secret files mount: %w", err)
		}

		writer.Flush()

		if err := writer.Error(); err != nil {
			return nil, fmt.Errorf("encode secret files mount: %w", err)
		}

		args = append(args, "--mount", strings.TrimSuffix(secrets.String(), "\n"))
	}

	for _, name := range plan.passedSecrets() {
		args = append(args, "--env", name)
	}

	args = append(args, "--entrypoint", plan.command[0], plan.image)

	return append(args, plan.command[1:]...), nil
}

// passedSecrets names the variables whose values a container gets from
// the environment of docker, so that no value is an argument: those of
// secretEnv and secretRefs, and the secrets of the caller.
func (plan taskPlan) passedSecrets() []string {
	names := append(slices.Clone(plan.secretEnv), sortedKeys(plan.secretRefs)...)
	names = append(names, plan.secretNames...)

	for _, entry := range plan.secrets {
		name, _, _ := strings.Cut(entry, "=")

		if !slices.Contains(names, name) {
			names = append(names, name)
		}
	}

	return names
}

// composeInvocation returns the docker compose command of a task that runs
// in a service: run --rm in a new container, which starts the services
// that the service depends on, or exec in the running one. The container
// gets the variables of the task by name, from the environment of docker
// compose, so that no value is an argument. It runs on the Docker engine
// of this computer, also in an environment whose compose.host is a server.
func (plan taskPlan) composeInvocation(tty bool) []string {
	settings := plan.compose
	args := []string{"docker", "compose"}
	files, name := settings.Files, settings.ProjectName

	// The Compose project of the environment, unless the task names files
	// of its own, which make up another project.
	if len(files) == 0 && plan.config.Compose != nil {
		files, name = plan.config.Compose.Files, cmp.Or(name, plan.config.Compose.ProjectName)
	}

	if name != "" {
		args = append(args, "--project-name", name)
	}

	if plan.composeAdditions != nil {
		files = plan.composeAdditions.Files
	}

	for _, file := range files {
		args = append(args, "-f", filepath.Join(plan.config.Directory, filepath.FromSlash(file)))
	}

	if plan.composeAdditions != nil {
		args = append(args, "-f", plan.composeAdditions.File.Path)
	}

	if settings.Exec {
		args = append(args, "exec")
	} else {
		args = append(args, "run", "--rm")
	}

	if !tty {
		args = append(args, "-T")
	}

	for _, variable := range plan.taskVariables() {
		name, _, _ := strings.Cut(variable, "=")

		// The directory of the secret files is one of this computer: the
		// Compose file mounts what the service needs.
		if name != project.SecretFilesVariable {
			args = append(args, "-e", name)
		}
	}

	for _, name := range plan.passedSecrets() {
		args = append(args, "-e", name)
	}

	args = append(args, "--", settings.Service)

	return append(args, plan.command...)
}
