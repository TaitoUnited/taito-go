package docgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// SchemaBase is where the docs site publishes the JSON Schemas.
const SchemaBase = "https://taitounited.github.io/taito-go/schema/"

type object = map[string]any

// schemas builds JSON Schema definitions from configuration types. An
// overlay definition describes an environment override: nothing is
// required and null removes a setting.
type schemas struct {
	defs object
	// named tells which type has a name in defs: two packages may have a
	// type of one name.
	named map[string]reflect.Type
}

// The schema files, besides those of taito.yaml and taito-plugin.yaml.
const (
	// PartSchemaFile is the schema of a part of the configuration, a file
	// of .taito with a section of taito.yaml.
	PartSchemaFile = "taito-part.schema.json"
	// EnvironmentSchemaFile is the schema of a file of taito/environments,
	// with the settings of one environment.
	EnvironmentSchemaFile = "taito-environment.schema.json"
)

// configRoot is the schema of the mapping of taito.yaml, with the
// definition of an environment in the definitions of s.
func configRoot(s *schemas) object {
	root := s.structure(project.ConfigType(), false)
	root["properties"].(object)["environments"] = object{
		"description": environmentsDoc,
		"type":        []any{"object", "null"},
		"propertyNames": object{
			"pattern": patternOf(project.ConfigType(), "environment").expr,
		},
		"additionalProperties": nullable(object{"$ref": "#/$defs/Environment"}),
	}
	s.defs["Environment"] = s.environment()

	return root
}

// ConfigSchema returns the JSON Schema of taito.yaml.
func ConfigSchema() ([]byte, error) {
	s := &schemas{defs: object{}}

	return document(
		configRoot(s),
		"taito.schema.json",
		"taito.yaml",
		"The project configuration of Taito Go.",
		s.defs,
	)
}

// PartSchema returns the JSON Schema of a part of the configuration: the
// sections of taito.yaml that a part can hold, none of them required.
// Which sections one file may set depends on its name, which a schema
// cannot tell; Taito checks that.
func PartSchema() ([]byte, error) {
	s := &schemas{defs: object{}}
	root := configRoot(s)
	sections := project.PartSections()

	delete(root, "required")

	for name := range root["properties"].(object) {
		if !slices.Contains(sections, name) {
			delete(root["properties"].(object), name)
		}
	}

	return document(
		root,
		PartSchemaFile,
		"A part of taito.yaml",
		"A file of the "+project.PartsDirectory+" directory of a project, which holds a section of taito.yaml.",
		s.defs,
	)
}

// EnvironmentSchema returns the JSON Schema of a file of the environments
// directory of the parts: the settings of one environment.
func EnvironmentSchema() ([]byte, error) {
	s := &schemas{defs: object{}}
	root := s.environment()
	root["type"] = []any{"object", "null"}

	return document(
		root,
		EnvironmentSchemaFile,
		"An environment of taito.yaml",
		"A file of "+project.PartsDirectory+"/environments in a project, which holds the settings of the "+
			"environment that it is named after.",
		s.defs,
	)
}

// ManifestSchema returns the JSON Schema of taito-plugin.yaml.
func ManifestSchema() ([]byte, error) {
	s := &schemas{defs: object{}}
	root := s.structure(reflect.TypeFor[extension.Manifest](), false)

	return document(
		root,
		"taito-plugin.schema.json",
		"taito-plugin.yaml",
		"The manifest of a Taito Go plugin.",
		s.defs,
	)
}

func document(root object, file, title, description string, defs object) ([]byte, error) {
	root["$schema"] = "https://json-schema.org/draft/2020-12/schema"
	root["$id"] = SchemaBase + file
	root["title"] = title
	root["description"] = description
	root["$defs"] = defs

	var out bytes.Buffer

	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	err := encoder.Encode(root)

	return out.Bytes(), err
}

