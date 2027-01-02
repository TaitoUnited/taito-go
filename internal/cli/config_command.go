package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/git"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// migrateOptions are the options of config migrate.
type migrateOptions struct {
	file                string
	environments        []string
	write, force, alone bool
	// acceptLost writes taito.yaml although it loses environments that
	// taito-config.sh sets up by name.
	acceptLost bool
	// templatePatterns also converts the environment patterns that only the
	// generic files of the Bash project template set up, such as f-*.
	templatePatterns bool
	// userDefaults migrates ~/.taito/taito-config.sh to
	// ~/.taito/defaults.yaml instead of a project.
	userDefaults bool
	// check compares the migrated project with taito-config.sh instead of
	// migrating, and accept are the differences that are meant.
	check  bool
	accept []string
	// allowDirty writes project files outside a clean Git work tree.
	allowDirty bool
	// checklist is the checklist file, instead of the one under .taito.
	checklist string
}

// legacyConfig returns path, or the nearest taito-config.sh from the
// working directory up.
func (app *App) legacyConfig(path string) (string, error) {
	if path != "" {
		return path, nil
	}

	directory, err := app.workDir()

	if err != nil {
		return "", err
	}

	path, err = project.Find(directory, project.LegacyConfigName)

	if err == nil && path == "" {
		err = fmt.Errorf("no %s found from %s", project.LegacyConfigName, directory)
	}

	return path, err
}

