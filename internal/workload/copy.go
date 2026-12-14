package workload

import (
	"fmt"
	"strings"
)

func ValidateCopyPaths(args []string) error {
	if len(args) != 2 || args[0] == "" || args[1] == "" {
		return fmt.Errorf("copy requires a source and destination path")
	}

	return nil
}

func ContainerCopyArgs(
	operation, target string,
	paths []string,
	kubernetes bool,
) ([]string, error) {
	local, remote := paths[0], paths[1]

	if operation == "copy-from" {
		local, remote = remote, local
	}

	if strings.ContainsRune(local, ':') {
		if kubernetes {
			return nil, fmt.Errorf(
				"kubectl copy cannot use a local path containing a colon: %q",
				local,
			)
		}

		if !strings.HasPrefix(local, "/") && !strings.HasPrefix(local, "./") {
			local = "./" + local
		}
	}

	remote = target + ":" + remote

	if operation == "copy-from" {
		return []string{remote, local}, nil
	}

	return []string{local, remote}, nil
}
