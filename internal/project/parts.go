package project

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// A project may keep sections of its configuration in files of their own,
// the parts, in the directory PartsDirectory next to taito.yaml:
//
//	.taito/databases.yaml          the databases section
//	.taito/secrets.yaml            secrets, and secretDefaults if it likes
//	.taito/environments.yaml       the environments section
//	.taito/environments/prod.yaml  the settings of the environment prod
//
// A part is a fragment of taito.yaml: it holds the key of its section, as
// taito.yaml would. A section, and an environment, is set in one file only,
// so that there is no order of precedence between the files. The parts are
// joined with taito.yaml before anything else reads the configuration,
// which is then checked as one file.
const (
	// PartsDirectory is the directory of the parts, next to taito.yaml.
	PartsDirectory = ".taito"
	// environmentsKey is the section of the environments, and the name of
	// the directory in PartsDirectory with a file for each environment.
	environmentsKey = "environments"
)

// partExtensions are the extensions of a part, the preferred one first.
var partExtensions = []string{".yaml", ".yml"}

// partOnly lists the keys that stay in taito.yaml: what tells that the
// file is a configuration, what the project is, and which other files it
// reads.
var partOnly = []string{"version", "name", "defaults", "legacy"}

// partExtras are the keys that the part of a section may set besides its
// own: the defaults of the secrets belong with the secrets.
var partExtras = map[string][]string{"secrets": {"secretDefaults"}}

// PartSections lists the sections that can be a part, in the order of
// taito.yaml.
func PartSections() []string {
	var sections []string

	for field := range reflect.TypeFor[config]().Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("yaml"), ",")

		if name != "" && name != "-" && !slices.Contains(partOnly, name) {
			sections = append(sections, name)
		}
	}

	return append(sections, environmentsKey)
}

// Parts lists the files of PartsDirectory that were joined with
// taito.yaml, sorted by path.
func (file File) Parts() []string { return slices.Clone(file.parts) }

// Joined returns the configuration as one taito.yaml: the file with its
// parts, as they are written, with the comments, and before defaults are
// merged and variables replaced.
func (file File) Joined() ([]byte, error) {
	var output bytes.Buffer

	encoder := yaml.NewEncoder(&output)
	encoder.SetIndent(2)

	if err := encoder.Encode(collapseSecretTypes(file.document)); err != nil {
		return nil, fmt.Errorf("write the configuration: %w", err)
	}

	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("write the configuration: %w", err)
	}

	return output.Bytes(), nil
}

// addParts joins the parts of the project with document, the mapping of
// taito.yaml, and records their nodes with the path of their file, so that
// a problem names the file that it is in.
func (file *File) addParts(document *yaml.Node) error {
	directory := filepath.Join(filepath.Dir(file.Path), PartsDirectory)

	// The directory of the user's own files has the same name: a project
	// in the home directory has no parts.
	if home, err := os.UserHomeDir(); err == nil &&
		sameFile(directory, filepath.Join(home, PartsDirectory)) {
		return nil
	}

	entries, err := os.ReadDir(directory)

	if err != nil {
		if errors.Is(err, os.ErrNotExist) || !isDirectory(directory) {
			return nil
		}

		return fmt.Errorf("read the parts of the configuration: %w", err)
	}

	file.partNodes = map[*yaml.Node]string{}
	sections := PartSections()
	organization := organizationDefaults(document, filepath.Dir(file.Path))

	var problems []error

	// seen tells the two files of a section apart: databases.yaml and
	// databases.yml.
	seen := map[string]string{}

	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		section, isPart := partName(entry.Name())

		switch {
		case entry.IsDir() || !isPart || path == organization:
			// Other files, such as a README, are not parts, and neither
			// is the defaults file that taito.yaml names.
			continue
		case !slices.Contains(sections, section):
			problems = append(problems, fmt.Errorf(
				"%s: %s is not a section of %s that can be a part; the sections are %s",
				path, section, ConfigName, strings.Join(sections, ", "),
			))

			continue
		case seen[section] != "":
			problems = append(problems, fmt.Errorf(
				"%s: the section %s is also in %s; keep one of the two files",
				path, section, seen[section],
			))

			continue
		}

		seen[section] = path
		problems = append(problems, file.addPart(document, path, section)...)
	}

	problems = append(problems, file.addEnvironmentParts(document, directory)...)

	return errors.Join(problems...)
}

