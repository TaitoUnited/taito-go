package docgen

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"
)

// Reference returns the generated reference pages by path relative to
// the reference directory: cli/*.mdx and config/*.mdx.
func Reference(root *cobra.Command) (map[string]string, error) {
	cli, err := cliReference(root)

	if err != nil {
		return nil, err
	}

	config, err := configReference()

	if err != nil {
		return nil, err
	}

	pages := map[string]string{}

	for name, content := range cli {
		pages["cli/"+name] = content
	}

	for name, content := range config {
		pages["config/"+name] = content
	}

	return pages, nil
}

// GeneratedDirectories are the directories of the reference directory
// whose pages are all generated.
var GeneratedDirectories = []string{"cli", "config"}

// WriteReference writes the reference pages under directory and removes
// the other .mdx files of the generated directories.
func WriteReference(root *cobra.Command, directory string) error {
	pages, err := Reference(root)

	if err != nil {
		return err
	}

	var problems []error

	for _, generated := range GeneratedDirectories {
		stale, err := filepath.Glob(filepath.Join(directory, generated, "*.mdx"))

		if err != nil {
			return err
		}

		for _, path := range stale {
			relative, _ := filepath.Rel(directory, path)

			if _, found := pages[filepath.ToSlash(relative)]; !found {
				problems = append(problems, os.Remove(path))
			}
		}

		problems = append(problems, os.MkdirAll(filepath.Join(directory, generated), 0o755))
	}

	for _, name := range slices.Sorted(maps.Keys(pages)) {
		problems = append(
			problems,
			os.WriteFile(
				filepath.Join(directory, filepath.FromSlash(name)),
				[]byte(pages[name]),
				0o644,
			),
		)
	}

	return errors.Join(problems...)
}

// Schema returns the JSON Schema of taito.yaml, or with plugin that of
// taito-plugin.yaml.
func Schema(plugin bool) ([]byte, error) {
	if plugin {
		return ManifestSchema()
	}

	return ConfigSchema()
}

// SchemaFiles returns every schema of the docs site by file name.
func SchemaFiles() (map[string][]byte, error) {
	files := map[string][]byte{}

	for name, generate := range map[string]func() ([]byte, error){
		"taito.schema.json":        ConfigSchema,
		"taito-plugin.schema.json": ManifestSchema,
		PartSchemaFile:             PartSchema,
		EnvironmentSchemaFile:      EnvironmentSchema,
	} {
		schema, err := generate()

		if err != nil {
			return nil, err
		}

		files[name] = schema
	}

	return files, nil
}

// Diff compares generated pages with those in directory and describes the
// files that differ, are missing or are extra.
func Diff(pages map[string]string, directory string) []string {
	var problems []string

	for _, name := range slices.Sorted(maps.Keys(pages)) {
		data, err := os.ReadFile(filepath.Join(directory, filepath.FromSlash(name)))

		switch {
		case err != nil:
			problems = append(problems, "missing "+name)
		case string(data) != pages[name]:
			problems = append(problems, "differs "+name)
		}
	}

	for _, generated := range GeneratedDirectories {
		files, _ := filepath.Glob(filepath.Join(directory, generated, "*.mdx"))

		for _, path := range files {
			name := generated + "/" + filepath.Base(path)

			if _, found := pages[name]; !found {
				problems = append(problems, "extra "+name)
			}
		}
	}

	return problems
}
