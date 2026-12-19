// Package migration checks a project that config migrate converted: it
// compares what the Go version gives each reader of the configuration with
// what the Bash version gave it, without running a tool.
package migration

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/render"
)

// Difference is a value that a reader of the configuration gets from
// taito.yaml and that differs from what taito-config.sh gave it.
type Difference struct {
	// Environment is the environment, or a sample name of a pattern, such
	// as pr-1 for pr-*.
	Environment string
	// Area is the reader: a Compose file, a Terraform module, the
	// secrets or a database.
	Area string
	// Name is the value in the area, such as a variable.
	Name string
	// Bash and Go are the values, and BashSet and GoSet tell whether each
	// version sets the value at all.
	Bash, Go       string
	BashSet, GoSet bool
	// Accepted tells that an --accept pattern matches the difference.
	Accepted bool
}

// Key identifies the difference for --accept, as ENV/AREA/NAME.
func (difference Difference) Key() string {
	return difference.Environment + "/" + difference.Area + "/" + difference.Name
}

// Result is the outcome of a check.
type Result struct {
	// Environments are the names that were compared.
	Environments []string
	// Compared is the number of values that were compared.
	Compared int
	// Differences are the values that differ, in order.
	Differences []Difference
	// Additions are the settings of the sections of taito.yaml that
	// taito-config.sh did not have at all, such as the services of a
	// cloudRun section that a person wrote after the migration. They are
	// not differences: the Bash version had no value to disagree with.
	Additions []Difference
}

// Open returns the differences that are not accepted.
func (result Result) Open() []Difference {
	return slices.DeleteFunc(
		slices.Clone(result.Differences),
		func(difference Difference) bool { return difference.Accepted },
	)
}

// Accept marks the differences whose keys match one of the patterns,
// which are globs in which * also matches a slash.
func (result *Result) Accept(patterns []string) {
	for index, difference := range result.Differences {
		for _, pattern := range patterns {
			if matchKey(pattern, difference.Key()) {
				result.Differences[index].Accepted = true
			}
		}
	}
}

func matchKey(pattern, key string) bool {
	expression := "^" + strings.ReplaceAll(regexp.QuoteMeta(pattern), `\*`, ".*") + "$"
	matched, err := regexp.MatchString(expression, key)

	return err == nil && matched
}

// comparison collects the differences of one environment.
type comparison struct {
	result      *Result
	environment string
}

// value compares one value of an area.
func (compare comparison) value(
	area, name, bash string,
	bashSet bool,
	taito string,
	taitoSet bool,
) {
	compare.result.Compared++

	if bashSet == taitoSet && bash == taito {
		return
	}

	// The value of a credential is not printed, only that it differs.
	if !strings.HasPrefix(name, "values.") && project.CredentialName(name) &&
		!strings.HasSuffix(
			name,
			"_secret",
		) || project.SecretValue(bash) || project.SecretValue(taito) {
		if bashSet {
			bash = "*** (hidden)"
		}

		if taitoSet {
			taito = "*** (hidden, differs)"
		}
	}

	compare.result.Differences = append(compare.result.Differences, Difference{
		Environment: compare.environment, Area: area, Name: name,
		Bash: bash, Go: taito, BashSet: bashSet, GoSet: taitoSet,
	})
}

// Environment compares what config, the configuration of taito.yaml for
// an environment, gives the readers of the project with the settings that
// taito-config.sh gave them, and adds the differences to result.
func Environment(result *Result, config project.Effective, bash map[string]string) {
	bash = project.BashSettings(config.Environment, bash)
	compare := comparison{result: result, environment: config.Environment}
	result.Environments = append(result.Environments, config.Environment)

	if name, set := bash["taito_project"]; set {
		compare.value("project", "name", name, true, config.Name, config.Name != "")
	}

	compare.compose(config, bash)
	compare.secrets(config, bash)
	compare.sections(config, bash)
	compare.terraform(config, bash)
	compare.helm(config, bash)
}

