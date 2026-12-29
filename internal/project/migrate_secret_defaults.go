package project

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// The migration writes the secrets of each environment explicitly first,
// each with its store settings, as Bash names them. compactSecrets then
// moves what the secrets of an environment share into secretDefaults: the
// store that most of them use, with the settings that are the same for
// all of them, and templates for those that contain the name of each
// secret, such as acme-dev_shop-dev-${secret.group}_
// ${secret.property}. A secret that the defaults do not reproduce keeps
// its store settings. The result is written only when it resolves every
// environment, and two names of each pattern, to the same secrets as the
// explicit form, and the same secrets count as inherited and shared.

// secretTemplate is a setting of secretDefaults: general is the value to
// compare between environments, with the name of the environment as
// ${env.name} in a template; literal the value to write for the
// environment itself; and base the value to write in the base
// configuration, general for a template and literal for the rest.
type secretTemplate struct {
	general, literal, base any
}

// secretForm is the secrets of one environment in the form with
// secretDefaults: the store of the defaults and its settings, if the
// secrets share any, and the entries of the secrets.
type secretForm struct {
	store    string
	settings map[string]secretTemplate
	entries  map[string]any
}

// minimumDefaulted is the number of secrets that must follow the defaults
// of an environment for the migration to write them.
const minimumDefaulted = 2

// compactSecrets returns data, an explicit migrated taito.yaml whose
// sections are sections, with secretDefaults, or nil and why not when the
// result would not resolve to the same secrets. reference is the
// environment of the base configuration.
func (m *migrator) compactSecrets(
	data []byte,
	sections map[string]any,
	reference string,
) ([]byte, string) {
	explicit, err := parse(filepath.Join(m.directory, ConfigName), data, LoadOptions{draft: true})

	if err != nil {
		return nil, ""
	}

	overrides, _ := sections["environments"].(map[string]any)
	names := explicit.Environments()
	samples := map[string][]string{}

	for _, sample := range m.candidates() {
		if _, written := overrides[sample.pattern]; written {
			samples[sample.pattern] = sample.names()
		}
	}

	forms := map[string]secretForm{}
	secrets := false

	for _, name := range names {
		config, err := explicit.Resolve(name)

		if err != nil {
			return nil, ""
		}

		secrets = secrets || len(config.Secrets) > 0
		forms[name] = secretsForm(config.Secrets, name, EscapeVariables)
	}

	if !secrets {
		return nil, ""
	}

	for pattern, sampled := range samples {
		config, err := explicit.Resolve(sampled[0])

		if err != nil {
			return nil, ""
		}

		suffix := strings.TrimPrefix(sampled[0], strings.TrimSuffix(pattern, "*"))
		forms[pattern] = secretsForm(config.Secrets, sampled[0], func(value string) string {
			return generalize(value, sampled[0], suffix).(string)
		})
	}

	base := forms[reference]

	if base.store == "" &&
		!slices.ContainsFunc(slices.Collect(maps.Values(forms)), func(form secretForm) bool {
			return form.store != ""
		}) {
		return nil, ""
	}

	compact := maps.Clone(sections)
	compactOverrides := maps.Clone(overrides)
	compact["environments"] = compactOverrides

	delete(compact, "secrets")
	delete(compact, "secretDefaults")

	if len(base.entries) > 0 {
		compact["secrets"] = shortSecrets(base.entries)
	}

	if defaults := base.defaults(
		func(setting secretTemplate) any { return setting.base },
	); defaults != nil {
		compact["secretDefaults"] = defaults
	}

	// What each environment overrides, and then what each pattern, whose
	// parent may be an environment, overrides.
	effective := map[string]secretForm{}

	// An environment that extends another, as canary extends prod, after
	// the other.
	ordered := slices.Clone(names)
	slices.SortStableFunc(ordered, func(a, b string) int {
		return extendsDepth(explicit, a) - extendsDepth(explicit, b)
	})

	for _, name := range append(ordered, slices.Sorted(maps.Keys(samples))...) {
		if name == reference {
			continue
		}

		parent := base

		if target := explicit.extends[name]; target != "" && target != reference {
			parent = effective[target]
		}

		override, _ := compactOverrides[name].(map[string]any)
		override = maps.Clone(override)

		delete(override, "secrets")
		delete(override, "secretDefaults")

		form := forms[name]

		if changes := difference(form.entries, parent.entries); len(changes) > 0 {
			override["secrets"] = shortSecrets(changes)
		}

		if changes, changed := form.defaultsOverride(parent); changed {
			override["secretDefaults"] = changes
		}

		compactOverrides[name] = override
		effective[name] = form.over(parent)
	}

	written, err := renderSections(compact)

	if err != nil {
		return nil, err.Error()
	}

	// The sections hold the placeholder of ${env.name}, which is no valid
	// name, such as of a Helm release.
	written = bytes.ReplaceAll(written, []byte(envName), []byte(NameVariable))

	resolved, err := parse(
		filepath.Join(m.directory, ConfigName),
		written,
		LoadOptions{draft: true},
	)

	if err != nil {
		first, _, _ := strings.Cut(err.Error(), "\n")
		return nil, "taito.yaml with secretDefaults does not load: " + first
	}

	check := slices.Clone(names)

	for _, pattern := range slices.Sorted(maps.Keys(samples)) {
		check = append(check, samples[pattern]...)
	}

	for _, name := range check {
		if reason := sameSecrets(explicit, resolved, name); reason != "" {
			return nil, reason
		}
	}

	m.noteWith(
		noteDetail{
			summary: "the store and settings that the secrets of an environment share",
			guide:   guideSecrets,
		},
		NoteMapped,
		"secretDefaults",
		"the store and the settings that the secrets of an environment share, with ${secret.name}, ${secret.group} "+
			"and ${secret.property} in place of the name of each secret; config explain shows the secrets resolved, "+
			"and a secret that the defaults do not fit keeps its own store settings",
		"",
	)

	return written, ""
}

