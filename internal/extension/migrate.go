package extension

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// Anchor is a built-in step that migrated steps can be anchored to.
type Anchor struct {
	// Ref is PLUGIN/NAME, such as kubectl/secrets.save or
	// terraform/env-apply-25.
	Ref   string
	Order int
}

// Migration is the version 2 manifest drafted for a legacy plugin.
type Migration struct {
	Plugin   Plugin
	Manifest Manifest
	// Moves maps the handler files to their new paths under bin/, where
	// the runtime no longer finds them by name.
	Moves map[string]string
	// Notes list what needs a person.
	Notes []string
}

// YAML renders the drafted manifest.
func (migration Migration) YAML() ([]byte, error) {
	draft := struct {
		Version  int                `yaml:"version"`
		Name     string             `yaml:"name"`
		Commands map[string]Command `yaml:"commands,omitempty"`
		Steps    []Step             `yaml:"steps,omitempty"`
		Hooks    []Hook             `yaml:"hooks,omitempty"`
	}{2, migration.Manifest.Name, migration.Manifest.Commands, migration.Manifest.Steps, migration.Manifest.Hooks}

	return yaml.Marshal(draft)
}

// Migrate drafts a version 2 manifest for a legacy plugin. builtin returns
// the main steps of a built-in command in workflow order, or nothing for a
// command that only extensions implement.
//
// A handler of a built-in command becomes a step anchored after the
// built-in step with the nearest lower number, keeping its number as the
// order to use when that step is not in a project's workflow. Handlers of
// other commands become a command and its steps. Hooks become hooks with
// their numbers. Every executable keeps the legacy environment, so the
// scripts run unchanged.
func Migrate(plugin Plugin, builtin func(command string) []Anchor) (Migration, error) {
	name := strings.ToLower(plugin.Name)

	if !namePattern.MatchString(name) {
		return Migration{}, fmt.Errorf(
			"plugin %q: the name must be lowercase letters, digits, - and _",
			plugin.Name,
		)
	}

	migration := Migration{
		Plugin:   plugin,
		Manifest: Manifest{Version: 2, Name: name},
		Moves:    map[string]string{},
	}

	if name != plugin.Name {
		// The planner labels and anchors extension steps by manifest name.
		migration.Notes = append(migration.Notes, fmt.Sprintf(
			"the manifest is named %s: steps of other extensions anchored to %s/STEP must use %s/STEP",
			name,
			plugin.Name,
			name,
		))
	}

	for _, handler := range plugin.Handlers {
		moved := filepath.Join(plugin.Directory, "bin", filepath.Base(handler.Path))

		if handler.Hook != "" {
			moved = filepath.Join(
				plugin.Directory,
				"bin",
				fmt.Sprintf("%s-hook-%02d", handler.Hook, handler.Order),
			)
		}

		migration.Moves[handler.Path] = moved
		run := Executable{Run: []string{"./bin/" + filepath.Base(moved)}, LegacyEnvironment: true}
		order := handler.Order
		report, err := inspectScript(handler.Path)

		if err != nil {
			return Migration{}, err
		}

		for _, note := range report.notes() {
			migration.Notes = append(migration.Notes, handler.Name()+": "+note)
		}

		if handler.Hook != "" {
			hook := Hook{Order: &order, Executable: run}

			if handler.Hook == "post" {
				hook.Phase = "after"
			}

			if len(report.commands) > 0 {
				migration.Notes = append(migration.Notes, fmt.Sprintf(
					"%s: checks taito_command for %s; consider limiting the hook with commands:",
					handler.Name(), strings.Join(report.commands, ", ")))
			}

			migration.Manifest.Hooks = append(migration.Manifest.Hooks, hook)

			continue
		}

		workflow := strings.ReplaceAll(handler.Command, "-", " ")
		anchors := builtin(handler.Command)

		if !commandPattern.MatchString(workflow) {
			migration.Notes = append(migration.Notes, invalidCommand(handler).Error())
		}

		if len(anchors) == 0 {
			if _, _, exists := migration.Manifest.CommandOf(handler.Command); !exists {
				if migration.Manifest.Commands == nil {
					migration.Manifest.Commands = map[string]Command{}
				}

				migration.Manifest.Commands[workflow] = Command{Executable: run}

				continue
			}

			migration.Manifest.Steps = append(
				migration.Manifest.Steps,
				Step{Workflow: workflow, Name: handler.Name(), Executable: run},
			)

			continue
		}

		step := Step{Workflow: workflow, Name: handler.Name(), Order: &order, Executable: run}
		// The handler ran after every built-in step with the same or a
		// lower number.
		before := slices.IndexFunc(
			anchors,
			func(anchor Anchor) bool { return anchor.Order > order },
		)

		switch before {
		case 0:
			step.Before = anchors[0].Ref
		case -1:
			step.After = anchors[len(anchors)-1].Ref
		default:
			step.After = anchors[before-1].Ref
		}

		migration.Manifest.Steps = append(migration.Manifest.Steps, step)
	}

	return migration, nil
}