// MissingEnvironment adds the difference of an environment that
// taito-config.sh has and taito.yaml does not: neither by name nor by a
// pattern.
func MissingEnvironment(result *Result, name string) {
	result.Compared++
	result.Differences = append(result.Differences, Difference{
		Environment: name, Area: "environments", Name: name,
		Bash: "an environment of taito_environments", BashSet: true,
	})
}

// composeReference is a ${NAME}, ${NAME:-default} or $NAME reference of a
// Compose file; the second group is the operator of a default or an
// error, with which an unset variable is not a problem of the migration.
var composeReference = regexp.MustCompile(
	`\$\{([A-Za-z_][A-Za-z0-9_]*)(:?[-?+])?|\$([A-Za-z_][A-Za-z0-9_]*)`,
)

// commandValues are the values that Taito sets only while a command
// runs, which the check cannot compare.
var commandValues = []string{project.TaitoImageTag, project.SecretFilesVariable}

// compose compares the variables that the Compose files of the
// environment read: those of the compose section, and those of the tasks
// that run in a Compose service.
func (compare comparison) compose(config project.Effective, bash map[string]string) {
	var files []string

	if config.Compose != nil {
		files = append(files, config.Compose.Files...)
	}

	for _, name := range slices.Sorted(maps.Keys(config.Tasks)) {
		if task := config.Tasks[name]; task.Compose != nil {
			files = append(files, task.Compose.Files...)
		}
	}

	values := config.ProjectValues("")
	files = slices.Compact(slices.Sorted(slices.Values(files)))

	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(config.Directory, filepath.FromSlash(file)))

		if err != nil {
			continue
		}

		seen := map[string]bool{}

		for line := range strings.Lines(string(data)) {
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}

			for _, match := range composeReference.FindAllStringSubmatchIndex(line, -1) {
				name := groupText(line, match, 1) + groupText(line, match, 3)

				if match[0] > 0 && line[match[0]-1] == '$' || seen[name] ||
					slices.Contains(commandValues, name) {
					continue
				}

				seen[name] = true
				old := project.OldName(name, bash)
				bashValue, bashSet := bash[old]
				value, set := values[name]

				// A variable that neither version sets comes from the shell.
				if !bashSet && !set {
					continue
				}

				// Compose reads an unset variable and an empty one alike in
				// ${NAME}, $NAME and the forms with a colon, such as
				// ${NAME:-default}; ${NAME-default} tells them apart.
				if operator := groupText(line, match, 2); !bashSet && set && value == "" &&
					(operator == "" || strings.HasPrefix(operator, ":")) {
					compare.result.Compared++

					continue
				}

				compare.value("compose:"+file, name, bashValue, bashSet, value, set)
			}
		}
	}
}

func groupText(line string, match []int, group int) string {
	if match[2*group] < 0 {
		return ""
	}

	return line[match[2*group]:match[2*group+1]]
}

// secrets compares the secrets and their stores.
func (compare comparison) secrets(config project.Effective, bash map[string]string) {
	stores := project.BashSecretStores(config.Environment, bash)

	for _, alias := range slices.Sorted(maps.Keys(stores)) {
		secret, found := config.Secrets[alias]
		store := ""

		if found {
			store = project.SecretStore(secret)
		}

		// The store of the Bash version is unknown: only the name counts.
		if stores[alias] == "" && found {
			compare.result.Compared++
			continue
		}

		compare.value("secrets", alias, stores[alias], true, store, found)
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		if _, found := stores[alias]; !found {
			compare.value(
				"secrets",
				alias,
				"",
				false,
				project.SecretStore(config.Secrets[alias]),
				true,
			)
		}
	}
}