// environment is the definition of an entry of environments: the sections
// that an environment can override, and plugin settings by plugin name.
func (s *schemas) environment() object {
	properties := object{}

	for _, f := range fieldsOf(project.ConfigType()) {
		if !slices.Contains(project.RootOnly(), f.name) {
			properties[f.name] = s.property(f, true)
		}
	}

	properties["extends"] = object{
		"description": extendsDoc,
		"type":        "string",
		"pattern":     patternOf(project.ConfigType(), "name").expr,
	}

	properties["plugins"] = object{
		"description":          environmentPluginsDoc,
		"type":                 []any{"object", "null"},
		"additionalProperties": nullable(s.ref(project.EnvironmentPluginType(), false)),
	}

	return object{
		"description":          "Settings of one environment, deep-merged onto the base configuration.",
		"type":                 "object",
		"additionalProperties": false,
		"properties":           properties,
	}
}

func (s *schemas) ref(t reflect.Type, overlay bool) object {
	name := definitionName(t, overlay)

	// A type whose name another package took gets the name of its own
	// package before it, such as ProjectStep.
	if other, taken := s.named[name]; taken && other != t {
		pkg := path.Base(t.PkgPath())
		name = string(unicode.ToUpper(rune(pkg[0]))) + pkg[1:] + name

		if other, taken := s.named[name]; taken && other != t {
			panic(fmt.Sprintf("two types of the schema are named %s", name))
		}
	}

	if s.named == nil {
		s.named = map[string]reflect.Type{}
	}

	s.named[name] = t

	if _, found := s.defs[name]; !found {
		s.defs[name] = nil
		s.defs[name] = s.structure(t, overlay)
	}

	return object{"$ref": "#/$defs/" + name}
}

func definitionName(t reflect.Type, overlay bool) string {
	name := t.Name()

	if t == project.EnvironmentPluginType() {
		name = "EnvironmentPlugin"
	}

	name = string(unicode.ToUpper(rune(name[0]))) + name[1:]

	if overlay {
		name += "Overlay"
	}

	return name
}

// structure describes a struct. A struct with a short field may also be
// given as the value of that field.
func (s *schemas) structure(t reflect.Type, overlay bool) object {
	properties := object{}
	schema := object{"type": "object", "additionalProperties": false, "properties": properties}

	var required []string
	var short *field

	for _, f := range fieldsOf(t) {
		properties[f.name] = s.property(f, overlay)

		if f.rules.required && !overlay {
			required = append(required, f.name)
		}

		if f.rules.short {
			short = &f
		}
	}

	if len(required) > 0 {
		schema["required"] = required
	}

	description := sentences("", typeDoc(t))

	if short != nil {
		schema = object{"anyOf": []any{s.value(short.typ, short.rules, short.owner, false), schema}}
	}

	if description != "" {
		schema["description"] = description
	}

	return schema
}

func (s *schemas) property(f field, overlay bool) object {
	schema := s.value(f.typ, f.rules, f.owner, overlay)

	if overlay {
		schema = nullable(schema)
	}

	if description := describe(f); description != "" {
		schema["description"] = description
	}

	if value, ok := defaultValue(f); ok {
		schema["default"] = value
	}

	return schema
}

