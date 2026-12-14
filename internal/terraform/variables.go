package terraform

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// storageSettings are the per-bucket settings collected into the taito_storage
// lists, in the order taito::export_storage_attributes collects them. Trimmed
// lists have their whitespace collapsed like `echo ... | xargs`.
var storageSettings = []struct {
	list, setting string
	trim          bool
}{
	{"taito_storages", "name", true},
	{"taito_storage_classes", "class", true},
	{"taito_storage_locations", "location", true},
	{"taito_storage_days", "days", true},
	{"taito_storage_cors", "cors", false},
	{"taito_storage_admins", "admins", false},
	{"taito_storage_object_admins", "object_admins", false},
	{"taito_storage_object_viewers", "object_viewers", false},
	{"taito_backup_locations", "backup_location", true},
	{"taito_backup_days", "backup_days", true},
}

// LegacyEnvironment returns the settings taito::export_terraform_env adds to
// environ for the Terraform module in directory: the Terraform log and plugin
// cache settings, the storage and target lists, and a TF_VAR_ variable for
// every setting whose name contains an inner underscore. A setting ending in
// "s" becomes a list(string) value when the module declares list variables.
func LegacyEnvironment(environ []string, directory string) []string {
	values := map[string]string{}

	var names []string

	for _, entry := range environ {
		name, value, found := strings.Cut(entry, "=")

		if !found {
			continue
		}

		if _, seen := values[name]; !seen {
			names = append(names, name)
		}

		values[name] = value
	}

	var added []string

	set := func(name, value string) {
		if _, seen := values[name]; !seen {
			names = append(names, name)
		}

		values[name] = value
		added = append(added, name+"="+value)
	}

	set("TF_LOG", "INFO")
	set("TF_PLUGIN_CACHE_DIR", filepath.Join(values["HOME"], ".terraform.d", "plugin-cache"))

	if values["taito_storages"] == "" {
		for _, storage := range storageSettings {
			var list strings.Builder

			for _, bucket := range strings.Fields(values["taito_buckets"]) {
				value := values["st_"+bucket+"_"+storage.setting]

				if value == "" {
					value = "-"
				}

				list.WriteString(" " + value)
			}

			value := list.String()

			if storage.trim {
				value = strings.Join(strings.Fields(value), " ")
			}

			set(storage.list, value)
		}
	}

	set("taito_container_targets", values["taito_containers"])
	set("taito_function_targets", values["taito_functions"])

	lists := declaresLists(directory)

	slices.Sort(names)

	for _, name := range names {
		if !exportedAsVariable(name) {
			continue
		}

		variable := "TF_VAR_" + name

		if values[variable] != "" {
			continue
		}

		value := values[name]

		if trimmed := strings.TrimSpace(
			value,
		); lists && strings.HasSuffix(name, "s") && !strings.HasPrefix(trimmed, "{") &&
			!strings.HasPrefix(trimmed, "[") {
			value = listValue(value)
		}

		set(variable, value)
	}

	return added
}

// exportedAsVariable mirrors the name filter of taito::export_terraform_env:
// a character, an underscore and a character, excluding links and functions.
func exportedAsVariable(name string) bool {
	if strings.Contains(name, "BASH_FUNC") || strings.HasPrefix(name, "link_") {
		return false
	}

	for index := 1; index < len(name)-1; index++ {
		if name[index] == '_' {
			return true
		}
	}

	return false
}

func declaresLists(directory string) bool {
	data, err := os.ReadFile(filepath.Join(directory, "variables.tf"))
	return err == nil && strings.Contains(string(data), "list(string)")
}

// listValue formats the words of value as a Terraform list of strings,
// like the Bash export, but with the words escaped as HCL strings so that
// quotes, backslashes and template sequences in them stay literal.
func listValue(value string) string {
	words := strings.Fields(value)

	for index, word := range words {
		words[index] = hclEscaper.Replace(word)
	}

	if len(words) == 0 {
		return "[]"
	}

	return `["` + strings.Join(words, `","`) + `"]`
}

var hclEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "${", "$${", "%{", "%%{")
