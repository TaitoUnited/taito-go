package cli

import (
	"fmt"
	"io"
	"runtime/debug"
)

var runtimeVersion = "development"
var runtimeRevision string

// revision returns the commit that the binary was built from, or "".
func revision() string {
	if runtimeRevision != "" {
		return runtimeRevision
	}

	if build, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range build.Settings {
			if setting.Key == "vcs.revision" {
				return setting.Value
			}
		}
	}

	return ""
}

func writeVersion(out io.Writer) error {
	revision := revision()

	if revision == "" {
		_, err := fmt.Fprintf(out, "%s %s\n", rootName, runtimeVersion)
		return err
	}

	_, err := fmt.Fprintf(out, "%s %s (%s)\n", rootName, runtimeVersion, revision)

	return err
}