// value describes a value of type t with the rules of its field.
func (s *schemas) value(t reflect.Type, r rules, owner reflect.Type, overlay bool) object {
	if elem(t) == manifestTasks && t != manifestTasks {
		return s.value(manifestTasks, rules{keys: "name"}, reflect.TypeFor[project.Task](), overlay)
	}

	t = elem(t)

	switch {
	case t == commandType:
		return object{"anyOf": commandForms()}
	case t == valuePaths:
		path := s.value(reflect.TypeFor[string](), rules{pattern: r.pattern}, owner, false)

		return object{"anyOf": []any{
			path,
			object{"type": "array", "items": path, "minItems": 1, "uniqueItems": true},
		}}
	case slices.Contains(stepTypes, t):
		return object{"anyOf": append(commandForms(), s.ref(t, false))}
	}

	switch t.Kind() {
	case reflect.Struct:
		return s.ref(t, overlay)
	case reflect.String:
		schema := object{"type": "string"}

		if r.enum != nil {
			schema["enum"] = r.enum
		}

		if r.pattern != "" {
			schema["pattern"] = withVariables(patternOf(owner, r.pattern).expr)
		}

		// A value with a variable, such as https://${env.name}.example.com,
		// is no valid URI until the variable is replaced, so it is accepted
		// as it is, and validation checks it after the replacement.
		if r.format != "" {
			schema["anyOf"] = []object{{"format": r.format}, {"pattern": variableExpression}}
		}

		if r.maxLength != nil {
			schema["maxLength"] = *r.maxLength
		}

		return schema
	case reflect.Int:
		schema := object{"type": "integer"}

		if r.enum != nil {
			values := make([]int, len(r.enum))

			for index, value := range r.enum {
				values[index], _ = strconv.Atoi(value)
			}

			schema["enum"] = values
		}

		if r.min != nil {
			schema["minimum"] = *r.min
		}

		if r.max != nil {
			schema["maximum"] = *r.max
		}

		return schema
	case reflect.Bool:
		return object{"type": "boolean"}
	case reflect.Slice:
		schema := object{
			"type":  "array",
			"items": s.value(t.Elem(), rules{pattern: r.items}, owner, false),
		}

		if r.minItems != nil {
			schema["minItems"] = *r.minItems
		}

		if r.unique {
			schema["uniqueItems"] = true
		}

		return schema
	case reflect.Map:
		values := s.value(t.Elem(), rules{pattern: r.values, minItems: r.minItems}, owner, overlay)

		if overlay {
			values = nullable(values)
		}

		schema := object{"type": "object", "additionalProperties": values}

		switch {
		case r.keys != "":
			schema["propertyNames"] = object{"pattern": patternOf(owner, r.keys).expr}
		case r.keyEnum != nil:
			schema["propertyNames"] = object{"enum": r.keyEnum}
		}

		return schema
	default:
		return object{}
	}
}

// commandForms are the two ways to write a command: a string, which a
// shell runs, and a list of an executable and its arguments.
func commandForms() []any {
	return []any{
		object{"type": "string", "minLength": 1},
		object{"type": "array", "items": object{"type": "string"}, "minItems": 1},
	}
}

// nullable lets an environment set a value to null, which removes it.
func nullable(schema object) object {
	return object{"anyOf": []any{schema, object{"type": "null"}}}
}

// defaultValue returns the default of a field when it is a value rather
// than a description.
func defaultValue(f field) (any, bool) {
	switch elem(f.typ).Kind() {
	case reflect.Int:
		value, err := strconv.Atoi(f.rules.def)
		return value, err == nil
	case reflect.String:
		return f.rules.def, slices.Contains(f.rules.enum, f.rules.def)
	default:
		return nil, false
	}
}

// variableExpression matches a string value with a variable:
// ${env.name}, ${env.suffix}, ${project.name}, ${var.NAME} of the
// variables section, or one of the ${secret.*} variables of the store
// settings of secrets.
const variableExpression = `\$\{(?:env\.(?:name|suffix)|project\.name|var\.[a-zA-Z_][a-zA-Z0-9_]*|secret\.(?:name|group|property))\}`

// withVariables extends the pattern of a string value to also accept a
// value with a variable, which validation checks once it is replaced.
func withVariables(expression string) string {
	return "(?:" + expression + ")|" + variableExpression
}

// describe returns the doc comment of a field as a description: without
// the Go name that starts it, as in "Port is the port" or "Files are".
func describe(f field) string { return sentences(f.goName, f.doc()) }

func sentences(goName, doc string) string {
	if goName == "" || !strings.HasPrefix(doc, goName+" ") {
		return doc
	}

	rest := strings.TrimPrefix(doc, goName+" ")

	for _, verb := range []string{"is ", "are "} {
		rest = strings.TrimPrefix(rest, verb)
	}

	return string(unicode.ToUpper(rune(rest[0]))) + rest[1:]
}

const environmentsDoc = "Environments override the base configuration by environment name, such as dev or prod, " +
	"or by pattern, such as pr-*, for environments that CI creates by name. " +
	"Each entry is deep-merged onto the base settings: mappings merge key by key, null removes a setting, " +
	"and lists and other values replace the base value. An environment cannot set version, name, defaults, environments or zone."

const extendsDoc = "The environment, by name, whose overrides this one starts from, before its own: " +
	"a pattern such as pr-* that extends dev gets the settings of dev with its own changes."

const environmentPluginsDoc = "Plugin settings for the environment, by plugin name. " +
	"They are merged onto the settings that plugins gives the plugin."
