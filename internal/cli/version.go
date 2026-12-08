package cli

import (
	"fmt"
	"io"
	"runtime/debug"
)

var runtimeVersion = "development"
var runtimeRevision string

func writeVersion(out io.Writer) error {
	revision := runtimeRevision

	if revision == "" {
		if build, ok := debug.ReadBuildInfo(); ok {
			for _, setting := range build.Settings {
				if setting.Key == "vcs.revision" {
					revision = setting.Value
					break
				}
			}
		}
	}

	if revision == "" {
		_, err := fmt.Fprintf(out, "taito-go %s\n", runtimeVersion)
		return err
	}

	_, err := fmt.Fprintf(out, "taito-go %s (%s)\n", runtimeVersion, revision)

	return err
}