// extendsDepth counts the environments that an environment extends, in a
// chain.
func extendsDepth(file File, name string) int {
	depth := 0

	for seen := map[string]bool{}; file.extends[name] != "" && !seen[name]; depth++ {
		seen[name] = true
		name = file.extends[name]
	}

	return depth
}

// sameSecrets compares the secrets of environment name in two
// configurations: their stores and types, which of them are
// shared with other environments, and in local which of them count as
// inherited from the base settings.
func sameSecrets(explicit, compact File, name string) string {
	first, err := explicit.Resolve(name)

	if err != nil {
		return ""
	}

	second, err := compact.Resolve(name)

	if err != nil {
		problem, _, _ := strings.Cut(err.Error(), "\n")
		return name + " does not resolve with secretDefaults: " + problem
	}

	explicit.MarkShared(&first)
	compact.MarkShared(&second)

	if !slices.Equal(
		slices.Sorted(maps.Keys(first.Secrets)),
		slices.Sorted(maps.Keys(second.Secrets)),
	) {
		return "the secrets of " + name + " would differ"
	}

	for _, alias := range slices.Sorted(maps.Keys(first.Secrets)) {
		one, other := first.Secrets[alias], second.Secrets[alias]
		left, _ := yaml.Marshal(one)
		right, _ := yaml.Marshal(other)

		// Only local refuses a remote secret that it inherits (see
		// ops.InheritedByLocal); elsewhere a template may make inherited
		// what was explicit, with the same store settings.
		inherited := name == LocalEnvironment && one.Inherited != other.Inherited

		if string(left) != string(right) || inherited || one.SharedWith != other.SharedWith {
			return fmt.Sprintf("secret %s of %s would resolve differently", alias, name)
		}
	}

	return ""
}

// secretsForm finds the defaults that the secrets of environment name
// share. literal converts a value to what is written for the
// environment: the value itself for an environment, and the value with
// the variables of a pattern for a sample of one.
func secretsForm(secrets map[string]Secret, name string, literal func(string) string) secretForm {
	form := secretForm{entries: map[string]any{}}
	counts := map[string]int{}

	for _, ref := range secrets {
		counts[secretStoreOf(ref)]++
	}

	store := ""

	for _, kind := range secretStores {
		if counts[kind] > 0 && (store == "" || counts[kind] > counts[store]) {
			store = kind
		}
	}

	// The settings of each secret of the store, by secret.
	values := map[string]map[string]any{}
	fields := map[string]bool{}

	for alias, ref := range secrets {
		// A Kubernetes secret of another namespace, such as a certificate
		// that the environments share, follows the layout of that
		// namespace, and keeps its own settings.
		if ref.Kubernetes != nil && ref.Kubernetes.Namespace != "" {
			continue
		}

		if secretStoreOf(ref) == store {
			values[alias] = storeSettings(ref)

			for field := range values[alias] {
				fields[field] = true
			}
		}
	}

	templates := map[string]any{}

	for _, field := range slices.Sorted(maps.Keys(fields)) {
		templates[field] = bestTemplate(field, values)
	}

	var follow []string

	for alias, settings := range values {
		if fits(templates, settings, alias) {
			follow = append(follow, alias)
		}
	}

	if len(follow) >= minimumDefaulted {
		form.store = store
		form.settings = map[string]secretTemplate{}

		for field, template := range templates {
			if template == nil {
				continue
			}

			setting := secretTemplate{general: template, literal: template, base: template}

			if text, isText := template.(string); isText &&
				strings.Contains(text, secretVariablePrefix) {
				// A template has no other $ than its variables.
				setting.literal = literal(text)
				setting.general = replaceEnvironmentName(text, name)
				setting.base = setting.general
			} else if isText {
				setting.literal = literal(escapeSecretVariables(text))
				setting.base = setting.literal
			}

			form.settings[field] = setting
		}
	}

	for alias, ref := range secrets {
		entry := map[string]any{}

		if generate := ref.Generate(); generate != nil {
			entry["type"] = generate.Type

			if generate.Length != 0 {
				entry["length"] = generate.Length
			}
		}

		if form.store == "" || !slices.Contains(follow, alias) {
			block := section{}

			for field, value := range storeSettings(ref) {
				if text, isText := value.(string); isText {
					value = literal(escapeSecretVariables(text))
				}

				block[field] = value
			}

			entry[secretStoreOf(ref)] = block
		}

		form.entries[alias] = entry
	}

	return form
}

