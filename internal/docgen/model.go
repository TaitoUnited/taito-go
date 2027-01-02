// Package docgen generates the reference documentation of the docs site:
// a page per command group from the Cobra command tree, a page per
// taito.yaml section and the plugin manifest page from the configuration
// types, and JSON Schemas for taito.yaml and taito-plugin.yaml.
//
// Field descriptions come from the doc comments of the configuration
// types. The binary has no sources to read them from, so gencomments copies
// them to comments_gen.go, and a test fails when that file is stale.
package docgen

//go:generate go run ./gencomments

import (
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// rules are the schema tags of a field; see project/schema.go.
type rules struct {
	required, short, unique bool
	enum, keyEnum, require  []string
	pattern, keys, values   string
	items, format, def      string
	min, max, minItems      *int
	maxLength               *int
}

func parseRules(field reflect.StructField) rules {
	r := rules{def: field.Tag.Get("default")}

	for item := range strings.SplitSeq(field.Tag.Get("schema"), ",") {
		key, value, _ := strings.Cut(item, "=")
		number := func() *int { n, _ := strconv.Atoi(value); return &n }

		switch key {
		case "required":
			r.required = true
		case "short":
			r.short = true
		case "unique":
			r.unique = true
		case "enum":
			r.enum = strings.Split(value, "|")
		case "keyenum":
			r.keyEnum = strings.Split(value, "|")
		case "require":
			r.require = strings.Split(value, "|")
		case "pattern":
			r.pattern = value
		case "keys":
			r.keys = value
		case "values":
			r.values = value
		case "items":
			r.items = value
		case "format":
			r.format = value
		case "min":
			r.min = number()
		case "max":
			r.max = number()
		case "minItems":
			r.minItems = number()
		case "maxLength":
			r.maxLength = number()
		}
	}

	return r
}

// field is a YAML field of a configuration struct.
type field struct {
	name   string
	goName string
	typ    reflect.Type
	// owner declares the field, which may be inlined into another struct.
	owner reflect.Type
	rules rules
}

func (f field) doc() string { return docComments[typeKey(f.owner)+"."+f.goName] }

// fieldsOf lists the YAML fields of a struct in declaration order, with
// inline structs expanded.
func fieldsOf(t reflect.Type) []field {
	var fields []field

	for index := range t.NumField() {
		structField := t.Field(index)
		name, options, _ := strings.Cut(structField.Tag.Get("yaml"), ",")

		switch {
		case !structField.IsExported() || name == "-",
			structField.Tag.Get("schema") == "internal":
		case strings.Contains(options, "inline"):
			required := parseRules(structField).require

			for _, inner := range fieldsOf(structField.Type) {
				inner.rules.required = inner.rules.required || slices.Contains(required, inner.name)
				fields = append(fields, inner)
			}
		default:
			if name == "" {
				name = strings.ToLower(structField.Name)
			}

			fields = append(
				fields,
				field{
					name:   name,
					goName: structField.Name,
					typ:    structField.Type,
					owner:  t,
					rules:  parseRules(structField),
				},
			)
		}
	}

	return fields
}

// typeKey names a type as the doc comment table does: package.Type.
func typeKey(t reflect.Type) string { return path.Base(t.PkgPath()) + "." + t.Name() }

func typeDoc(t reflect.Type) string { return docComments[typeKey(t)] }

var nodeType = reflect.TypeFor[yaml.Node]()

// The types of taito.yaml that are written in more than one form: a
// command is a string or a list, value paths a string or a list, and a step
// a command or a mapping.
var (
	commandType = reflect.TypeFor[project.Command]()
	// valuePaths is one value path or a list of them.
	valuePaths = reflect.TypeFor[project.ValuePaths]()
	stepTypes  = []reflect.Type{
		reflect.TypeFor[project.Step](), reflect.TypeFor[project.Action](),
		reflect.TypeFor[project.Precondition](),
	}
)

// manifestTasks is the type of the tasks of a plugin manifest, which the
// manifest keeps as a YAML node for the project package to decode.
var manifestTasks = reflect.TypeFor[map[string]project.Task]()

// elem returns t without pointers, and the type of plugin manifest tasks
// for a YAML node.
func elem(t reflect.Type) reflect.Type {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	if t == nodeType {
		return manifestTasks
	}

	return t
}

// pattern is a regular expression of a schema tag and how the reference
// describes it.
type pattern struct{ expr, text string }

// patternOf resolves a pattern name of a field of owner: the expressions of
// the package that validates owner, then the ones docgen spells out.
func patternOf(owner reflect.Type, name string) pattern {
	own, other := project.Patterns(), extension.Patterns()
	texts, otherTexts := projectPatternTexts, extensionPatternTexts

	if owner.PkgPath() == reflect.TypeFor[extension.Manifest]().PkgPath() {
		own, other, texts, otherTexts = other, own, otherTexts, texts
	}

	if expression, found := own[name]; found {
		return pattern{expression.String(), texts[name]}
	}

	if extra, found := extraPatterns[name]; found {
		return extra
	}

	// Projects give plugins settings that the manifests declare.
	if expression, found := other[name]; found {
		return pattern{expression.String(), otherTexts[name]}
	}

	return pattern{}
}

var projectPatternTexts = map[string]string{ //nolint:gosec // descriptions of patterns, such as secretGroup, not credentials
	"name":            "letters, digits, `.`, `_` and `-`, starting with a letter or digit",
	"taskReference":   "the name of a task, which may hold `${ITEM}` in a step with `for`",
	"platform":        "`darwin`, `linux` or `windows`",
	"duration":        "a time with a unit, such as `90s`, `10m` or `1h30m`",
	"branch":          "the name of a Git branch: letters, digits, `.`, `_`, `-` and `/`, starting with a letter, digit or `_`",
	"environment":     "an environment name, or a pattern: a prefix that ends in `-`, `.` or `_`, and a trailing `*`, such as `pr-*`",
	"variable":        "an environment variable name: letters, digits and `_`, not starting with a digit",
	"projectVariable": "letters, digits and `_`, not starting with a digit or, in any case, with `TAITO_`; not a variable that the tools read themselves, such as `PATH`, `HOME` or one that starts with `COMPOSE_`, `DOCKER_`, `TF_` or `HELM_`",
	"backendSetting":  "letters, digits, `_` and `-`, starting with a letter or `_`",
	"dnsLabel":        "a lowercase DNS label: lowercase letters, digits and `-`, starting and ending with a letter or digit",
	"composeProject":  "lowercase letters, digits, `_` and `-`, starting with a letter or digit",
	"composeHost":     "an SSH URL, `ssh://[USER@]HOST[:PORT]`",
	"hostPath":        "an absolute path on the server, without whitespace",
	"registryServer":  "the host of a registry, with an optional `:PORT`, such as `registry.example.com`",
	"secretGroup":     "a group name or ID: letters, digits, `.`, `_` and `-`, starting with a letter, digit or `_`",
	"zone":            "lowercase letters, digits and `-`, starting with a letter, at most 63 characters",
	"legacyPlugin":    "letters, digits and `_ . / ~ # @ : -`, starting with a letter or digit",
	"sshDestination":  "`[USER@]HOST`: letters, digits, `.`, `_` and `-`, and `:` in an IPv6 address; not starting with `-`",
	"pluginStore":     "`STORE` or `PLUGIN/STORE`: lowercase letters, digits, `_` and `-`",
	"locale":          "a locale of the server: letters, digits, `_`, `.`, `@` and `-`, such as `fi_FI.UTF-8`",
	"legacyVariable":  "a lowercase Bash setting such as `taito_vc_repository`; not one that the runtime sets, such as `taito_env`, `taito_project`, `taito_plugins` or `taito_go_*`",
}

var extensionPatternTexts = map[string]string{
	"name":        "lowercase letters, digits, `_` and `-`, starting with a letter or digit",
	"command":     "lowercase words of letters, digits and `-`, separated by single spaces, such as `vault login`",
	"stepName":    "lowercase letters, digits, `.`, `_` and `-`, starting with a letter or digit",
	"variable":    "an environment variable name: letters, digits and `_`, not starting with a digit",
	"settingName": "letters, digits, `_` and `-`, starting with a letter",
}

// localSegment is a path segment other than `..`, without lookahead, which
// the JSON Schema guidance on portable patterns leaves out.
const localSegment = `([^./][^/]*|\.[^./][^/]*|\.\.[^/]+|\.)`

// localPathPattern matches a relative path without a `..` segment.
const localPathPattern = `^` + localSegment + `(/` + localSegment + `?)*$`

var extraPatterns = map[string]pattern{
	"relativePath": {localPathPattern, "a path relative to the project root, without `..`"},
	"noSpace":      {`^\S*$`, "no whitespace"},
	"pulumiStack": {
		`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`,
		"a stack name: letters, digits, `.`, `_` and `-`, starting with a letter or digit",
	},
	"imageReference": {
		`^[^\s-]\S*$`,
		"an image reference without whitespace, not starting with `-`",
	},
	"controller": {
		`^(deployment|statefulset|daemonset)/[a-zA-Z0-9][a-zA-Z0-9._-]*$`,
		"`deployment/NAME`, `statefulset/NAME` or `daemonset/NAME`",
	},
	"valuePath": {
		`^[a-zA-Z0-9][a-zA-Z0-9_-]*(\.[a-zA-Z0-9][a-zA-Z0-9_-]*)*$`,
		"dot-separated names, such as `image.tag`",
	},
	"secretEnv": {
		`^[A-Za-z_][A-Za-z0-9_]*=.+$`,
		"`VARIABLE=SECRET`, where SECRET names a secret of the project",
	},
}