// invalidCommand reports a handler whose command has no valid version 2
// name, such as one with an underscore.
func invalidCommand(handler Handler) error {
	return fmt.Errorf(
		"%s: the command %s is not a valid command name in version 2 (lowercase letters, digits and -); "+
			"rename the handler file",
		handler.Name(),
		handler.Command,
	)
}

// Apply writes the manifest and moves the handler files under bin/. It
// refuses to replace an existing manifest or file, and a draft that would
// not load. It is all or nothing: the manifest is written aside first, and
// when a move or the final rename fails, the files that were moved are
// moved back.
func (migration Migration) Apply() (err error) {
	path := filepath.Join(migration.Plugin.Directory, ManifestName)

	if fileExists(path) {
		return fmt.Errorf("%s exists; migrate a plugin only once", path)
	}

	for _, handler := range migration.Plugin.Handlers {
		if handler.Hook == "" &&
			!commandPattern.MatchString(strings.ReplaceAll(handler.Command, "-", " ")) {
			return fmt.Errorf("plugin %s: %w", migration.Plugin.Name, invalidCommand(handler))
		}
	}

	sources := slices.Sorted(maps.Keys(migration.Moves))

	for _, from := range sources {
		if to := migration.Moves[from]; fileExists(to) {
			return fmt.Errorf("%s exists; move it away before migrating", to)
		}
	}

	data, err := migration.YAML()

	if err != nil {
		return err
	}

	if _, err := ParseManifest(data); err != nil {
		return fmt.Errorf(
			"plugin %s: the drafted manifest is invalid: %w",
			migration.Plugin.Name,
			err,
		)
	}

	if err := os.MkdirAll(filepath.Join(migration.Plugin.Directory, "bin"), 0o755); err != nil {
		return err
	}

	draft, err := writeDraft(path, data)

	if err != nil {
		return err
	}

	defer os.Remove(draft)

	var moved []string

	defer func() {
		if err != nil {
			for _, from := range slices.Backward(moved) {
				if undo := os.Rename(migration.Moves[from], from); undo != nil {
					err = errors.Join(err, fmt.Errorf("move %s back: %w", from, undo))
				}
			}
		}
	}()

	for _, from := range sources {
		if err := os.Rename(from, migration.Moves[from]); err != nil {
			return err
		}

		moved = append(moved, from)
	}

	return os.Rename(draft, path)
}

// writeDraft writes data to a temporary file next to path and returns its
// name.
func writeDraft(path string, data []byte) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-")

	if err != nil {
		return "", err
	}

	_, err = file.Write(data)
	err = errors.Join(err, file.Chmod(0o644), file.Sync(), file.Close())

	if err != nil {
		_ = os.Remove(file.Name())
		return "", fmt.Errorf("write %s: %w", path, err)
	}

	return file.Name(), nil
}

