package cli

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// instanceMarker stands for the part of an environment name that the `*`
// of a pattern matches, while environment list looks for the settings
// that hold the name: no real environment is called so.
const instanceMarker = "taitoq7x9k"

// instanceName matches what stands in place of the marker.
const instanceName = `([A-Za-z0-9][A-Za-z0-9._-]*?)`

// instanceSource is one place that has the instances of a pattern.
type instanceSource struct {
	pattern string
	// where names the place, such as the Terraform state of a module.
	where   string
	command process.Command
	// line matches a line of the output of command that names an
	// instance, with what the `*` matched as its first group.
	line *regexp.Regexp
	// setting returns the line that an environment has in this place, so
	// that what a named environment has there is not taken for an
	// instance of the pattern. Empty when the environment has none.
	setting func(project.Effective) string
	// taken are the lines of the named environments.
	taken map[string]bool
	// state returns the Terraform state of an environment in this place,
	// for a source that is a state.
	state func(project.Effective) string
}

// listedEnvironment is a row of environment list.
type listedEnvironment struct {
	Name string `json:"name"`
	// Pattern is the pattern that the environment is an instance of; a
	// named environment has none.
	Pattern string `json:"pattern,omitempty"`
	// Sources are the places that the instance was found in.
	Sources []string `json:"sources,omitempty"`
	// Empty tells that the environment is only a Terraform state without
	// resources, which is what a destroy leaves.
	Empty bool `json:"empty,omitempty"`
}

// unsearchedPattern is a pattern whose instances could not be looked for.
type unsearchedPattern struct {
	Pattern string `json:"pattern"`
	Reason  string `json:"reason"`
}

// failedSource is a place that could not be read.
type failedSource struct {
	Pattern string `json:"pattern"`
	Source  string `json:"source"`
	Error   string `json:"error"`
}

type environmentList struct {
	SchemaVersion int                 `json:"schemaVersion"`
	ConfigPath    string              `json:"configPath"`
	Environments  []listedEnvironment `json:"environments"`
	// Unsearched are the patterns that have no place to look in.
	Unsearched []unsearchedPattern `json:"unsearched,omitempty"`
	// Failed are the places that could not be read: the list may lack
	// the instances that only they have.
	Failed []failedSource `json:"failed,omitempty"`
}

func (app *App) environmentList() *cobra.Command {
	return app.command(spec{
		use:   "list",
		short: "List the environments of the project",
		long: "List prints the environments that taito.yaml names, and the environments that exist of each\n" +
			"pattern, such as pr-12 and pr-31 of pr-*. Use it to find the pull request environments that\n" +
			"were never removed.\n\n" +
			"Taito finds the instances of a pattern where a setting holds the name of the environment:\n\n" +
			"  - the Terraform state in Google Cloud Storage, for a module whose backend prefix has\n" +
			"    ${env.name} or ${env.suffix}\n" +
			"  - the Kubernetes namespaces, when kubernetes.namespace has one of them\n" +
			"  - the Helm releases of the namespace, when the name of a release has one of them\n\n" +
			"A Terraform state stays after a destroy, until it is deleted. An environment that is only a\n" +
			"state without resources is marked with (no resources), and with empty in the JSON output, so\n" +
			"that a cleanup can leave it out. A place that cannot be read is told on stderr, and the list then lacks what\n" +
			"only that place has. The command changes nothing and ignores --env.",
		example: examples(
			rootName+" environment list",
			"# The names, such as for a script that removes those of closed pull requests",
			rootName+" environment list --output json",
			"# Print the commands that look for the instances",
			rootName+" environment list --plan",
		),
		args: cobra.NoArgs,
		plan: true,
		json: true,
		run: func(cmd *cobra.Command, _ []string) error {
			file, err := app.load()

			if err != nil {
				return configuration(err)
			}

			list := environmentList{
				SchemaVersion: 1,
				ConfigPath:    file.Path,
				Environments:  []listedEnvironment{},
			}

			var named []project.Effective

			for _, name := range file.Environments() {
				list.Environments = append(list.Environments, listedEnvironment{Name: name})

				// What a named environment has is not an instance of a pattern.
				if config, err := file.Resolve(name); err == nil {
					named = append(named, config)
				}
			}

			var sources []instanceSource

			for _, pattern := range file.Patterns() {
				found, reason := app.instanceSources(file, pattern)

				if len(found) == 0 {
					list.Unsearched = append(list.Unsearched, unsearchedPattern{pattern, reason})
				}

				for _, source := range found {
					source.taken = map[string]bool{}

					for _, config := range named {
						source.taken[source.setting(config)] = true
					}

					sources = append(sources, source)
				}
			}

			if app.plan {
				base, err := file.Resolve("")

				if err != nil {
					return configuration(err)
				}

				var commands []process.Command

				seen := map[string]bool{}

				for _, source := range sources {
					if line := source.command.String(); !seen[line] {
						seen[line] = true

						commands = append(commands, source.command)
					}
				}

				return app.execute(cmd.Context(), base, commands)
			}

			instances, failed, err := app.findInstances(cmd.Context(), file, sources)

			if err != nil {
				return err
			}

			list.Environments = append(list.Environments, instances...)
			list.Failed = failed

			return app.writeValue(
				list,
				func(out io.Writer) error { return list.write(out, app.Stderr) },
			)
		},
	})
}

