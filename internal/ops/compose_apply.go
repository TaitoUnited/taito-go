package ops

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// FileChange is a file of the project with the content that a suggestion
// gives it.
type FileChange struct {
	// Name is the file relative to the project root, and Path where it is.
	Name, Path    string
	Before, After []byte
	// What tells what changed, for the report.
	What string
}

// composePlaces are where the compose section of local may be written,
// the first that exists first: the file relative to the project root, and
// the keys that lead to the section in it.
var composePlaces = []struct {
	file string
	keys []string
}{
	{project.ConfigName, []string{"compose"}},
	{project.PartsDirectory + "/compose.yaml", []string{"compose"}},
	{project.PartsDirectory + "/compose.yml", []string{"compose"}},
	{project.ConfigName, []string{"environments", project.LocalEnvironment, "compose"}},
	{project.PartsDirectory + "/environments.yaml", []string{
		"environments", project.LocalEnvironment, "compose",
	}},
	{project.PartsDirectory + "/environments.yml", []string{
		"environments", project.LocalEnvironment, "compose",
	}},
	{
		project.PartsDirectory + "/environments/" + project.LocalEnvironment + ".yaml",
		[]string{"compose"},
	},
	{
		project.PartsDirectory + "/environments/" + project.LocalEnvironment + ".yml",
		[]string{"compose"},
	},
}

// Changes returns the files of the project as the suggestion would leave
// them: the compose section of local with its services, and the Compose
// files without the lines that the services replace. It writes nothing.
// It fails when a part cannot be changed line by line, such as an entry of
// a list that is written on one line.
func (suggestion ComposeSuggestion) Changes(config project.Effective) ([]FileChange, error) {
	var manual []string

	for _, removal := range suggestion.Removals {
		if removal.Manual {
			manual = append(
				manual,
				fmt.Sprintf("%s:%d %s", removal.File, removal.Line, removal.What),
			)
		}
	}

	if len(manual) > 0 {
		return nil, fmt.Errorf(
			"these are written on one line with entries that stay, and only you can remove them: %s; "+
				"write each list with one entry on a line, or make the change by hand",
			strings.Join(manual, "; "),
		)
	}

	if len(suggestion.Services) == 0 {
		return nil, nil
	}

	configuration, err := suggestion.configurationChange(config)

	if err != nil {
		return nil, err
	}

	changes := []FileChange{configuration}
	lines := map[string]map[int]bool{}

	for _, removal := range suggestion.Removals {
		if lines[removal.File] == nil {
			lines[removal.File] = map[int]bool{}
		}

		for line := removal.Line; line <= removal.Last; line++ {
			lines[removal.File][line] = true
		}
	}

	for _, file := range slices.Sorted(maps.Keys(lines)) {
		path := filepath.Join(config.Directory, filepath.FromSlash(file))
		before, err := os.ReadFile(path)

		if err != nil {
			return nil, fmt.Errorf("read the Compose file %s: %w", file, err)
		}

		after := []byte(strings.Join(
			withoutLines(strings.SplitAfter(string(before), "\n"), lines[file]), "",
		))

		var check yaml.Node

		if err := yaml.Unmarshal(after, &check); err != nil {
			return nil, fmt.Errorf(
				"%s would not be YAML without the lines of the suggestion: %w; make the change by hand",
				file,
				err,
			)
		}

		changes = append(changes, FileChange{
			Name: file, Path: path, Before: before, After: after,
			What: fmt.Sprintf("removed %d lines", len(lines[file])),
		})
	}

	return changes, nil
}

// withoutLines returns lines without the ones that removed numbers, from
// 1. An empty line before a removed block goes with it when an empty
// line, or the end of the file, follows the block, so that the removal
// leaves no gap.
func withoutLines(lines []string, removed map[int]bool) []string {
	blank := func(index int) bool {
		return index >= len(lines) || strings.TrimSpace(lines[index]) == ""
	}

	var kept []string

	for index := 0; index < len(lines); index++ {
		if !removed[index+1] {
			kept = append(kept, lines[index])
			continue
		}

		end := index

		for end < len(lines) && removed[end+1] {
			end++
		}

		if len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" && blank(end) {
			kept = kept[:len(kept)-1]
		}

		index = end - 1
	}

	return kept
}

// configurationChange adds the services of the suggestion to the compose
// section of local, in the file that has it.
func (suggestion ComposeSuggestion) configurationChange(
	config project.Effective,
) (FileChange, error) {
	desired := map[string]any{}

	for name, service := range suggestion.Services {
		entry := map[string]any{}

		if len(service.SecretFiles) > 0 {
			entry["secretFiles"] = stringValues(service.SecretFiles)
		}

		if len(service.SecretRefs) > 0 {
			entry["secretRefs"] = stringValues(service.SecretRefs)
		}

		if service.Database != "" {
			entry["database"] = service.Database
		}

		if service.DatabaseVariables != nil {
			entry["databaseVariables"] = *service.DatabaseVariables
		}

		desired[name] = entry
	}

	for _, place := range composePlaces {
		path := filepath.Join(config.Directory, filepath.FromSlash(place.file))
		before, err := os.ReadFile(path)

		if err != nil {
			continue
		}

		var document yaml.Node

		if err := yaml.Unmarshal(before, &document); err != nil || len(document.Content) == 0 {
			continue
		}

		var key *yaml.Node

		node := document.Content[0]

		for _, name := range place.keys {
			if key, node = entryOf(node, name); key == nil {
				break
			}
		}

		if key == nil {
			continue
		}

		where := place.file + ": " + strings.Join(place.keys, ".")
		lines := strings.SplitAfter(string(before), "\n")

		var edits []insertion

		if err := mergeMapping(
			lines, key, node, map[string]any{"services": desired}, where, &edits,
		); err != nil {
			return FileChange{}, err
		}

		after := applyInsertions(lines, edits)

		var check yaml.Node

		if err := yaml.Unmarshal(after, &check); err != nil {
			return FileChange{}, fmt.Errorf(
				"%s would not be YAML with the services of the suggestion: %w; make the change by hand",
				place.file,
				err,
			)
		}

		return FileChange{
			Name: place.file, Path: path, Before: before, After: after,
			What: fmt.Sprintf("added %s.services", strings.Join(place.keys, ".")),
		}, nil
	}

	return FileChange{}, fmt.Errorf(
		"found no compose section of %s to add the services to in %s or its parts; add the section by hand",
		project.LocalEnvironment,
		project.ConfigName,
	)
}