// organizationDefaults returns the path of the organization defaults that
// document names, when that is a file of the project in directory. Projects
// kept such a file in the directory of the parts before there were parts.
func organizationDefaults(document *yaml.Node, directory string) string {
	index := keyIndex(document, "defaults")

	if index < 0 {
		return ""
	}

	settings := dereference(document.Content[index+1])

	if settings == nil || settings.Kind != yaml.MappingNode {
		return ""
	}

	if index = keyIndex(settings, "organization"); index < 0 {
		return ""
	}

	name := dereference(settings.Content[index+1])

	if name == nil || name.Kind != yaml.ScalarNode || !localPath(name.Value) {
		return ""
	}

	return filepath.Join(directory, name.Value)
}

// partName returns the section that a file of PartsDirectory is the part
// of, by its name without the extension.
func partName(name string) (string, bool) {
	for _, extension := range partExtensions {
		if section, found := strings.CutSuffix(name, extension); found && section != "" {
			return section, true
		}
	}

	return "", false
}

// addPart joins the part of section at path with document.
func (file *File) addPart(document *yaml.Node, path, section string) []error {
	part, err := readPart(path)

	if err != nil {
		return []error{err}
	}

	src := source{path: path}

	if part == nil || part.Kind != yaml.MappingNode || len(part.Content) == 0 {
		return []error{fmt.Errorf(
			"%s: the part is empty; set %s: in it, as in %s, or remove the file",
			path, section, ConfigName,
		)}
	}

	record(part, path, file.partNodes)
	dropSchemaComment(part)

	allowed := append([]string{section}, partExtras[section]...)

	var problems []error

	for index := 0; index+1 < len(part.Content); index += 2 {
		key, value := part.Content[index], part.Content[index+1]

		switch existing := keyIndex(document, key.Value); {
		case !slices.Contains(allowed, key.Value):
			problems = append(problems, src.report(positioned(key, fmt.Errorf(
				"%s cannot be set in this part, which is for %s; set it in %s",
				key.Value, strings.Join(allowed, " and "), file.placeOf(key.Value),
			))))
		case existing >= 0:
			at := document.Content[existing]
			problems = append(problems, src.report(positioned(key, fmt.Errorf(
				"%s is also set in %s at line %d; keep it in one file",
				key.Value, file.fileOf(at), at.Line,
			))))
		default:
			document.Content = append(document.Content, key, value)
		}
	}

	if len(problems) == 0 {
		file.parts = append(file.parts, path)
	}

	return problems
}

// placeOf names where a key that a part may not set belongs.
func (file File) placeOf(key string) string {
	if slices.Contains(PartSections(), key) {
		return filepath.Join(PartsDirectory, key+partExtensions[0]) + " or " + ConfigName
	}

	return ConfigName
}

// fileOf returns the file that node was read from.
func (file File) fileOf(node *yaml.Node) string {
	if path, found := file.partNodes[node]; found {
		return path
	}

	return file.Path
}