// sections compares the settings that the typed sections stand for: the
// databases, the links, and the namespace and the project of the
// kubernetes and cloudRun sections.
func (compare comparison) sections(config project.Effective, bash map[string]string) {
	settings, err := project.MigratedSettings(config)

	if err != nil {
		compare.value("sections", "taito.yaml", "", false, err.Error(), true)
		return
	}

	for _, name := range slices.Sorted(maps.Keys(settings)) {
		bashValue, bashSet := bash[name]

		switch {
		case name == "link_urls":
			compare.result.Compared++

			if !project.SameMigratedLinks(settings[name], bashValue) {
				compare.value("links", name, "(the links of taito-config.sh)", bashSet,
					"(other links)", true)
			}
		case strings.HasPrefix(name, "db_"):
			// An empty setting and a setting that is not set are one.
			compare.value(
				"databases",
				name,
				bashValue,
				bashValue != "",
				settings[name],
				settings[name] != "",
			)
		case name == "taito_environments":
		case !bashSet && settings[name] != "":
			compare.result.Compared++
			compare.result.Additions = append(compare.result.Additions, Difference{
				Environment: compare.environment, Area: "sections", Name: name,
				Go: settings[name], GoSet: true,
			})
		default:
			compare.value("sections", name, bashValue, bashSet, settings[name], true)
		}
	}

	// A database of taito-config.sh that taito.yaml does not have at all:
	// its settings are not among those of taito.yaml, so the loop above
	// does not meet them.
	for _, name := range slices.Sorted(maps.Keys(bash)) {
		if !strings.HasPrefix(name, "db_") || !strings.HasSuffix(name, "_name") ||
			bash[name] == "" {
			continue
		}

		if _, found := settings[name]; !found {
			compare.value("databases", name, bash[name], true, "", false)
		}
	}

	// The links of taito-config.sh, when taito.yaml has none: link_urls is
	// then not among the settings of taito.yaml either.
	if _, found := settings["link_urls"]; !found && strings.TrimSpace(bash["link_urls"]) != "" {
		compare.value("links", "link_urls", "(the links of taito-config.sh)", true, "", false)
	}
}

// terraform compares, for each Terraform module, the input variables that
// the module declares, the backend settings and the merged values file.
func (compare comparison) terraform(config project.Effective, bash map[string]string) {
	for _, alias := range slices.Sorted(maps.Keys(config.Deployments.Terraform)) {
		module := config.Deployments.Terraform[alias]
		area := "terraform:" + alias
		directory := filepath.Join(config.Directory, filepath.FromSlash(module.Directory))
		facts := project.BashTerraformModule(config.Directory, module.Directory, bash)
		passed := project.BashTerraformVariables(bash, directory)
		values, err := ops.TerraformVariableValues(config, alias, module, "")

		if err != nil {
			compare.value(area, "variables", "", false, err.Error(), true)
			continue
		}

		for _, variable := range facts.Variables {
			if variable == module.ImageTagVariable ||
				slices.Contains(project.ImageTagVariables(), variable) {
				continue
			}

			bashValue, bashSet := passed[variable]
			value, set := values[variable]

			// What the Bash version set only while a command ran, such as
			// taito_branch, has no value to compare with.
			if !bashSet && project.CommandState(variable) {
				continue
			}

			compare.value(
				area,
				"var."+variable,
				normalizeList(bashValue),
				bashSet,
				normalizeList(value),
				set,
			)
		}

		if facts.Backend != nil {
			backend := map[string]string{}

			for _, setting := range module.BackendSettings() {
				name, value, _ := strings.Cut(setting, "=")
				backend[name] = value
			}

			for _, name := range slices.Sorted(maps.Keys(facts.Backend)) {
				value, set := backend[name]
				compare.value(area, "backend."+name, facts.Backend[name], true, value, set)
			}
		}

		if module.Render != nil {
			compare.rendered(area, config, bash, module.Render.Files)
		}
	}
}

// helm compares the rendered values of the Helm releases.
func (compare comparison) helm(config project.Effective, bash map[string]string) {
	for _, alias := range slices.Sorted(maps.Keys(config.Deployments.Helm)) {
		if release := config.Deployments.Helm[alias]; release.Render != nil {
			compare.rendered("helm:"+alias, config, bash, release.Render.Files)
		}
	}
}