func (app *App) explainConfig(config project.Effective) error {
	report := newReport(app.Stdout)
	report.line("Configuration", config.Path)
	report.line("Version", config.Version)
	report.line("Environment", config.Environment)

	if config.Pattern != "" {
		report.line("Pattern", config.Pattern)
	}

	if config.Name != "" {
		report.line("Project", config.Name)
	}

	// The parts of the configuration, by their path in the project.
	if parts := relativeParts(config.Directory, config.Parts); len(parts) > 0 {
		report.line("Parts", strings.Join(parts, ", "))
	}

	// The files merged with taito.yaml, and what each one set.
	for _, layer := range config.Layers {
		if layer.Kind == project.LayerProject {
			continue
		}

		description := layer.Description()
		report.line(strings.ToUpper(description[:1])+description[1:], layer.Path)

		var paths []string

		for _, setting := range sortedKeys(config.Origins) {
			if config.Origins[setting] == layer.Path {
				paths = append(paths, setting)
			}
		}

		if len(paths) > 0 {
			report.line("  Sets", strings.Join(paths, ", "))
		}
	}

	// What project files read: the variables section, with where each
	// value comes from, and the values that Taito provides.
	for _, name := range sortedKeys(config.Variables) {
		report.line(
			"Variable",
			fmt.Sprintf("%s = %s (%s)", name, config.Variables[name], config.VariableSources[name]),
		)
	}

	taito := config.TaitoValues()

	for _, name := range sortedKeys(taito) {
		report.line("Taito value", name+" = "+taito[name])
	}

	report.line("Agents", agentSummary(config))

	switch compose := config.Compose; {
	case compose == nil:
	case !ops.ComposeRuns(config):
		// The compose commands refuse the environment.
		report.line(
			"Compose",
			"not used in "+config.Environment+": set compose.host to run Compose on a server",
		)
	default:
		files := strings.Join(compose.Files, ", ")

		if files == "" {
			files = "Compose file discovery"
		}

		report.line("Compose", fmt.Sprintf("%s (%s)", config.Directory, files))

		if compose.ProjectName != "" {
			report.line("Compose name", compose.ProjectName)
		}

		if tree := config.Worktree; tree != nil {
			report.line("Worktree", fmt.Sprintf(
				"%s (instance %d): each port of the main checkout plus %d",
				tree.Name, tree.Instance, tree.Offset,
			))

			for _, service := range sortedKeys(tree.Ports) {
				report.line("Worktree port", fmt.Sprintf("%s → %d", service, tree.Ports[service]))
			}

			if shared := tree.Shared; shared != nil {
				report.line("Shared stack", fmt.Sprintf(
					"%s (instance %d) runs %s for every worktree",
					shared.Project, shared.Instance, strings.Join(shared.Services, ", "),
				))

				for _, database := range shared.Databases {
					report.line("Shared database", fmt.Sprintf(
						"%s → %s on %s", database.Alias, database.Name, database.Service,
					))
				}
			}
		}

		for _, alias := range sortedKeys(compose.Targets) {
			report.line("Compose target", alias+" → "+compose.Targets[alias])
		}

		if compose.Host != "" {
			report.line("Compose host", compose.Host)
		}

		switch additions, err := ops.ComposeGenerated(config); {
		case err != nil:
			report.line("Compose service", "not resolved: "+err.Error())
		case additions != nil:
			for _, note := range ops.ComposeServiceNotes(additions) {
				report.line("Compose service", note)
			}
		case len(compose.Services) > 0:
			report.line(
				"Compose service",
				"compose.services is not used on a server: the Compose files of "+
					config.Environment+" set everything themselves",
			)
		}

		if secrets := compose.Secrets; secrets != nil {
			for _, name := range secrets.SecretNames(config.Secrets) {
				report.line("Compose secret", name+" → "+path.Join(secrets.Directory, name))
			}
		}
	}

	if cloudRun := config.CloudRun; cloudRun != nil {
		report.line("Cloud Run", fmt.Sprintf("%s (%s)", cloudRun.Project, cloudRun.Region))

		for _, alias := range sortedKeys(cloudRun.Targets) {
			report.line("Cloud Run target", alias+" → "+cloudRun.Targets[alias])
		}
	}

	if kubernetes := config.Kubernetes; kubernetes != nil {
		report.line("Kubernetes", fmt.Sprintf("%s (%s)", kubernetes.Context, kubernetes.Namespace))

		if kubernetes.Selector != "" {
			report.line("Kubernetes selector", kubernetes.Selector)
		}

		for _, alias := range sortedKeys(kubernetes.Targets) {
			target, err := kubernetes.Target(alias)

			if err != nil {
				return err
			}

			report.line("Kubernetes target", alias+" → "+target.Selector)

			if target.Controller != "" {
				report.line("  Controller", target.Controller)
			}

			if target.Container != "" {
				report.line("  Container", target.Container)
			}
		}
	}

	for _, alias := range sortedKeys(config.Deployments.Terraform) {
		module := config.Deployments.Terraform[alias]
		state := "backend state"

		if module.State != "" {
			state = "state " + module.State
		}

		report.line("Terraform", fmt.Sprintf("%s (%s, %s)", alias, module.Directory, state))

		for _, setting := range module.BackendSettings() {
			report.line("  Backend", setting)
		}

		for _, name := range sortedKeys(module.Variables) {
			if value, err := project.TerraformValue(module.Variables[name]); err == nil {
				report.line("  Variable", name+" = "+value)
			}
		}

		if len(module.ProjectVariables) > 0 {
			report.line("  Project variables", strings.Join(module.ProjectVariables, ", "))
		}

		for _, name := range sortedKeys(module.SecretVariables) {
			report.line("  Secret variable", name+" → "+module.SecretVariables[name])
		}

		if render := module.Render; render != nil {
			target := "-var-file"

			if render.Output != "" {
				target = render.Output
			}

			report.line("  Render", strings.Join(render.Files, ", ")+" → "+target)
		}
	}

	for _, alias := range sortedKeys(config.Deployments.Helm) {
		release := config.Deployments.Helm[alias]
		report.line("Helm release", fmt.Sprintf("%s → %s (%s)", alias, release.Name, release.Chart))

		if release.Render != nil {
			report.line("  Render", strings.Join(release.Render.Files, ", ")+" → --values")
		}
	}

	for _, alias := range sortedKeys(config.Deployments.Pulumi) {
		program := config.Deployments.Pulumi[alias]
		stack := cmp.Or(program.Stack, config.Environment, "the environment")

		report.line("Pulumi", fmt.Sprintf("%s (%s, stack %s)", alias, program.Directory, stack))
		report.line("  Backend", cmp.Or(program.Backend, "not set: commands fail without one"))
		report.line("  Policy packs", strings.Join(program.Packs(), ", "))

		if program.ConfigFile != "" {
			report.line("  Config file", program.ConfigFile)
		}

		if program.CreateStack {
			report.line("  Stack", "created before an update, removed after a destroy")
		}
	}

	for _, alias := range sortedKeys(config.Deployments.Workflows) {
		report.line("Deployment", alias)

		for _, step := range config.Deployments.Workflows[alias] {
			switch {
			case step.Terraform != "":
				report.line("  Terraform", step.Terraform+workflowActionLabel(step.Action))
			case step.Helm != "":
				report.line("  Helm", step.Helm+workflowActionLabel(step.Action))
			case step.Pulumi != "":
				report.line("  Pulumi", step.Pulumi+workflowActionLabel(step.Action))
			case step.Compose != "" && len(step.Services) > 0:
				report.line("  Compose", step.Compose+" "+strings.Join(step.Services, " "))
			case step.Compose != "":
				report.line("  Compose", step.Compose)
			default:
				report.line("  Task", step.Task)
			}
		}
	}

	for _, action := range sortedKeys(config.Deployments.Lifecycle) {
		report.line("Environment", action+" → "+config.Deployments.Lifecycle[action])
	}

	for _, alias := range sortedKeys(config.Images) {
		target := config.Images[alias]
		report.line("Image", alias)

		if target.BakeFile != "" {
			report.line("  Bake", fmt.Sprintf("%s (%s)", target.BakeFile, target.BakeTarget))
		}

		if target.ImageTagVariable != "" {
			report.line("  Image tag", "--image-tag in "+target.ImageTagVariable)
		}

		if promotion := target.Promote; promotion != nil {
			report.line("  Promotion", promotion.From+" → "+promotion.To)
		}
	}

	for _, alias := range sortedKeys(config.Databases) {
		db := config.Databases[alias]
		report.line(
			"Database",
			fmt.Sprintf("%s (%s, %s:%d/%s)", alias, db.Dialect, db.Host, db.TCPPort(), db.Name),
		)

		if db.MigrationsDirectory != "" {
			report.line("  Migrations", db.MigrationsDirectory)
		}

		switch {
		case db.Proxy == nil:
		case db.Proxy.CloudSQL != nil:
			cloud := db.Proxy.CloudSQL
			report.line(
				"  Proxy",
				fmt.Sprintf("Cloud SQL %s/%s/%s", cloud.Project, cloud.Region, cloud.Instance),
			)
		case db.Proxy.Kubernetes != nil:
			kube := db.Proxy.Kubernetes
			proxy := fmt.Sprintf("Kubernetes %s:%d", kube.Target, kube.Port)

			if kube.Namespace != "" {
				proxy += " in namespace " + kube.Namespace
			}

			report.line("  Proxy", proxy)
		case db.Proxy.Local != nil:
			// The commands connect to the published port, not to the host
			// inside the network of the database.
			report.line("  Proxy", "local "+localProxyAddress(db))
		case db.Proxy.SSH != nil:
			// The database address above is the one on the SSH server.
			report.line(
				"  Proxy",
				fmt.Sprintf(
					"SSH tunnel through %s on %s",
					db.Proxy.SSH.Server,
					localProxyAddress(db),
				),
			)
		}
	}

	for _, alias := range sortedKeys(config.Secrets) {
		ref := config.Secrets[alias]
		location := ""

		switch {
		case ref.Google != nil:
			location = fmt.Sprintf(
				"Google Secret Manager %s/%s",
				ref.Google.Project,
				ref.Google.Name,
			)
		case ref.Kubernetes != nil:
			location = fmt.Sprintf("Kubernetes %s/%s", ref.Kubernetes.Name, ref.Kubernetes.Key)
		case ref.AWS != nil:
			location = fmt.Sprintf("%s %s", ref.RemoteStore(), ref.AWS.Name)
		case ref.File != nil:
			location = "file " + ref.File.Path
		case ref.Plugin != nil:
			location = fmt.Sprintf(
				"plugin store %s, %s",
				ref.Plugin.Store,
				ref.Plugin.StoreName(alias),
			)
		}

		if location != "" {
			report.line(
				"Secret",
				fmt.Sprintf("%s (%s%s)", alias, location, secretDefaultsNote(ref)),
			)
		}
	}

	for _, name := range sortedKeys(config.Tasks) {
		task := config.Tasks[name]
		execution := "host"

		if task.AliasOf != "" {
			continue
		}

		if image := task.Image; image != "" {
			execution = image
		}

		report.line(
			"Task",
			fmt.Sprintf(
				"%s (%s, %s) [%s]",
				name,
				task.Directory(config.Directory),
				execution,
				strings.Join(task.Sources, " + "),
			),
		)

		if len(task.SecretEnv) > 0 {
			report.line("  Secret env", strings.Join(task.SecretEnv, ", "))
		}

		for _, variable := range sortedKeys(task.SecretRefs) {
			report.line("  Secret ref", variable+" → "+task.SecretRefs[variable])
		}
	}

	if choice, err := app.chooseToolsImage(); err == nil {
		report.line("Tools image", choice.String())
	}

	if config.Tools != nil {
		for _, tool := range sortedKeys(config.Tools.Versions) {
			report.line("Tool version", tool+" "+config.Tools.Versions[tool])
		}
	}

	return report.flush()
}

