package extension

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Setting declares a value that a project gives a plugin in taito.yaml.
type Setting struct {
	// Type is the type of the value: `string`, `number`, `boolean` or `list`
	// (a list of strings).
	Type string `yaml:"type" schema:"required,enum=string|number|boolean|list"`
	// Required makes projects give the setting a value. A required setting
	// has no default.
	Required bool `yaml:"required,omitempty"`
	// Default is the value when a project gives none. It has the type of
	// the setting.
	Default any `yaml:"default,omitempty"`
	// Description tells project authors what the setting does.
	Description string `yaml:"description,omitempty"`
}

var settingNamePattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]*$`)

// settingTypes are the types that a setting can have.
var settingTypes = []string{"string", "number", "boolean", "list"}

// check returns the problems of a setting declaration.
func (setting Setting) check() error {
	switch {
	case !slices.Contains(settingTypes, setting.Type):
		return fmt.Errorf("set type to %s", strings.Join(settingTypes, ", "))
	case setting.Required && setting.Default != nil:
		return errors.New("a required setting has no default")
	case setting.Default != nil:
		if _, err := setting.Convert(setting.Default); err != nil {
			return fmt.Errorf("default: %w", err)
		}
	}

	return nil
}

// Convert checks that a value decoded from YAML or JSON has the type of the
// setting and returns it as a string, a number (int or float64), a bool or
// a []string.
func (setting Setting) Convert(value any) (any, error) {
	ok := false

	switch setting.Type {
	case "string":
		_, ok = value.(string)
	case "number":
		switch value.(type) {
		case int, int64, uint64, float64:
			ok = true
		}
	case "boolean":
		_, ok = value.(bool)
	case "list":
		items, isList := value.([]any)
		list := make([]string, 0, len(items))

		for _, item := range items {
			if text, isString := item.(string); isString {
				list = append(list, text)
			}
		}

		if isList && len(list) == len(items) {
			return list, nil
		}
	}

	if !ok {
		return nil, fmt.Errorf(
			"want a %s, got %s",
			settingDescription(setting.Type),
			describeValue(value),
		)
	}

	return value, nil
}

func settingDescription(kind string) string {
	if kind == "list" {
		return "list of strings"
	}

	return kind
}

func describeValue(value any) string {
	switch value.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case int, int64, uint64, float64:
		return "a number"
	case []any:
		return "a list with other values than strings"
	case map[string]any:
		return "a mapping"
	default:
		return fmt.Sprintf("%T", value)
	}
}

// DefaultSettings returns the defaults of the settings that have one.
func (manifest *Manifest) DefaultSettings() map[string]any {
	defaults := map[string]any{}

	for name, setting := range manifest.Settings {
		if setting.Default != nil {
			defaults[name], _ = setting.Convert(setting.Default)
		}
	}

	return defaults
}

// RequiredSettings lists the settings that a project must give, in name
// order. A required setting has no default.
func (manifest *Manifest) RequiredSettings() []string {
	var required []string

	for _, name := range manifest.SettingNames() {
		if manifest.Settings[name].Required {
			required = append(required, name)
		}
	}

	return required
}

// SettingNames lists the declared settings in name order.
func (manifest *Manifest) SettingNames() []string {
	return slices.Sorted(maps.Keys(manifest.Settings))
}

// Suggest returns the candidate closest to name, or an empty string when
// none is close.
func Suggest(name string, candidates []string) string {
	best, distance := "", len(name)/3+1

	for _, candidate := range candidates {
		if current := EditDistance(name, candidate); current < distance {
			best, distance = candidate, current
		}
	}

	return best
}

// EditDistance is the Levenshtein distance of a and b.
func EditDistance(a, b string) int {
	previous := make([]int, len(b)+1)

	for index := range previous {
		previous[index] = index
	}

	for i := range len(a) {
		current := make([]int, len(b)+1)
		current[0] = i + 1

		for j := range len(b) {
			cost := 1

			if a[i] == b[j] {
				cost = 0
			}

			current[j+1] = min(previous[j+1]+1, current[j]+1, previous[j]+cost)
		}

		previous = current
	}

	return previous[len(b)]
}

// Patterns returns the expressions that manifest validation checks names
// with, by the pattern names of schema tags (see project.Patterns).
func Patterns() map[string]*regexp.Regexp {
	return map[string]*regexp.Regexp{
		"name":        namePattern,
		"command":     commandPattern,
		"stepName":    stepNamePattern,
		"variable":    variablePattern,
		"settingName": settingNamePattern,
	}
}
