package project

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// UserDefaultsGroup is a group of the settings of a Taito CLI 1.x
// ~/.taito/taito-config.sh, by what becomes of them in the Go version.
type UserDefaultsGroup struct {
	// Reason tells what becomes of the settings of the group.
	Reason string
	// Title names the group in a few words, and Action says what to do
	// with its settings, for the report.
	Title, Action string
	// Names are the settings, sorted.
	Names []string
}

// The groups of MigrateUserDefaults, in the order of the report.
var userDefaultsReasons = []struct {
	reason, title, action string
	match                 func(string) bool
}{
	{
		"settings of the Taito CLI 1.x runtime; the 1.x commands still read them from ~/.taito/taito-config.sh, so leave them there",
		"Settings of the Taito CLI 1.x runtime",
		"The 1.x commands still read them from ~/.taito/taito-config.sh: leave them there.",
		func(name string) bool {
			return slices.Contains(
				[]string{
					"taito_image",
					"taito_global_plugins",
					"taito_global_extensions",
					"taito_mode",
					"taito_util_path",
					"taito_debug",
					"taito_verbose",
				},
				name,
			)
		},
	},
	{
		"defaults of the Taito CLI 1.x project templates (taito project create); taito.yaml has no such settings",
		"Defaults of the 1.x project templates",
		"taito.yaml has no such settings.",
		func(name string) bool { return strings.HasPrefix(name, "template_") },
	},
	{
		"settings of one project or environment; set them in that project's taito.yaml, or in shared organization defaults",
		"Settings of one project or environment",
		"Set them in that project's taito.yaml, or in shared organization defaults.",
		func(name string) bool { return strings.HasPrefix(name, "taito_") },
	},
	{
		"other variables, which taito.yaml has no settings for; export them in your shell profile if your tools need them",
		"Other variables",
		"taito.yaml has no settings for them: export them in your shell profile if your tools need them.",
		func(string) bool { return true },
	},
}

// MigrateUserDefaults drafts ~/.taito/defaults.yaml from the variables that
// a Taito CLI 1.x ~/.taito/taito-config.sh sets. None of them has a
// setting of the user defaults to map to: the 1.x user file holds settings
// of the 1.x runtime, of project templates, and of projects that each
// project's taito.yaml sets. So the draft is version 1 with the settings
// listed in comments by group, without their values, which may be
// credentials, and the groups say what to do with each.
func MigrateUserDefaults(variables map[string]string) ([]byte, []UserDefaultsGroup) {
	groups := make([]UserDefaultsGroup, len(userDefaultsReasons))

	for _, name := range slices.Sorted(maps.Keys(variables)) {
		for index, group := range userDefaultsReasons {
			if group.match(name) {
				groups[index].Names = append(groups[index].Names, name)
				break
			}
		}
	}

	var draft strings.Builder

	draft.WriteString(
		"# Your defaults for the taito.yaml of every project, drafted by '" + cliname.Command + " config migrate --user-defaults'\n" +
			"# from ~/.taito/taito-config.sh. Projects override them, and they are not read in CI/CD.\n" +
			"# See https://taitounited.github.io/taito-go/guides/configure/user-and-organization-defaults/\n" +
			"version: 1\n",
	)

	var result []UserDefaultsGroup

	for index, group := range groups {
		if len(group.Names) == 0 {
			continue
		}

		group.Reason = userDefaultsReasons[index].reason
		group.Title = userDefaultsReasons[index].title
		group.Action = userDefaultsReasons[index].action
		result = append(result, group)

		fmt.Fprintf(&draft, "\n# Not mapped: %s:\n", group.Reason)

		for _, name := range group.Names {
			fmt.Fprintf(&draft, "#   %s\n", name)
		}
	}

	return []byte(draft.String()), result
}