func stringValues(values map[string]string) map[string]any {
	result := make(map[string]any, len(values))

	for name, value := range values {
		result[name] = value
	}

	return result
}

// insertion is text to add to a file after the line After, from 1, or in
// place of it.
type insertion struct {
	After   int
	Replace bool
	Text    string
}

// mergeMapping plans the insertions that add the entries of desired to
// the mapping node, the value of key, in the lines of a file. It keeps
// what the file has: an entry that exists gets only what it lacks, and a
// value that differs is an error. where names the mapping in messages.
func mergeMapping(
	lines []string,
	key, node *yaml.Node,
	desired map[string]any,
	where string,
	edits *[]insertion,
) error {
	indent := strings.Repeat(" ", key.Column+1)
	empty := node.Kind == yaml.ScalarNode && (node.Tag == "!!null" || node.Value == "") ||
		node.Kind == yaml.MappingNode && len(node.Content) == 0

	switch {
	case empty:
		// The key with nothing, null or {} after it, alone on its line.
		line := strings.TrimRight(lines[key.Line-1], "\r\n")
		prefix := strings.TrimRight(line[:min(len(line), key.Column-1)], " ")
		rest := strings.TrimSpace(
			strings.TrimPrefix(strings.TrimSpace(line[len(prefix):]), key.Value),
		)

		if !slices.Contains([]string{":", ": {}", ":{}", ": null", ": ~"}, rest) ||
			strings.TrimSpace(prefix) != "" && strings.TrimSpace(prefix) != "-" {
			return fmt.Errorf("%s is written in a way that cannot be extended line by line: %q; "+
				"make the change by hand", where, strings.TrimSpace(line))
		}

		text, err := encodeBlock(desired, indent)

		if err != nil {
			return err
		}

		*edits = append(*edits, insertion{
			After: key.Line, Replace: true,
			Text: line[:key.Column-1] + key.Value + ":\n" + text,
		})

		return nil
	case node.Kind != yaml.MappingNode || node.Style&yaml.FlowStyle != 0:
		return fmt.Errorf(
			"%s is written on one line, which cannot be extended line by line; make the change by hand",
			where,
		)
	}

	indent = strings.Repeat(" ", node.Content[0].Column-1)
	missing := map[string]any{}

	for _, name := range slices.Sorted(maps.Keys(desired)) {
		existingKey, existing := entryOf(node, name)

		switch wanted := desired[name].(type) {
		case map[string]any:
			if existingKey == nil {
				missing[name] = wanted
				continue
			}

			if err := mergeMapping(
				lines,
				existingKey,
				existing,
				wanted,
				where+"."+name,
				edits,
			); err != nil {
				return err
			}
		default:
			switch {
			case existingKey == nil:
				missing[name] = wanted
			case existing.Kind != yaml.ScalarNode || existing.Value != fmt.Sprint(wanted):
				return fmt.Errorf("%s.%s is %q, and the suggestion has %v; make the change by hand",
					where, name, existing.Value, wanted)
			}
		}
	}

	if len(missing) == 0 {
		return nil
	}

	text, err := encodeBlock(missing, indent)

	if err != nil {
		return err
	}

	*edits = append(*edits, insertion{After: lastLine(node, len(lines)), Text: text})

	return nil
}

// encodeBlock writes values as the lines of a block mapping, each with
// indent before it.
func encodeBlock(values map[string]any, indent string) (string, error) {
	var out bytes.Buffer

	encoder := yaml.NewEncoder(&out)
	encoder.SetIndent(2)

	if err := errors.Join(encoder.Encode(values), encoder.Close()); err != nil {
		return "", fmt.Errorf("write the services of the suggestion: %w", err)
	}

	var text strings.Builder

	for line := range strings.Lines(out.String()) {
		text.WriteString(indent + line)
	}

	return text.String(), nil
}

// applyInsertions returns lines with the insertions, the last one first,
// so that the line numbers of the others stay true.
func applyInsertions(lines []string, edits []insertion) []byte {
	slices.SortStableFunc(edits, func(a, b insertion) int { return b.After - a.After })

	for _, edit := range edits {
		index := min(edit.After, len(lines))

		// The last line of a file may lack its line break.
		if index > 0 && !strings.HasSuffix(lines[index-1], "\n") {
			lines[index-1] += "\n"
		}

		if edit.Replace {
			lines = slices.Replace(lines, index-1, index, edit.Text)
		} else {
			lines = slices.Insert(lines, index, edit.Text)
		}
	}

	return []byte(strings.Join(lines, ""))
}