func (list environmentList) write(out, notes io.Writer) error {
	table := &ui.Table{Tones: []ui.Tone{ui.Accent, ui.Muted, ui.Muted}}

	for _, environment := range list.Environments {
		from := "taito.yaml"

		if environment.Pattern != "" {
			from = environment.Pattern
		}

		sources := strings.Join(environment.Sources, ", ")

		if environment.Empty {
			sources += " (no resources)"
		}

		table.Row(environment.Name, from, sources)
	}

	if len(list.Environments) > 0 {
		if err := ui.Write(out, table); err != nil {
			return err
		}
	}

	for _, pattern := range list.Unsearched {
		writeNote(notes, ui.Muted, "%s: %s", pattern.Pattern, pattern.Reason)
	}

	for _, failure := range list.Failed {
		writeNote(
			notes,
			ui.Warn,
			"%s: could not read the %s, so the list may lack environments: %s",
			failure.Pattern,
			failure.Source,
			failure.Error,
		)
	}

	return nil
}

// noPlaceToLook is why a pattern has no source.
const noPlaceToLook = "no place to look for its environments in: no gcs backend prefix of a Terraform " +
	"module, no kubernetes.namespace and no Helm release name has the name of the environment"

// instanceSources returns the places that hold the instances of pattern,
// found by resolving the configuration for a name with the marker, or
// else why there is none.
func (app *App) instanceSources(file project.File, pattern string) ([]instanceSource, string) {
	config, err := file.Resolve(strings.TrimSuffix(pattern, "*") + instanceMarker)

	// A setting may be too long with the marker, and fine with a number.
	if err != nil {
		return nil, "could not work out where its environments are: " + err.Error()
	}

	var sources []instanceSource

	for _, alias := range sortedKeys(config.Deployments.Terraform) {
		if location := stateFolder(config, alias); strings.Contains(location, instanceMarker) &&
			!strings.Contains(stateBucket(config, alias), instanceMarker) {
			before, _, _ := strings.Cut(location, instanceMarker)
			// The listing of the parent folder prints the folders this deep.
			depth := strings.Count(before, "/") + 1

			sources = append(sources, instanceSource{
				pattern: pattern,
				where:   "Terraform state of " + alias,
				command: process.New(
					config.Directory, "gcloud", "storage", "ls", folders(location, depth-1),
				),
				line: markerLine(location),
				setting: func(config project.Effective) string {
					return folders(stateFolder(config, alias), depth)
				},
				state: func(config project.Effective) string {
					return stateFolder(config, alias) + stateObject
				},
			})
		}
	}

	cluster := config.Kubernetes

	if cluster == nil || strings.Contains(cluster.Context, instanceMarker) {
		return sources, noPlaceToLook
	}

	if _, err := app.providers().Kubernetes(config); err != nil {
		return sources, err.Error()
	}

	if strings.Contains(cluster.Namespace, instanceMarker) {
		return append(sources, instanceSource{
			pattern: pattern,
			where:   "Kubernetes namespace",
			command: process.New(config.Directory, "kubectl", "--context", cluster.Context,
				"get", "namespaces", "--output", "name"),
			line: markerLine("namespace/" + cluster.Namespace),
			setting: func(config project.Effective) string {
				if config.Kubernetes == nil {
					return ""
				}

				return "namespace/" + config.Kubernetes.Namespace
			},
		}), noPlaceToLook
	}

	// Environments that share a namespace differ by the names of their releases.
	for _, alias := range sortedKeys(config.Deployments.Helm) {
		if name := config.Deployments.Helm[alias].Name; strings.Contains(name, instanceMarker) {
			sources = append(sources, instanceSource{
				pattern: pattern,
				where:   "Helm release " + alias,
				command: process.New(
					config.Directory,
					"helm",
					"list",
					"--kube-context",
					cluster.Context,
					"--namespace",
					cluster.Namespace,
					"--all",
					"--short",
				),
				line: markerLine(name),
				setting: func(config project.Effective) string {
					return config.Deployments.Helm[alias].Name
				},
			})
		}
	}

	return sources, noPlaceToLook
}