// validationReport is the JSON form of config validate.
type validationReport struct {
	SchemaVersion int    `json:"schemaVersion"`
	Valid         bool   `json:"valid"`
	ConfigPath    string `json:"configPath,omitempty"`
	// Error holds the problems of an invalid configuration, one per line.
	Error string `json:"error,omitempty"`
	// UnfetchedPlugins are the remote plugins whose manifests were not
	// checked, because they are not in the cache.
	UnfetchedPlugins []string `json:"unfetchedPlugins,omitempty"`
	// Warnings are problems of a valid configuration, such as a secret
	// file that Git does not ignore.
	Warnings []string `json:"warnings,omitempty"`
	// Defaults are the defaults and overrides files that were merged with
	// taito.yaml, from the lowest precedence to the highest.
	Defaults []project.Layer `json:"defaults,omitempty"`
	// Parts are the files of .taito that were joined with
	// taito.yaml, by their path in the project.
	Parts []string `json:"parts,omitempty"`
}

// relativeParts returns the parts of a configuration by their path in the
// project, with slashes.
func relativeParts(directory string, parts []string) []string {
	relative := make([]string, 0, len(parts))

	for _, part := range parts {
		if path, err := filepath.Rel(directory, part); err == nil {
			part = path
		}

		relative = append(relative, filepath.ToSlash(part))
	}

	return relative
}

