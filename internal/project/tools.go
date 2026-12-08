package project

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// VersionedTools are the tools whose versions a project can require.
var VersionedTools = []string{
	"cloud-sql-proxy", "docker", "docker buildx", "docker compose", "gcloud", "git", "helm", "kubectl", "mysql",
	"psql", "sqitch", "terraform",
}

// Tools tells which versions of the programs that taito runs the project
// needs.
type Tools struct {
	// Image is the tools image that taito runs the tools of the project
	// in, such as an image of your organization with extra tools. A
	// developer who chose host mode (`TAITO_TOOLS=host`) runs the tools
	// from `PATH` instead. The environment variable `TAITO_TOOLS_IMAGE`
	// overrides it.
	Image string `yaml:"image" schema:"pattern=imageReference"`
	// Versions maps tools to the version that the project needs, as a
	// version prefix: `"1.15"` accepts 1.15.0 and 1.15.8 but not 1.16.0,
	// and `"4"` accepts every 4.x version. `taito doctor` lists these
	// tools, and with `--strict` it fails when an installed version
	// differs.
	Versions map[string]string `yaml:"versions" schema:"keyenum=cloud-sql-proxy|docker|docker buildx|docker compose|gcloud|git|helm|kubectl|mysql|psql|sqitch|terraform"`
}

var versionPrefix = regexp.MustCompile(`^\d+(\.\d+){0,2}$`)

func (tools *Tools) validate() error {
	if tools == nil {
		return nil
	}

	var problems []error

	if tools.Image != "" && !validImageReference(tools.Image) {
		problems = append(problems, entry(errors.New("tools.image must be an image reference without spaces"), "tools", "image"))
	}

	for _, name := range slices.Sorted(maps.Keys(tools.Versions)) {
		if !slices.Contains(VersionedTools, name) {
			problems = append(problems, entry(fmt.Errorf("tools.versions has an unknown tool %q; known tools: %s", name, strings.Join(VersionedTools, ", ")),
				"tools", "versions", name))

			continue
		}

		if !versionPrefix.MatchString(tools.Versions[name]) {
			problems = append(problems, entry(fmt.Errorf("tools.versions.%s must be a version such as \"4\", \"1.15\" or \"1.15.8\"", name),
				"tools", "versions", name))
		}
	}

	return errors.Join(problems...)
}

// VersionMatches reports whether version, such as "1.15.8", starts with the
// numbers of required, such as "1.15".
func VersionMatches(required, version string) bool {
	want, have := strings.Split(required, "."), strings.Split(version, ".")

	return len(have) >= len(want) && slices.Equal(want, have[:len(want)])
}