// stateBucket returns the bucket of the gcs backend of a Terraform
// module, or "" for another backend: prefix is a setting of gcs only.
func stateBucket(config project.Effective, alias string) string {
	backend := config.Deployments.Terraform[alias].Backend
	bucket, _ := backend["bucket"].(string)

	if _, gcs := backend["prefix"].(string); !gcs {
		return ""
	}

	return bucket
}

// stateFolder returns the folder that holds the state of a Terraform
// module with a gcs backend, up to the part of its prefix that names the
// environment, as gcloud storage ls prints it, or "".
func stateFolder(config project.Effective, alias string) string {
	bucket := stateBucket(config, alias)
	prefix, _ := config.Deployments.Terraform[alias].Backend["prefix"].(string)

	if bucket == "" || prefix == "" {
		return ""
	}

	// The state is a file under the prefix, so each part of it is a folder.
	return "gs://" + bucket + "/" + strings.Trim(prefix, "/") + "/"
}

// folders returns path up to and with its slash number count, or all of
// it when it has fewer.
func folders(path string, count int) string {
	for index, char := range path {
		if char != '/' {
			continue
		}

		if count--; count == 0 {
			return path[:index+1]
		}
	}

	return path
}

// stateObject is the state of the default workspace under the prefix of
// a gcs backend.
const stateObject = "default.tfstate"

// destroyed tells whether the environment name is only what a destroy
// leaves: every place that has it is a Terraform state, and no state
// holds a resource. A state that cannot be read counts as one with
// resources, so that an environment is never taken for empty by mistake.
func (app *App) destroyed(
	ctx context.Context,
	file project.File,
	name string,
	sources []instanceSource,
) bool {
	config, err := file.Resolve(name)

	if err != nil || len(sources) == 0 {
		return false
	}

	for _, source := range sources {
		if source.state == nil {
			return false
		}

		command := process.New(config.Directory, "gcloud", "storage", "cat", source.state(config))
		data, err := app.Runner.Output(ctx, command, nil)

		var state struct {
			Resources []json.RawMessage `json:"resources"`
		}

		if err != nil || json.Unmarshal(data, &state) != nil || len(state.Resources) > 0 {
			return false
		}
	}

	return true
}

// markerLine matches text with anything that an environment name may
// hold in place of the marker. Of a path it matches the folders up to
// the one with the marker, which is what a listing of its parent prints.
func markerLine(text string) *regexp.Regexp {
	before, after, _ := strings.Cut(text, instanceMarker)

	if index := strings.Index(after, "/"); index >= 0 {
		after = after[:index+1]
	}

	return regexp.MustCompile(
		"^" + regexp.QuoteMeta(before) + instanceName + regexp.QuoteMeta(after) + "$",
	)
}

// matchedLine is a line that a source takes for an instance.
type matchedLine struct {
	name   string
	source instanceSource
}