// ignoredParts reports the parts that Git ignores: they would be missing
// from the repository, and so in CI/CD and for everyone else, where the
// configuration would be read without them.
func (app *App) ignoredParts(file project.File) error {
	directory := filepath.Dir(file.Path)
	repository := git.Repository{Directory: directory, Runner: app.Runner}

	var problems []error

	for _, part := range relativeParts(directory, file.Parts()) {
		if ignored, known := repository.Ignored(context.Background(), part); known && ignored {
			problems = append(problems, fmt.Errorf(
				"%s: Git ignores this part of the configuration, so it would be missing from the "+
					"repository; %s", filepath.Join(directory, filepath.FromSlash(part)), ignoreAdvice,
			))
		}
	}

	return errors.Join(problems...)
}

// ignoreAdvice tells which rule of .gitignore a project needs.
const ignoreAdvice = "ignore only /" + project.IgnoredDirectory + "/ in .gitignore, not all of " +
	project.PartsDirectory

// oldIgnoreRule returns a warning when the .gitignore of the project of
// directory ignores all of .taito, as the migrations of the first previews
// wrote it: a part of the configuration added there would not be committed.
func oldIgnoreRule(directory string) string {
	data, err := os.ReadFile(filepath.Join(directory, ".gitignore"))

	if err != nil {
		return ""
	}

	for number, line := range strings.Split(string(data), "\n") {
		if project.OldIgnoreRule(line) {
			return fmt.Sprintf(
				".gitignore:%d ignores all of %s, where the parts of the configuration are kept; %s",
				number+1,
				project.PartsDirectory,
				ignoreAdvice,
			)
		}
	}

	return ""
}

// unignoredOverrides warns when Git does not ignore taito.user.yaml, the
// developer's own settings, which do not belong in the repository.
func (app *App) unignoredOverrides(file project.File) []string {
	for _, layer := range file.Layers() {
		if layer.Kind != project.LayerOverrides {
			continue
		}

		repository := git.Repository{Directory: filepath.Dir(file.Path), Runner: app.Runner}

		if ignored, known := repository.Ignored(
			context.Background(),
			project.UserOverridesName,
		); known &&
			!ignored {
			return []string{
				fmt.Sprintf(
					"Git does not ignore %s, your own settings for local, so they would be committed; "+
						"add the line /%s to .gitignore",
					project.UserOverridesName,
					project.UserOverridesName,
				),
			}
		}
	}

	return nil
}