// normalizeList writes a list of strings that either version passes to
// Terraform in one form, so that ["a", "b"] and ["a","b"] are equal.
func normalizeList(value string) string {
	var list []any

	if !strings.HasPrefix(strings.TrimSpace(value), "[") ||
		json.Unmarshal([]byte(value), &list) != nil {
		return value
	}

	data, err := json.Marshal(list)

	if err != nil {
		return value
	}

	return string(data)
}

// rendered compares the values that the files of a render setting give
// with the variables of taito.yaml with those that the Bash version gave
// with the settings of taito-config.sh.
func (compare comparison) rendered(
	area string,
	config project.Effective,
	bash map[string]string,
	files []string,
) {
	sources := make([]string, len(files))

	for index, file := range files {
		sources[index] = filepath.Join(config.Directory, filepath.FromSlash(file))
	}

	values := config.ProjectValues("")
	// The image tag is known only when a command runs.
	values[project.TaitoImageTag] = "IMAGE_TAG"
	rendered, _, err := render.Values(func(name string) (string, bool) {
		value, found := values[name]
		return value, found
	}, sources...)

	if err != nil {
		compare.value(area, "values", "", false, err.Error(), true)
		return
	}

	directory, err := os.MkdirTemp("", "taito-migrate-check-")

	if err != nil {
		return
	}

	defer os.RemoveAll(directory)

	var existing []string

	for _, source := range sources {
		if _, err := os.Stat(source); err == nil {
			existing = append(existing, source)
		}
	}

	merged := filepath.Join(directory, "merged.json")
	err = render.TerraformVariables(io.Discard, func(name string) (string, bool) {
		if slices.Contains(commandValues, name) || name == "taito_build_image_tag" {
			return "IMAGE_TAG", true
		}

		value, found := bash[project.OldName(name, bash)]

		return value, found
	}, merged, existing...)

	var expected map[string]any

	if err == nil {
		var data []byte

		if data, err = os.ReadFile(merged); err == nil {
			err = json.Unmarshal(data, &expected)
		}
	}

	if err != nil {
		compare.value(area, "values", err.Error(), true, "", false)
		return
	}

	// Through JSON, so that both have the types of JSON.
	var actual map[string]any

	if data, err := render.JSON(rendered); err == nil {
		_ = json.Unmarshal(data, &actual)
	}

	bashValues, taitoValues := map[string]string{}, map[string]string{}
	flatten("", expected, bashValues)
	flatten("", actual, taitoValues)

	names := map[string]bool{}

	for name := range bashValues {
		names[name] = true
	}

	for name := range taitoValues {
		names[name] = true
	}

	for _, name := range slices.Sorted(maps.Keys(names)) {
		bashValue, bashSet := bashValues[name]
		value, set := taitoValues[name]
		compare.value(area, "values."+name, bashValue, bashSet, value, set)
	}
}

// flatten writes the leaves of value to values, by dotted path.
func flatten(prefix string, value any, values map[string]string) {
	switch typed := value.(type) {
	case map[string]any:
		if len(typed) == 0 && prefix != "" {
			values[prefix] = "{}"
		}

		for key, child := range typed {
			flatten(strings.TrimPrefix(prefix+"."+key, "."), child, values)
		}
	case []any:
		if len(typed) == 0 {
			values[prefix] = "[]"
		}

		for index, child := range typed {
			flatten(prefix+"["+strconv.Itoa(index)+"]", child, values)
		}
	default:
		values[prefix] = fmt.Sprint(typed)
	}
}

// Sort puts the differences and the additions in the order of a report:
// by environment, area and name.
func (result *Result) Sort() {
	order := func(a, b Difference) int {
		return cmp.Or(
			strings.Compare(a.Environment, b.Environment),
			strings.Compare(path.Clean(a.Area), path.Clean(b.Area)),
			strings.Compare(a.Name, b.Name),
		)
	}

	slices.SortStableFunc(result.Differences, order)
	slices.SortStableFunc(result.Additions, order)
}