// shortSecrets returns entries with each secret that sets its type and
// nothing else written as the type alone, as `api-key: manual`.
func shortSecrets(entries map[string]any) map[string]any {
	short := maps.Clone(entries)

	for alias, value := range short {
		entry, isEntry := value.(map[string]any)

		if kind, isType := entry["type"].(string); isEntry && isType && len(entry) == 1 {
			short[alias] = kind
		}
	}

	return short
}

// escapeSecretVariables escapes value so that the store settings of a
// secret keep it literal, where ${secret.NAME} are variables.
func escapeSecretVariables(value string) string {
	return strings.ReplaceAll(value, secretVariablePrefix, escapedSecretVariable)
}

// storeSettings returns the settings of the store of ref, without those
// that are not set.
func storeSettings(ref Secret) map[string]any {
	settings := map[string]any{}
	set := func(name, value string) {
		if value != "" {
			settings[name] = value
		}
	}

	switch {
	case ref.Kubernetes != nil:
		set("name", ref.Kubernetes.Name)
		set("key", ref.Kubernetes.Key)
		set("namespace", ref.Kubernetes.Namespace)
	case ref.Google != nil:
		set("project", ref.Google.Project)
		set("name", ref.Google.Name)
	case ref.AWS != nil:
		set("region", ref.AWS.Region)
		set("name", ref.AWS.Name)
		set("profile", ref.AWS.Profile)

		if ref.AWS.ParameterStore {
			settings["parameterStore"] = true
		}
	case ref.File != nil:
		set("path", ref.File.Path)
	case ref.Plugin != nil:
		set("store", ref.Plugin.Store)
		set("name", ref.Plugin.Name)
		set("location", ref.Plugin.Location)
	}

	return settings
}

// bestTemplate returns the value of field, a setting of the store of the
// secrets whose settings are values, that fits the most secrets: a value
// that they share, or a template that names each secret. It is nil when
// leaving the setting out fits the most.
func bestTemplate(field string, values map[string]map[string]any) any {
	var candidates []any

	for _, alias := range slices.Sorted(maps.Keys(values)) {
		value, found := values[alias][field]

		if !found {
			candidates = append(candidates, nil)
			continue
		}

		candidates = append(candidates, value)

		if text, isText := value.(string); isText &&
			!strings.Contains(text, secretVariablePrefix) && !strings.Contains(text, "$") {
			candidates = append(candidates, secretTemplates(text, alias)...)
		}
	}

	var best any

	bestCount := -1

	for _, candidate := range candidates {
		count := 0

		for alias, settings := range values {
			// A secret without the setting fits only leaving it out.
			own := map[string]any{}

			if value, found := settings[field]; found {
				own[field] = value
			}

			if fits(map[string]any{field: candidate}, own, alias) {
				count++
			}
		}

		// The first candidate that fits the most wins: the name form comes
		// before the group and property form. Leaving the setting out wins
		// a tie, as each secret that the value fits can name it itself.
		if count > bestCount || count == bestCount && candidate == nil && best != nil {
			best, bestCount = candidate, count
		}
	}

	return best
}