// validateDefaults checks a defaults file alone, outside a project.
func (app *App) validateDefaults(path string) error {
	err := project.ValidateDefaults(path)

	if !app.jsonOutput() {
		if err != nil {
			return err
		}

		return ui.Write(app.Stdout, ui.Status{Tone: ui.Good, Text: "Valid defaults: " + path})
	}

	report := validationReport{SchemaVersion: 1, Valid: err == nil, ConfigPath: path}

	if err != nil {
		report.Error = err.Error()
	}

	if err := json.NewEncoder(app.Stdout).Encode(report); err != nil {
		return err
	}

	if !report.Valid {
		return resultFailure{process.ExitStatus(1)}
	}

	return nil
}

// validateConfig checks taito.yaml, every environment and the plugin
// manifests. With JSON output an invalid configuration is reported on
// stdout, and the command exits with status 1 without a message.
func (app *App) validateConfig(fetch bool) error {
	app.cachedPlugins = !fetch
	report := validationReport{SchemaVersion: 1}
	file, err := app.load()

	if err == nil {
		report.ConfigPath = file.Path

		for _, source := range file.Unfetched() {
			report.UnfetchedPlugins = append(report.UnfetchedPlugins, source.Raw)

			if _, err := fmt.Fprintf(
				app.Stderr,
				"note: plugin %s is not fetched; its manifest was not checked "+
					"(run '"+rootName+" extension fetch' or '"+rootName+" config validate --fetch')\n",
				source.Raw,
			); err != nil {
				return err
			}
		}

		if err = file.Validate(); err == nil {
			err = app.validateExtensions(file)
		}

		if err == nil {
			err = app.ignoredParts(file)
		}

		if err == nil {
			err = errors.Join(addressProblems(file)...)
		}

		if err == nil {
			err = composeServiceProblems(file)
		}

		for _, layer := range file.Layers() {
			if layer.Kind != project.LayerProject {
				report.Defaults = append(report.Defaults, layer)
			}
		}

		report.Parts = relativeParts(filepath.Dir(file.Path), file.Parts())

		if err == nil {
			report.Warnings = append(app.unignoredSecretFiles(file), file.ComposeWarnings()...)
			report.Warnings = append(report.Warnings, file.LongNameProblems()...)
			report.Warnings = append(report.Warnings, file.VariableWarnings()...)
			report.Warnings = append(report.Warnings, file.LinkWarnings()...)
			report.Warnings = append(report.Warnings, file.PulumiWarnings()...)
			report.Warnings = append(report.Warnings, composeVariableWarnings(file)...)
			report.Warnings = append(report.Warnings, composeServiceWarnings(file)...)
			report.Warnings = append(report.Warnings, app.unignoredOverrides(file)...)

			if warning := oldIgnoreRule(filepath.Dir(file.Path)); warning != "" {
				report.Warnings = append(report.Warnings, warning)
			}

			report.Warnings = append(report.Warnings, shortFormWarnings(newRoot(&App{}), file)...)
			report.Warnings = append(report.Warnings, addressWarnings(file)...)
			report.Warnings = append(report.Warnings, bashLeftovers(file)...)

			if _, err := os.Stat(
				filepath.Join(filepath.Dir(file.Path), project.LegacyUserConfigName),
			); err == nil {
				report.Warnings = append(
					report.Warnings,
					fmt.Sprintf(
						"%s is not read; move your settings to %s, which every command reads for local",
						project.LegacyUserConfigName,
						project.UserOverridesName,
					),
				)
			}

			for _, warning := range report.Warnings {
				writeNote(app.Stderr, ui.Warn, "%s", warning)
			}
		}
	}

	if !app.jsonOutput() {
		if err != nil {
			return err
		}

		blocks := []ui.Block{ui.Status{Tone: ui.Good, Text: "Valid configuration: " + file.Path}}

		for _, part := range report.Parts {
			blocks = append(blocks, ui.Text("  with part: "+part))
		}

		for _, layer := range report.Defaults {
			blocks = append(blocks, ui.Text("  with "+layer.Description()+": "+layer.Path))
		}

		return ui.Write(app.Stdout, blocks...)
	}

	report.Valid = err == nil

	if err != nil {
		report.Error = err.Error()
	}

	if err := json.NewEncoder(app.Stdout).Encode(report); err != nil {
		return err
	}

	if !report.Valid {
		return resultFailure{process.ExitStatus(1)}
	}

	return nil
}