// addEnvironmentParts joins the files of the environments directory with
// the environments section of document: each file holds the settings of
// the environment that it is named after, what is under environments.NAME
// in taito.yaml.
func (file *File) addEnvironmentParts(document *yaml.Node, directory string) []error {
	directory = filepath.Join(directory, environmentsKey)
	entries, err := os.ReadDir(directory)

	if err != nil {
		if errors.Is(err, os.ErrNotExist) || !isDirectory(directory) {
			return nil
		}

		return []error{fmt.Errorf("read the environments of the configuration: %w", err)}
	}

	var problems []error
	var section *yaml.Node

	seen := map[string]string{}

	for _, entry := range entries {
		path := filepath.Join(directory, entry.Name())
		name, isPart := partName(entry.Name())

		switch {
		case entry.IsDir() || !isPart:
			continue
		case seen[name] != "":
			problems = append(problems, fmt.Errorf(
				"%s: the environment %s is also in %s; keep one of the two files",
				path, name, seen[name],
			))

			continue
		}

		seen[name] = path
		settings, err := readPart(path)

		if err != nil {
			problems = append(problems, err)

			continue
		}

		// A file without settings is an environment without overrides.
		if settings == nil {
			settings = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: 1, Column: 1}
		}

		key := &yaml.Node{
			Kind: yaml.ScalarNode, Tag: "!!str", Value: name, Line: settings.Line, Column: 1,
		}

		record(key, path, file.partNodes)
		record(settings, path, file.partNodes)
		dropSchemaComment(settings)

		if section == nil {
			section, err = file.environmentsOf(document, key)

			if err != nil {
				return append(problems, source{path: path}.report(err))
			}
		}

		if existing := keyIndex(section, name); existing >= 0 {
			at := section.Content[existing]
			problems = append(problems, fmt.Errorf(
				"%s: the environment %s is also set in %s at line %d; keep it in one file",
				path, name, file.fileOf(at), at.Line,
			))

			continue
		}

		section.Content = append(section.Content, key, settings)
		file.parts = append(file.parts, path)
	}

	slices.Sort(file.parts)

	return problems
}

// environmentsOf returns the environments section of document, which it
// adds when the configuration has none yet. at is where a problem is
// reported.
func (file *File) environmentsOf(document, at *yaml.Node) (*yaml.Node, error) {
	if index := keyIndex(document, environmentsKey); index >= 0 {
		section := dereference(document.Content[index+1])

		if section == nil || section.Kind != yaml.MappingNode {
			key := document.Content[index]

			return nil, positioned(at, fmt.Errorf(
				"%s must be a mapping in %s at line %d to add the environments of %s to it",
				environmentsKey, file.fileOf(key), key.Line,
				filepath.Join(PartsDirectory, environmentsKey),
			))
		}

		return section, nil
	}

	key := &yaml.Node{
		Kind:   yaml.ScalarNode,
		Tag:    "!!str",
		Value:  environmentsKey,
		Line:   1,
		Column: 1,
	}
	section := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Line: 1, Column: 1}
	path := file.partNodes[at]

	file.partNodes[key] = path
	file.partNodes[section] = path
	document.Content = append(document.Content, key, section)

	return section, nil
}

// schemaComment starts the comment that names the schema of a file for
// editors.
const schemaComment = "# yaml-language-server:"

// dropSchemaComment removes the comment that names the schema of a part
// from the top of its mapping: the schema is that of the part, not of the
// configuration that Joined writes.
func dropSchemaComment(part *yaml.Node) {
	nodes := []*yaml.Node{part}

	if len(part.Content) > 0 {
		nodes = append(nodes, part.Content[0])
	}

	for _, node := range nodes {
		lines := strings.Split(node.HeadComment, "\n")
		lines = slices.DeleteFunc(lines, func(line string) bool {
			return strings.HasPrefix(strings.TrimSpace(line), schemaComment)
		})
		node.HeadComment = strings.TrimSpace(strings.Join(lines, "\n"))
	}
}

// readPart reads the document of a part, or returns nil for a file with
// nothing but comments.
func readPart(path string) (*yaml.Node, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return nil, fmt.Errorf("read a part of the configuration: %w", err)
	}

	var probe yaml.Node

	if err := yaml.Unmarshal(data, &probe); err == nil && probe.Kind == 0 {
		return nil, nil //nolint:nilnil // an empty file is not a problem here
	}

	document, err := readDocument(bytes.NewReader(data))

	if err == nil {
		err = expandSecretTypes(document)
	}

	if err != nil {
		return nil, source{path: path}.report(err)
	}

	if document.Kind == yaml.ScalarNode && document.Tag == "!!null" {
		return nil, nil //nolint:nilnil // as above
	}

	if document.Kind != yaml.MappingNode {
		return nil, source{path: path}.report(
			positioned(document, errors.New("the file must be a mapping of settings")),
		)
	}

	return document, nil
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)

	return err == nil && info.IsDir()
}

// sameFile reports whether two paths name the same existing file.
func sameFile(first, second string) bool {
	one, err := os.Stat(first)

	if err != nil {
		return false
	}

	other, err := os.Stat(second)

	return err == nil && os.SameFile(one, other)
}