// secretTemplates are the templates that make value from the name of
// secret alias: with ${secret.name} in place of the last occurrence of
// the name, and with ${secret.group} and ${secret.property} in place of
// the last occurrences of its parts.
func secretTemplates(value, alias string) []any {
	var templates []any

	if index := strings.LastIndex(value, alias); index >= 0 {
		templates = append(templates, value[:index]+SecretNameVariable+value[index+len(alias):])
	}

	group, property := splitSecretName(alias)

	if end := strings.LastIndex(value, property); end >= 0 {
		if start := strings.LastIndex(value[:end], group); start >= 0 && start+len(group) <= end {
			templates = append(
				templates,
				value[:start]+SecretGroupVariable+value[start+len(group):end]+
					SecretPropertyVariable+value[end+len(property):],
			)
		}
	}

	// A store that splits the name over two settings, as the kubectl
	// plugin of the Bash version kept the group as the name of a
	// Kubernetes secret and the property as its key, names one part in
	// each.
	for _, part := range []struct{ text, variable string }{
		{group, SecretGroupVariable},
		{property, SecretPropertyVariable},
	} {
		if index := strings.LastIndex(value, part.text); index >= 0 && part.text != alias {
			templates = append(
				templates,
				value[:index]+part.variable+value[index+len(part.text):],
			)
		}
	}

	return templates
}

// fits tells whether templates give the settings of secret alias.
func fits(templates, settings map[string]any, alias string) bool {
	for field, template := range templates {
		value, found := settings[field]

		if text, isText := template.(string); isText {
			expanded, err := expandSecretVariables(text, alias)

			if err != nil || !found || expanded != value {
				return false
			}

			continue
		}

		if template == nil && found || template != nil && !reflect.DeepEqual(template, value) {
			return false
		}
	}

	for field := range settings {
		if _, found := templates[field]; !found {
			return false
		}
	}

	return true
}

// environmentWord matches a character that is no part of a name.
var environmentWord = regexp.MustCompile(`[A-Za-z0-9]`)

// replaceEnvironmentName replaces name, the name of an environment, with
// ${env.name} in value where it is not part of a longer word, so that the
// templates of two environments that name their secrets alike compare
// equal.
func replaceEnvironmentName(value, name string) string {
	var replaced strings.Builder

	for index := 0; index < len(value); {
		before := index == 0 || !environmentWord.MatchString(value[index-1:index])
		after := index+len(name) >= len(value) ||
			!environmentWord.MatchString(value[index+len(name):index+len(name)+1])

		if strings.HasPrefix(value[index:], name) && before && after {
			replaced.WriteString(NameVariable)

			index += len(name)

			continue
		}

		replaced.WriteByte(value[index])

		index++
	}

	return replaced.String()
}

// defaults returns the secretDefaults section of form, with the values
// that value picks, or nil.
func (form secretForm) defaults(value func(secretTemplate) any) map[string]any {
	if form.store == "" {
		return nil
	}

	settings := map[string]any{}

	for field, setting := range form.settings {
		settings[field] = value(setting)
	}

	return map[string]any{"store": form.store, form.store: settings}
}

// defaultsOverride returns the override of secretDefaults that turns the
// defaults of parent into those of form, and whether there is one.
func (form secretForm) defaultsOverride(parent secretForm) (any, bool) {
	switch {
	case form.store == "" && parent.store == "":
		return nil, false
	case form.store == "":
		return nil, true
	case parent.store == "":
		return form.defaults(func(setting secretTemplate) any { return setting.literal }), true
	}

	override := map[string]any{}

	if form.store != parent.store {
		override["store"] = form.store
		override[parent.store] = nil
	}

	settings := map[string]any{}

	for field, setting := range form.settings {
		theirs, found := parent.settings[field]

		if form.store != parent.store || !found ||
			!reflect.DeepEqual(setting.general, theirs.general) {
			settings[field] = setting.literal
		}
	}

	if form.store == parent.store {
		for field := range parent.settings {
			if _, found := form.settings[field]; !found {
				settings[field] = nil
			}
		}
	}

	if len(settings) > 0 {
		override[form.store] = settings
	}

	return override, len(override) > 0
}

// over returns form as an environment that overrides parent resolves it,
// for the patterns that extend the environment: the settings that it does
// not override are those of parent, and those that it overrides are
// literal.
func (form secretForm) over(parent secretForm) secretForm {
	if form.store == "" || form.store != parent.store {
		return secretForm{
			store:    form.store,
			settings: literalSettings(form.settings),
			entries:  form.entries,
		}
	}

	settings := map[string]secretTemplate{}

	for field, setting := range form.settings {
		if theirs, found := parent.settings[field]; !found ||
			!reflect.DeepEqual(setting.general, theirs.general) {
			settings[field] = secretTemplate{
				general: setting.literal,
				literal: setting.literal,
				base:    setting.literal,
			}
		} else {
			settings[field] = theirs
		}
	}

	return secretForm{store: form.store, settings: settings, entries: form.entries}
}

// literalSettings returns settings with their literal values as the
// values to compare.
func literalSettings(settings map[string]secretTemplate) map[string]secretTemplate {
	literal := make(map[string]secretTemplate, len(settings))

	for field, setting := range settings {
		literal[field] = secretTemplate{
			general: setting.literal,
			literal: setting.literal,
			base:    setting.literal,
		}
	}

	return literal
}