// explanation is the JSON form of config explain.
type explanation struct {
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	// Pattern is the entry of environments that Environment matched, such
	// as pr-*, when taito.yaml does not name the environment.
	Pattern string `json:"pattern,omitempty"`
	// Project is the name of the project, if taito.yaml sets one.
	Project   string `json:"project,omitempty"`
	Directory string `json:"directory"`
	// Layers are the files that make up the configuration, from the lowest
	// precedence to the highest: the user defaults, the organization
	// defaults, taito.yaml and, for local, taito.user.yaml, those that
	// were read. Origins names the file of each setting that a defaults or
	// overrides file set, by dotted path, such as tools.versions.terraform;
	// the other settings come from taito.yaml.
	Layers  []project.Layer   `json:"layers"`
	Origins map[string]string `json:"origins,omitempty"`
	// Parts are the files of .taito that were joined with
	// taito.yaml, by their path in the project.
	Parts []string `json:"parts,omitempty"`
	// Variables are the variables section of the environment, by name:
	// each value, with the references between variables replaced, and
	// where it comes from, a defaults or overrides file or the section of
	// taito.yaml, such as environments.dev.variables. TaitoValues are the
	// TAITO_* values that Taito provides for the environment.
	Variables   map[string]explainedVariable `json:"variables,omitempty"`
	TaitoValues map[string]string            `json:"taitoValues"`
	// Config holds the resolved sections with the field names of taito.yaml.
	// Its secrets are resolved: each has the settings that it takes from
	// secretDefaults, as if it set them itself.
	Config map[string]any `json:"config"`
	// SecretsFromDefaults lists, by secret, the settings that it took from
	// secretDefaults, such as store and google.project.
	SecretsFromDefaults map[string][]string `json:"secretsFromDefaults,omitempty"`
	// LocalProxies are the addresses that the database commands connect to,
	// by the alias of a database with a local proxy.
	LocalProxies map[string]string `json:"localProxies,omitempty"`
	// ToolsImage is the tools image of container mode, where it comes
	// from and, for an image with a variant, which variant and why. It is
	// left out when no image is set.
	ToolsImage *toolsImageChoice `json:"toolsImage,omitempty"`
	// Agents is what the policy for AI agents says of the environment.
	Agents explainedAgents `json:"agents"`
}

// explainedAgents is the policy for AI agents in one environment: what it
// decides for a command that changes the environment, for one that
// removes data or resources and for printing secret values, each allow,
// approve or deny, and the same as a sentence.
type explainedAgents struct {
	Change      string `json:"change"`
	Destructive string `json:"destructive"`
	Secrets     string `json:"secrets"`
	Summary     string `json:"summary"`
}

// explainAgents returns the policy for AI agents of config as data.
func explainAgents(config project.Effective) explainedAgents {
	environment := cmp.Or(config.Environment, project.ZoneEnvironment)
	names := map[project.AgentDecision]string{
		project.AgentAllowed:  "allow",
		project.AgentApproval: "approve",
		project.AgentDenied:   "deny",
	}
	change, _ := config.Agents.Decide(environment, false)
	destructive, _ := config.Agents.Decide(environment, true)
	secrets := "allow"

	if config.Agents.SecretsDenied() {
		secrets = "deny"
	}

	return explainedAgents{
		Change: names[change], Destructive: names[destructive], Secrets: secrets,
		Summary: agentSummary(config),
	}
}

// localProxyAddress is the address on this computer of db, which has a
// local or SSH proxy.
func localProxyAddress(db project.Database) string {
	host, port := db.ClientEndpoint()
	return net.JoinHostPort(host, strconv.Itoa(port))
}

// explainedVariable is a variable of the variables section with where
// its value comes from.
type explainedVariable struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}

// explainedTask is a task with where it comes from.
type explainedTask struct {
	project.Task `yaml:",inline"`

	Manifest string   `yaml:"manifest,omitempty"`
	Sources  []string `yaml:"sources,omitempty"`
}

// secretDefaultsNote tells which settings of ref came from secretDefaults,
// for config explain.
func secretDefaultsNote(ref project.Secret) string {
	switch {
	case len(ref.FromDefaults) == 0:
		return ""
	case slices.Contains(ref.FromDefaults, "store"):
		return ", from secretDefaults"
	default:
		return ", " + strings.Join(ref.FromDefaults, " and ") + " from secretDefaults"
	}
}

