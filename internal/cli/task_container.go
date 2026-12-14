package cli

import (
	"encoding/csv"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// invocation returns the command line for the task. Container tasks get a
// TTY when tty is set.
func (plan taskPlan) invocation(tty bool) ([]string, error) {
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

	for _, name := range plan.secretEnv {
		args = append(args, "--env", name)
	}

	for _, name := range sortedKeys(plan.secretRefs) {
		args = append(args, "--env", name)
	}

	args = append(args, "--entrypoint", plan.command[0], plan.image)

	return append(args, plan.command[1:]...), nil
}
