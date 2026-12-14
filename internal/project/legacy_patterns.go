package project

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
)

// The migration writes an environment pattern, such as pr-*, from the
// evaluation of one sample name, PREFIX + sampleSuffix, and checks it with
// another, PREFIX + checkSuffix, whose suffix differs in value and length:
// the pattern must give both the settings that taito-config.sh gives them,
// with the name, or the part of it after the prefix, in place of its
// variables. A value that derives the name in another way, such as in upper
// case, makes the two differ, and the pattern is not written.
const (
	sampleSuffix = "8642"
	checkSuffix  = "73"
)

// quiet runs convert without keeping the notes that it makes: the notes of
// the samples of a pattern would name environments that do not exist.
func quiet[T any](m *migrator, convert func() T) T {
	notes := m.notes
	m.notes = map[[3]string]map[string]bool{}

	defer func() { m.notes = notes }()

	return convert()
}

// generalize replaces the name of a sample environment in the string values
// of value with ${env.name}, and then its suffix, the part after the prefix
// of the pattern, with ${env.suffix} where no digit is next to it. Other
// ${env. stay literal.
func generalize(value any, name, suffix string) any {
	return mapStrings(value, func(text string) string {
		text = strings.ReplaceAll(EscapeVariables(text), name, NameVariable)

		return replaceSuffix(text, suffix)
	})
}

// escapeValues escapes the string values of value, so that taito.yaml
// keeps them literal.
func escapeValues(value any) any {
	return mapStrings(value, EscapeVariables)
}

// mapStrings returns a copy of value, a document of the migration, with
// convert applied to each string value. Keys stay as they are.
func mapStrings(value any, convert func(string) string) any {
	switch value := value.(type) {
	case string:
		return convert(value)
	case section:
		return section(mapStrings(map[string]any(value), convert).(map[string]any))
	case map[string]any:
		copied := make(map[string]any, len(value))

		for key, child := range value {
			copied[key] = mapStrings(child, convert)
		}

		return copied
	case []any:
		copied := make([]any, len(value))

		for index, child := range value {
			copied[index] = mapStrings(child, convert)
		}

		return copied
	default:
		return value
	}
}

// replaceSuffix replaces suffix with ${env.suffix} where it is not part of
// a longer number.
func replaceSuffix(text, suffix string) string {
	digit := func(index int) bool {
		return index >= 0 && index < len(text) && text[index] >= '0' && text[index] <= '9'
	}

	var replaced strings.Builder

	for index := 0; index < len(text); {
		if strings.HasPrefix(text[index:], suffix) && !digit(index-1) && !digit(index+len(suffix)) {
			replaced.WriteString(SuffixVariable)

			index += len(suffix)

			continue
		}

		replaced.WriteByte(text[index])

		index++
	}

	return replaced.String()
}

// leaves counts the values of an override, for choosing the environment
// that a pattern is most like.
func leaves(value any) int {
	fields, isMapping := mapping(value)

	if !isMapping {
		return 1
	}

	count := 0

	for _, field := range fields {
		count += leaves(field)
	}

	return count
}

// differingPaths lists the paths at which two documents differ, such as
// legacy.variables.taito_domain.
func differingPaths(first, second any, path string) []string {
	firstFields, firstMapping := mapping(first)
	secondFields, secondMapping := mapping(second)

	if !firstMapping || !secondMapping {
		if reflect.DeepEqual(first, second) {
			return nil
		}

		return []string{strings.TrimPrefix(path, ".")}
	}

	keys := map[string]bool{}

	for key := range firstFields {
		keys[key] = true
	}

	for key := range secondFields {
		keys[key] = true
	}

	var paths []string

	for _, key := range slices.Sorted(maps.Keys(keys)) {
		paths = append(paths, differingPaths(firstFields[key], secondFields[key], path+"."+key)...)
	}

	return paths
}

// patternOverride converts the samples of a pattern to the override of
// the pattern, or tells why it cannot. documents are those of the
// environments, and reference the index of the base configuration among
// them. converted collects the version 2 plugins that the pattern enables.
func (m *migrator) patternOverride(
	sample environmentSample,
	kept map[string]map[string]string,
	environments []string,
	documents []map[string]any,
	reference int,
	converted map[string][]string,
) (map[string]any, string) {
	names := sample.names()
	sampled := map[string]map[string]any{}
	plugins := map[string][]string{}

	for _, name := range names {
		if kept[name]["taito_type"] == "zone" {
			return nil, "taito-config.sh makes " + name + " a zone"
		}

		scratch := map[string][]string{}
		sampled[name] = quiet(
			m,
			func() map[string]any { return m.document(name, kept[name], scratch) },
		)
		plugins[name] = slices.Sorted(maps.Keys(scratch))
	}

	if !slices.Equal(plugins[names[0]], plugins[names[1]]) {
		return nil, fmt.Sprintf("%s and %s enable different version 2 plugins", names[0], names[1])
	}

	// The pattern extends the remote environment that its settings are most
	// like, unless that is the base configuration.
	target, best := reference, leaves(difference(sampled[names[0]], documents[reference]))

	for index, name := range environments {
		if count := leaves(
			difference(sampled[names[0]], documents[index]),
		); name != LocalEnvironment &&
			count < best {
			target, best = index, count
		}
	}

	prefix := strings.TrimSuffix(sample.pattern, "*")
	overrides := make([]map[string]any, len(names))

	for index, name := range names {
		overrides[index], _ = generalize(difference(sampled[name], documents[target]), name, strings.TrimPrefix(name, prefix)).(map[string]any)
	}

	if paths := differingPaths(overrides[0], overrides[1], ""); len(paths) > 0 {
		if len(paths) > 5 {
			paths = append(paths[:5], fmt.Sprintf("%d more", len(paths)-5))
		}

		return nil, fmt.Sprintf(
			"the settings of %s and %s differ in more than the name, in %s",
			names[0],
			names[1],
			strings.Join(paths, ", "),
		)
	}

	override := overrides[0]

	if target != reference {
		override["extends"] = environments[target]
	}

	for _, path := range plugins[names[0]] {
		converted[path] = append(converted[path], sample.pattern)
	}

	return override, ""
}