// findInstances asks each source and returns the instances, sorted by
// pattern and name, each with the sources that have it, and the sources
// that could not be read.
func (app *App) findInstances(
	ctx context.Context,
	file project.File,
	sources []instanceSource,
) ([]listedEnvironment, []failedSource, error) {
	var (
		found  = []listedEnvironment{}
		failed []failedSource
	)

	outputs := map[string][]string{}
	// The sources that read one listing, by pattern: a line is the
	// instance of the source that matches most of it.
	lines := map[string][]matchedLine{}

	// What a named environment has in a listing is no instance, whichever
	// source of the pattern reads the line.
	taken := map[string]bool{}

	for _, source := range sources {
		for line := range source.taken {
			taken[source.pattern+"\n"+source.command.String()+"\n"+line] = true
		}
	}

	for _, source := range sources {
		command := source.command.String()
		output, read := outputs[command]

		if !read {
			data, err := app.Runner.Output(ctx, source.command, nil)

			switch {
			case err == nil:
			case process.IsInterrupted(ctx, err) || ctx.Err() != nil:
				return nil, nil, err
			case strings.Contains(err.Error(), "matched no objects"):
				// A folder without objects: no environment was created yet.
			default:
				failed = append(
					failed,
					failedSource{source.pattern, source.where, shortFailure(err)},
				)
			}

			output = strings.Split(string(data), "\n")
			outputs[command] = output
		}

		for _, line := range output {
			line = strings.TrimSpace(line)
			match := source.line.FindStringSubmatch(line)
			key := source.pattern + "\n" + command + "\n" + line

			if match == nil || taken[key] {
				continue
			}

			name := strings.TrimSuffix(source.pattern, "*") + match[1]

			if !extension.EnvironmentMatches(source.pattern, name) ||
				slices.Contains(file.Environments(), name) {
				continue
			}

			lines[key] = append(lines[key], matchedLine{name, source})
		}
	}

	// The sources that have each instance.
	places := map[string][]instanceSource{}

	for _, key := range slices.Sorted(maps.Keys(lines)) {
		matches := lines[key]
		shortest := slices.MinFunc(matches, func(a, b matchedLine) int {
			return len(a.name) - len(b.name)
		}).name

		for _, match := range matches {
			if match.name != shortest {
				continue
			}

			index := slices.IndexFunc(found, func(environment listedEnvironment) bool {
				return environment.Name == match.name
			})

			if index < 0 {
				found = append(found, listedEnvironment{
					Name: match.name, Pattern: match.source.pattern,
				})
				index = len(found) - 1
			}

			if !slices.Contains(found[index].Sources, match.source.where) {
				found[index].Sources = append(found[index].Sources, match.source.where)
				places[match.name] = append(places[match.name], match.source)
			}
		}
	}

	for index := range found {
		slices.Sort(found[index].Sources)
		found[index].Empty = app.destroyed(ctx, file, found[index].Name, places[found[index].Name])
	}

	slices.SortStableFunc(found, func(a, b listedEnvironment) int {
		if a.Pattern != b.Pattern {
			return strings.Compare(a.Pattern, b.Pattern)
		}

		return naturalCompare(a.Name, b.Name)
	})

	return found, failed, nil
}

// shortFailure is the first line of an error.
func shortFailure(err error) string {
	text, _, _ := strings.Cut(strings.TrimSpace(err.Error()), "\n")

	return text
}

var digits = regexp.MustCompile(`[0-9]+|[^0-9]+`)

// naturalCompare orders names so that pr-9 comes before pr-12: runs of
// digits compare as numbers, and the rest as text.
func naturalCompare(a, b string) int {
	left, right := digits.FindAllString(a, -1), digits.FindAllString(b, -1)

	for index := 0; index < len(left) && index < len(right); index++ {
		x, y := left[index], right[index]

		if x == y {
			continue
		}

		if x[0] >= '0' && x[0] <= '9' && y[0] >= '0' && y[0] <= '9' {
			x, y = strings.TrimLeft(x, "0"), strings.TrimLeft(y, "0")

			if len(x) != len(y) {
				return len(x) - len(y)
			}
		}

		if order := strings.Compare(x, y); order != 0 {
			return order
		}
	}

	if len(left) != len(right) {
		return len(left) - len(right)
	}

	return strings.Compare(a, b)
}