// scriptReport is what a handler script does that has no direct
// equivalent in version 2.
type scriptReport struct {
	callsNext, wraps bool
	exports          []string
	helpers          []string
	commands         []string
}

var (
	exportPattern = regexp.MustCompile(`^\s*export\s+([A-Za-z_][A-Za-z0-9_]*)=`)
	helperPattern = regexp.MustCompile(`taito::[a-z_:]+`)
	commandCheck  = regexp.MustCompile(`taito_command\}?"?\s*[!=]=\s*"?([a-z0-9*-]+)`)
)

// helperEquivalents are the Bash helpers that taito-go ext replaces.
var helperEquivalents = map[string]string{ //nolint:gosec // command names, not credentials
	"taito::call_next":           "",
	"taito::confirm":             cliname.Command + " ext confirm",
	"taito::print_plugin_title":  cliname.Command + " ext title",
	"taito::open_browser":        cliname.Command + " ext open",
	"taito::skip_if_not":         "",
	"taito::execute_on_host":     cliname.Command + " ext run-on-host --background",
	"taito::execute_on_host_fg":  cliname.Command + " ext run-on-host",
	"taito::print_plugin_footer": "",
	// Secrets and databases: declare the secrets in secretEnv.
	"taito::expose_secret_by_name":      cliname.Command + " ext secret get",
	"taito::print_secret_values":        cliname.Command + " ext secret get",
	"taito::export_database_config":     cliname.Command + " ext database env",
	"taito::expose_db_user_credentials": cliname.Command + " ext database env --password",
	"taito::show_db_credentials":        cliname.Command + " ext database env --password",
}

func inspectScript(path string) (scriptReport, error) {
	file, err := os.Open(path)

	if err != nil {
		return scriptReport{}, err
	}

	defer file.Close()

	var report scriptReport

	scanner := bufio.NewScanner(file)
	// Handlers may embed long lines, such as base64 data.
	scanner.Buffer(make([]byte, 0, 64<<10), 16<<20)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		if strings.Contains(line, "taito::call_next") {
			report.callsNext, report.wraps = true, false
			continue
		}

		if report.callsNext &&
			!slices.Contains([]string{"fi", "}", "done", "esac", "exit", "exit 0"}, line) {
			report.wraps = true
		}

		if match := exportPattern.FindStringSubmatch(
			line,
		); match != nil &&
			!slices.Contains(report.exports, match[1]) {
			report.exports = append(report.exports, match[1])
		}

		for _, helper := range helperPattern.FindAllString(line, -1) {
			if !slices.Contains(report.helpers, helper) {
				report.helpers = append(report.helpers, helper)
			}
		}

		for _, match := range commandCheck.FindAllStringSubmatch(line, -1) {
			if !slices.Contains(report.commands, match[1]) {
				report.commands = append(report.commands, match[1])
			}
		}
	}

	return report, scanner.Err()
}

func (report scriptReport) notes() []string {
	var notes []string

	if report.wraps {
		notes = append(
			notes,
			"runs code after taito::call_next to wrap the rest of the command; make it a service hook",
		)
	}

	if !report.callsNext {
		notes = append(
			notes,
			"does not call taito::call_next, which ended the command; output {\"type\":\"stop\"} instead",
		)
	}

	if len(report.exports) > 0 {
		notes = append(
			notes,
			"exports "+strings.Join(
				report.exports,
				", ",
			)+" for later steps; output them as values instead",
		)
	}

	for _, helper := range report.helpers {
		if replacement, known := helperEquivalents[helper]; !known {
			notes = append(notes, "uses "+helper+", which only legacyEnvironment provides")
		} else if replacement != "" {
			notes = append(notes, "uses "+helper+"; '"+replacement+"' replaces it")
		}
	}

	return notes
}