// explainConfigJSON prints the sections that explainConfig describes. The
// plugins, legacy and zone sections are left out: their settings are free
// form and may hold values that do not belong in a report.
func (app *App) explainConfigJSON(config project.Effective) error {
	tasks := make(map[string]explainedTask, len(config.Tasks))

	for name, task := range config.Tasks {
		if task.AliasOf != "" {
			continue
		}

		tasks[name] = explainedTask{Task: task.Task, Manifest: task.Manifest, Sources: task.Sources}
	}

	sections := struct {
		Compose        *project.Compose            `yaml:"compose,omitempty"`
		CloudRun       *project.CloudRun           `yaml:"cloudRun,omitempty"`
		Kubernetes     *project.Kubernetes         `yaml:"kubernetes,omitempty"`
		Databases      map[string]project.Database `yaml:"databases,omitempty"`
		SecretDefaults *project.SecretDefaults     `yaml:"secretDefaults,omitempty"`
		Secrets        map[string]project.Secret   `yaml:"secrets,omitempty"`
		Images         map[string]project.Image    `yaml:"images,omitempty"`
		Deployments    project.Deployments         `yaml:"deployments,omitempty"`
		Tasks          map[string]explainedTask    `yaml:"tasks,omitempty"`
		Links          map[string]project.Link     `yaml:"links,omitempty"`
		Tools          *project.Tools              `yaml:"tools,omitempty"`
	}{config.Compose, config.CloudRun, config.Kubernetes, config.Databases, config.SecretDefaults, config.Secrets,
		config.Images, config.Deployments, tasks, config.Links, config.Tools}

	fromDefaults := map[string][]string{}

	for alias, ref := range config.Secrets {
		if len(ref.FromDefaults) > 0 {
			fromDefaults[alias] = ref.FromDefaults
		}
	}

	// The configuration types carry the field names of taito.yaml as YAML
	// tags, so the report goes through YAML to get them.
	data, err := yaml.Marshal(sections)

	if err != nil {
		return fmt.Errorf("encode configuration: %w", err)
	}

	report := explanation{
		SchemaVersion: 1,
		ConfigPath:    config.Path,
		Environment:   config.Environment,
		Pattern:       config.Pattern,
		Project:       config.Name,
		Directory:     config.Directory,
		Layers:        config.Layers,
		Origins:       config.Origins,
		Parts:         relativeParts(config.Directory, config.Parts),
		TaitoValues:   config.TaitoValues(),
		Config:        map[string]any{},
		Agents:        explainAgents(config),
	}

	if len(config.Variables) > 0 {
		report.Variables = make(map[string]explainedVariable, len(config.Variables))

		for name, value := range config.Variables {
			report.Variables[name] = explainedVariable{value, config.VariableSources[name]}
		}
	}

	if len(fromDefaults) > 0 {
		report.SecretsFromDefaults = fromDefaults
	}

	if err := yaml.Unmarshal(data, &report.Config); err != nil {
		return fmt.Errorf("decode configuration: %w", err)
	}

	if choice, err := app.chooseToolsImage(); err == nil {
		report.ToolsImage = &choice
	}

	for alias, db := range config.Databases {
		if db.Proxy != nil && db.Proxy.Local != nil {
			if report.LocalProxies == nil {
				report.LocalProxies = map[string]string{}
			}

			report.LocalProxies[alias] = localProxyAddress(db)
		}
	}

	return json.NewEncoder(app.Stdout).Encode(report)
}

func workflowActionLabel(action string) string {
	if action == "" {
		return ""
	}

	return " (" + action + ")"
}

// legacyHome is the directory whose .taito/taito-config.sh the runtime
// reads: TAITO_HOME, or the home directory.
func legacyHome() (string, error) {
	if home := os.Getenv("TAITO_HOME"); home != "" {
		return home, nil
	}

	return os.UserHomeDir()
}

