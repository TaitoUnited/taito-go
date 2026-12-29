package docgen

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/extension/remote"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// compile compiles a generated schema with a draft 2020-12 validator.
func compile(t *testing.T, plugin bool) *jsonschema.Schema {
	t.Helper()

	data, err := Schema(plugin)

	if err != nil {
		t.Fatal(err)
	}

	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))

	if err != nil {
		t.Fatal(err)
	}

	compiler := jsonschema.NewCompiler()

	if err := compiler.AddResource("schema.json", document); err != nil {
		t.Fatal(err)
	}

	schema, err := compiler.Compile("schema.json")

	if err != nil {
		t.Fatal(err)
	}

	return schema
}

// validateYAML checks YAML against a schema as an editor would.
func validateYAML(schema *jsonschema.Schema, data []byte) error {
	var value any

	if err := yaml.Unmarshal(data, &value); err != nil {
		return err
	}

	encoded, err := json.Marshal(value)

	if err != nil {
		return err
	}

	document, err := jsonschema.UnmarshalJSON(bytes.NewReader(encoded))

	if err != nil {
		return err
	}

	return schema.Validate(document)
}

// loadExample loads a taito.yaml example with the loader, with empty
// manifests for its local plugins and remote plugins left unfetched.
func loadExample(t *testing.T, content string) error {
	t.Helper()
	t.Setenv("TAITO_HOME", t.TempDir())

	directory := t.TempDir()
	path := filepath.Join(directory, project.ConfigName)

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	sources, err := project.PluginSources(path)

	if err != nil {
		return err
	}

	for _, source := range sources {
		if source.Kind != remote.Local {
			continue
		}

		manifest := filepath.Join(directory, source.Raw)
		name := filepath.Base(filepath.Dir(manifest))

		if err := os.MkdirAll(filepath.Dir(manifest), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(
			manifest,
			[]byte("version: 1\nname: "+name+"\n"),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	// The organization defaults of the defaults example.
	if strings.Contains(content, "organization: taito/") {
		defaults := filepath.Join(directory, "taito", "organization-defaults.yaml")

		if err := os.MkdirAll(filepath.Dir(defaults), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(
			defaults,
			[]byte("version: 1\ntools:\n  versions:\n    terraform: 1.9.8\n"),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	}

	file, err := project.LoadFile(path)

	if err != nil {
		return err
	}

	return file.Validate()
}

func TestExamplesAreValidConfigurations(t *testing.T) {
	schema := compile(t, false)
	examples := maps.Clone(sectionExamples)
	examples["overview"] = configExample

	for _, name := range slices.Sorted(maps.Keys(examples)) {
		if err := loadExample(t, examples[name]); err != nil {
			t.Errorf("%s example: %v", name, err)
		}

		if err := validateYAML(schema, []byte(examples[name])); err != nil {
			t.Errorf("%s example does not match the schema: %v", name, err)
		}
	}

	for _, section := range configSections() {
		if _, found := sectionExamples[section.name]; !found {
			t.Errorf("section %s has no example", section.name)
		}
	}
}

func TestManifestExampleIsValid(t *testing.T) {
	if _, err := extension.ParseManifest([]byte(manifestExample)); err != nil {
		t.Fatal(err)
	}

	if err := validateYAML(compile(t, true), []byte(manifestExample)); err != nil {
		t.Fatal(err)
	}
}

// TestSchemaAcceptsRepositoryConfigurations checks the configurations and
// manifests of the repository that the loader accepts.
func TestSchemaAcceptsRepositoryConfigurations(t *testing.T) {
	for _, test := range []struct {
		pattern string
		plugin  bool
	}{
		{"../../examples/*/taito.yaml", false},
		{"../../examples/*/extensions/*/taito-plugin.yaml", true},
		{"../project/testdata/*/scripts/extension/*/taito-plugin.yaml", true},
	} {
		paths, err := filepath.Glob(test.pattern)

		if err != nil || len(paths) == 0 {
			t.Fatalf("no files match %s: %v", test.pattern, err)
		}

		schema := compile(t, test.plugin)

		for _, path := range paths {
			data, err := os.ReadFile(path)

			if err != nil {
				t.Fatal(err)
			}

			if test.plugin {
				_, err = extension.ParseManifest(data)
			} else {
				var file project.File

				if file, err = project.LoadFile(path); err == nil {
					err = file.Validate()
				}
			}

			if err != nil {
				t.Fatalf("the loader rejects %s: %v", path, err)
			}

			if err := validateYAML(schema, data); err != nil {
				t.Errorf("%s does not match the schema: %v", path, err)
			}
		}
	}
}

func TestSchemaRejectsWhatTheLoaderRejects(t *testing.T) {
	schema := compile(t, false)

	for _, content := range []string{
		"version: 2\n",
		"version: 1\nunknown: true\n",
		"version: 1\ndatabases:\n  db:\n    dialect: oracle\n    host: x\n    name: y\n",
		"version: 1\ndatabases:\n  db:\n    host: x\n    name: y\n",
		"version: 1\nlinks:\n  app:\n    url: https://example.com\n    envSuffix: always\n",
		"version: 1\nenvironments:\n  dev:\n    version: 1\n",
		"version: 1\nenvironments:\n  dev:\n    kubernetes:\n      namespacee: x\n",
		"version: 1\nkubernetes:\n  context: x\n  namespace: Not_A_Label\n",
		"version: 1\ndeployments:\n  lifecycle:\n    deploy: app\n",
		"version: 1\ncompose:\n  files: [../compose.yaml]\n",
		"version: 1\ncompose:\n  files: [a/../../compose.yaml]\n",
		"version: 1\ncompose:\n  files: [/compose.yaml]\n",
		"version: 1\ndeployments:\n  terraform:\n    app: {directory: app, state: ../state}\n",
	} {
		if validateYAML(schema, []byte(content)) == nil {
			t.Errorf("the schema accepts:\n%s", content)
		}

		if loadExample(t, content) == nil {
			t.Errorf("the loader accepts:\n%s", content)
		}
	}
}

// TestFieldsAreDocumented requires a doc comment on every field of
// taito.yaml and of plugin manifests.
func TestFieldsAreDocumented(t *testing.T) {
	seen := map[reflect.Type]bool{}

	var walk func(reflect.Type)

	walk = func(typ reflect.Type) {
		typ, _ = container(typ, "")

		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}

		seen[typ] = true

		for _, f := range fieldsOf(typ) {
			if f.doc() == "" {
				t.Errorf(
					"document %s.%s with a doc comment, then run go generate ./internal/docgen",
					typeKey(f.owner),
					f.goName,
				)
			}

			for _, name := range []string{f.rules.pattern, f.rules.keys, f.rules.values, f.rules.items} {
				if resolved := patternOf(
					f.owner,
					name,
				); name != "" &&
					(resolved.expr == "" || resolved.text == "") {
					t.Errorf("%s.%s: unknown pattern %q", typeKey(f.owner), f.goName, name)
				}
			}

			walk(f.typ)
		}
	}

	for _, root := range []reflect.Type{project.ConfigType(), project.EnvironmentPluginType(), reflect.TypeFor[extension.Manifest]()} {
		walk(root)
	}
}

func TestPagesEscapeMDX(t *testing.T) {
	pages, err := configReference()

	if err != nil {
		t.Fatal(err)
	}

	for name, content := range pages {
		inCode := false

		for line := range strings.Lines(content) {
			if strings.HasPrefix(line, "```") {
				inCode = !inCode
				continue
			}

			if inCode || strings.HasPrefix(line, "{/*") {
				continue
			}

			parts := strings.Split(line, "`")

			for index := 0; index < len(parts); index += 2 {
				text := strings.ReplaceAll(parts[index], `\{`, "")
				text = strings.ReplaceAll(text, `\<`, "")

				if strings.ContainsAny(text, "{<") {
					t.Errorf("%s: unescaped MDX syntax in %q", name, line)
				}
			}
		}
	}
}

func TestArgumentsSplitTheSynopsis(t *testing.T) {
	for use, want := range map[string][]string{
		"proxy TARGET [PORT] [-- COMMAND [ARG ...]]": {"TARGET", "[PORT]", "[-- COMMAND [ARG ...]]"},
		"note TEXT ...":                       {"TEXT ..."},
		"migrate TARGET [SQITCH OPTION ...]":  {"TARGET", "[SQITCH OPTION ...]"},
		"forward TARGET [INDEX] LOCAL:REMOTE": {"TARGET", "[INDEX]", "LOCAL:REMOTE"},
		"links":                               nil,
	} {
		if got := arguments(&cobra.Command{Use: use}); !slices.Equal(got, want) {
			t.Errorf("arguments(%q) = %q, want %q", use, got, want)
		}
	}
}

// TestLocalPathPattern matches the relative paths of localPath, except
// that it also rejects a `..` segment that stays inside the project.
func TestLocalPathPattern(t *testing.T) {
	pattern := regexp.MustCompile(localPathPattern)

	for path, want := range map[string]bool{
		"a": true, "a/b.yaml": true, ".": true, "./a": true, ".env": true, "..a": true, "a/...": true, "a//b": true, "a/": true,
		"": false, "/a": false, "..": false, "../a": false, "a/..": false, "a/../b": false,
	} {
		if got := pattern.MatchString(path); got != want {
			t.Errorf("%q: match %v, want %v", path, got, want)
		}
	}
}

// TestSchemaAcceptsWhatTheLoaderAccepts checks edge cases that the loader
// accepts, such as a port of 0, which is the default port.
func TestSchemaAcceptsWhatTheLoaderAccepts(t *testing.T) {
	schema := compile(t, false)

	for _, content := range []string{
		"version: 1\ndatabases:\n  db: {dialect: postgres, host: x, name: y, port: 0}\n",
		"version: 1\ncompose:\n  files: [./compose.yaml, .env/compose.yaml]\n",
	} {
		if err := loadExample(t, content); err != nil {
			t.Errorf("the loader rejects:\n%s%v", content, err)
		}

		if err := validateYAML(schema, []byte(content)); err != nil {
			t.Errorf("the schema rejects:\n%s%v", content, err)
		}
	}
}

// The schemas of the parts accept what Taito joins with taito.yaml, and
// tell an editor about a setting that does not exist.
func TestPartSchemas(t *testing.T) {
	compileSchema := func(generate func() ([]byte, error)) *jsonschema.Schema {
		data, err := generate()

		if err != nil {
			t.Fatal(err)
		}

		document, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))

		if err != nil {
			t.Fatal(err)
		}

		compiler := jsonschema.NewCompiler()

		if err := compiler.AddResource("schema.json", document); err != nil {
			t.Fatal(err)
		}

		schema, err := compiler.Compile("schema.json")

		if err != nil {
			t.Fatal(err)
		}

		return schema
	}

	part, environment := compileSchema(PartSchema), compileSchema(EnvironmentSchema)

	for name, test := range map[string]struct {
		schema *jsonschema.Schema
		yaml   string
		valid  bool
	}{
		"a section":             {part, "links:\n  app: {url: \"http://localhost\"}\n", true},
		"secrets with defaults": {part, "secretDefaults: {store: file}\nsecrets: {token: {}}\n", true},
		"the environments":      {part, "environments:\n  dev: {branch: dev}\n", true},
		"the header":            {part, "version: 1\n", false},
		"an unknown setting":    {part, "links:\n  app: {colour: red}\n", false},
		"an environment":        {environment, "branch: main\npromote: {from: dev}\n", true},
		"a section of the root": {environment, "zone: {}\n", false},
	} {
		if err := validateYAML(test.schema, []byte(test.yaml)); (err == nil) != test.valid {
			t.Errorf("%s: valid %v, want %v: %v", name, err == nil, test.valid, err)
		}
	}
}

// A list of terminal help stays a list, and a wrapped line of prose that
// starts like an item stays prose.
func TestJoinItems(t *testing.T) {
	for input, want := range map[string]string{
		"Some prose that\nwraps here.":                      "Some prose that wraps here.",
		"  - one item that\n    wraps\n  - another":         "- one item that wraps\n- another",
		"  1. first\n  2. second":                           "1. first\n2. second",
		"The mode is\n0700. It refuses others\n- as prose.": "The mode is 0700. It refuses others - as prose.",
	} {
		if got := joinItems(input); got != want {
			t.Errorf("%q: got %q", input, got)
		}
	}
}