// migrateUserDefaults evaluates ~/.taito/taito-config.sh and prints a
// draft of ~/.taito/defaults.yaml, or writes it with --write, with a
// report on stderr. It writes nothing outside the project unless asked.
func (app *App) migrateUserDefaults(ctx context.Context, options migrateOptions) error {
	home, err := legacyHome()

	if err != nil {
		return err
	}

	legacy := filepath.Join(home, ".taito", project.LegacyConfigName)

	if _, err := os.Stat(legacy); err != nil {
		return fmt.Errorf("no %s to migrate: %w", legacy, err)
	}

	target := filepath.Join(filepath.Dir(settingsPath()), project.UserDefaultsName)

	if _, err := os.Stat(target); options.write && !options.force && err == nil {
		return fmt.Errorf("%s exists; use --force to replace it", target)
	}

	runner := app.Runner

	if !debugOutput() {
		runner = untraced(runner)
	}

	evaluator := project.LegacyEvaluator{
		File:    legacy,
		Home:    home,
		Path:    os.Getenv("PATH"),
		Runner:  runner,
		Timeout: time.Minute,
	}
	run, err := evaluator.Evaluate(ctx, "")

	if err != nil {
		return err
	}

	draft, groups := project.MigrateUserDefaults(run.Variables)

	if options.write {
		err = fsutil.WriteAtomic(target, 0o644, func(out io.Writer) error {
			_, err := out.Write(draft)
			return err
		})
	} else {
		_, err = app.Stdout.Write(draft)
	}

	if err != nil {
		return err
	}

	return ui.Write(
		app.Stderr,
		userDefaultsReport(
			legacy,
			target,
			len(run.Variables),
			groups,
			options.write,
			ui.Terminal(app.Stderr),
		)...,
	)
}

// migrateConfig evaluates taito-config.sh for each environment and prints
// or writes the converted taito.yaml, with a report on stderr.
func (app *App) migrateConfig(ctx context.Context, options migrateOptions) error {
	if options.userDefaults {
		return app.migrateUserDefaults(ctx, options)
	}

	path, err := app.legacyConfig(options.file)

	if err != nil {
		return err
	}

	target := filepath.Join(filepath.Dir(path), project.ConfigName)

	home, err := legacyHome()

	if err != nil {
		return err
	}

	// --verbose would print the whole evaluation script for each
	// environment; TAITO_DEBUG shows it.
	runner := app.Runner

	if !debugOutput() {
		runner = untraced(runner)
	}

	evaluator := project.LegacyEvaluator{File: path, Home: home, UserConfig: !options.alone,
		Path: os.Getenv("PATH"), Runner: runner, Timeout: time.Minute}

	return app.migrateProject(ctx, options, evaluator, path, target)
}

// debugOutput tells whether TAITO_DEBUG or taito_debug asks for debug output.
func debugOutput() bool {
	for _, name := range []string{"TAITO_DEBUG", "taito_debug"} {
		switch strings.ToLower(os.Getenv(name)) {
		case "1", "true", "yes":
			return true
		}
	}

	return false
}

// untraced returns runner without the trace of --verbose, where it can.
func untraced(runner process.Runner) process.Runner {
	switch runner := runner.(type) {
	case process.Exec:
		runner.Trace = nil
		return runner
	case process.Container:
		runner.Runner = untraced(runner.Runner)
		return runner
	}

	return runner
}

// unignoredSecretFiles warns about the secret files of every environment
// that Git does not ignore in the repository of the project, as their
// values would be committed with the project.
func (app *App) unignoredSecretFiles(file project.File) []string {
	// A pattern, such as pr-*, counts by a name that it matches.
	var environments []string

	for _, sample := range file.Samples("") {
		environments = append(environments, sample.Name)
	}

	if !slices.Contains(environments, project.LocalEnvironment) {
		environments = append(environments, project.LocalEnvironment)
	}

	paths := map[string][]string{}

	for _, name := range environments {
		config, err := file.Resolve(name)

		if err != nil {
			continue
		}

		for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
			if ref := config.Secrets[alias]; ref.File != nil &&
				!slices.Contains(paths[ref.File.Path], alias) {
				paths[ref.File.Path] = append(paths[ref.File.Path], alias)
			}
		}
	}

	repository := git.Repository{Directory: filepath.Dir(file.Path), Runner: app.Runner}

	var warnings []string

	for _, path := range slices.Sorted(maps.Keys(paths)) {
		if ignored, known := repository.Ignored(context.Background(), path); known && !ignored {
			warnings = append(
				warnings,
				fmt.Sprintf(
					"Git does not ignore %s, the file of secret %s, so its value would be committed; "+
						"add it to .gitignore, such as with the line /secrets/",
					path,
					strings.Join(quoted(paths[path]), ", "),
				),
			)
		}
	}

	return warnings
}

// quoted quotes each of names.
func quoted(names []string) []string {
	result := make([]string, len(names))

	for index, name := range names {
		result[index] = strconv.Quote(name)
	}

	return result
}
