package cli

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/bridge"
	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/project"
)

type toolCheck struct {
	Name     string `json:"name"`
	Path     string `json:"path,omitempty"`
	Version  string `json:"version,omitempty"`
	Problem  string `json:"problem,omitempty"`
	Optional bool   `json:"optional,omitempty"`
}

type doctorReport struct {
	SchemaVersion int         `json:"schemaVersion"`
	Platform      string      `json:"platform"`
	Directory     string      `json:"directory"`
	NativeConfig  string      `json:"nativeConfig,omitempty"`
	ConfigError   string      `json:"configError,omitempty"`
	Environment   string      `json:"environment,omitempty"`
	ProjectConfig string      `json:"projectConfig,omitempty"`
	Runtime       string      `json:"legacyRuntime,omitempty"`
	RuntimeError  string      `json:"legacyRuntimeError,omitempty"`
	Tools         []toolCheck `json:"tools"`
	// Extensions are informational: legacy layouts still run.
	Extensions []extensionCheck `json:"extensions,omitempty"`
	// ExtensionSteps are steps of version 2 extensions that do not run
	// where their manifests place them; errors are problems.
	ExtensionSteps []bridge.AnchorProblem `json:"extensionSteps,omitempty"`
	ExtensionError string                 `json:"extensionError,omitempty"`
	// RemotePlugins are the git and archive plugins of taito.yaml; missing
	// ones are fetched when a command needs them.
	RemotePlugins []remotePlugin `json:"remotePlugins,omitempty"`
}

// versionCheck reads a tool's version and reports a problem when it is too
// old. Tools without a check are only looked up on PATH.
type versionCheck struct {
	executable string
	args       []string
	minimum    int // lowest supported major version, or 0
}

var versionChecks = map[string]versionCheck{
	"bats":           {"bats", []string{"--version"}, 0},
	"docker":         {"docker", []string{"version", "--format", "{{.Client.Version}}"}, 0},
	"docker compose": {"docker", []string{"compose", "version", "--short"}, 2},
	"docker buildx":  {"docker", []string{"buildx", "version"}, 0},
	"helm":           {"helm", []string{"version", "--short"}, 3},
	"kubectl":        {"kubectl", []string{"version", "--client"}, 0},
	"terraform":      {"terraform", []string{"version"}, 0},
}

var versionNumber = regexp.MustCompile(`v?(\d+)\.\d+(\.\d+)?`)

func (app *App) doctor(ctx context.Context, strict bool) error {
	report, err := app.discover()

	if err != nil {
		return err
	}

	// The Bash CLI needs bash and runs its tools in a Docker container.
	legacy := report.ProjectConfig != "" || report.NativeConfig == ""
	tools := []string{"git"}

	if legacy {
		tools = append(tools, "bash", "docker")
	}

	var legacySettings []*project.LegacyConfig
	var manifests []string

	if report.NativeConfig != "" || app.env != "" {
		config, err := app.resolve()

		if err != nil {
			report.ConfigError = err.Error()
		} else {
			report.Environment = config.Environment
			tools = append(tools, projectTools(config)...)

			if config.Legacy != nil {
				legacySettings = append(legacySettings, config.Legacy)
			}

			manifests = appendManifests(manifests, config.Plugins)
		}
	}

	report.inspectExtensions(legacySettings, manifests)

	if report.NativeConfig != "" {
		report.RemotePlugins = inspectRemotePlugins(report.NativeConfig)
	}

	slices.Sort(tools)

	for _, name := range slices.Compact(tools) {
		report.Tools = append(report.Tools, app.checkTool(ctx, name, strict))
	}

	bats := app.checkTool(ctx, "bats", strict)
	bats.Optional = true
	report.Tools = append(report.Tools, bats)

	if err := app.write(report, report.writeText); err != nil || !strict {
		return err
	}

	if problems := report.problems(legacy); problems > 0 {
		return fmt.Errorf("doctor found %d problem(s)", problems)
	}

	return nil
}

// discover finds the project configuration and the compatibility runtime.
func (app *App) discover() (doctorReport, error) {
	directory, err := app.workDir()

	if err != nil {
		return doctorReport{}, err
	}

	legacyConfig, err := project.Find(directory, project.LegacyConfigName)

	if err != nil {
		return doctorReport{}, err
	}

	nativeConfig, err := project.Find(directory, project.ConfigName)

	if err != nil {
		return doctorReport{}, err
	}

	report := doctorReport{
		SchemaVersion: 1,
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		Directory:     directory,
		NativeConfig:  nativeConfig,
		ProjectConfig: legacyConfig,
	}

	if runner := containerRunner(); runner != "" {
		report.Runtime = runner
		_, err = os.Stat(runner)
	} else {
		var root string

		if root, err = bridge.FindLegacyRoot(); err == nil {
			report.Runtime = bridge.LegacyRuntime(root)
		}
	}

	if err != nil {
		report.RuntimeError = err.Error()
	}

	return report, nil
}

// inspectExtensions finds the enabled extensions and checks the steps of
// those with version 2 manifests and of the plugins of taito.yaml.
func (report *doctorReport) inspectExtensions(legacy []*project.LegacyConfig, manifests []string) {
	home, err := os.UserHomeDir()

	if err != nil {
		return
	}

	projectDir := report.Directory

	if config := cmp.Or(report.ProjectConfig, report.NativeConfig); config != "" {
		projectDir = filepath.Dir(config)
	}

	sources := settingSources(report.ProjectConfig, home, report.NativeConfig, legacy)
	report.Extensions = enabledExtensions(sources, home, projectDir)

	if report.ExtensionSteps, err = checkAnchors(sources, report.Extensions, manifests); err != nil {
		report.ExtensionError = err.Error()
	}
}

func (app *App) checkTool(ctx context.Context, name string, version bool) toolCheck {
	check, known := versionChecks[name]
	executable := name

	if known {
		executable = check.executable
	}

	tool := toolCheck{Name: name}
	tool.Path, _ = exec.LookPath(executable)

	if tool.Path == "" || !version || !known {
		return tool
	}

	output, err := process.Use(app.Runner).Output(ctx, process.New("", append([]string{executable}, check.args...)...), nil)

	if err != nil {
		tool.Problem = "version check failed: " + strings.TrimSpace(process.Stderr(err))
		return tool
	}

	tool.Version, _, _ = strings.Cut(strings.TrimSpace(string(output)), "\n")

	if check.minimum > 0 {
		match := versionNumber.FindStringSubmatch(tool.Version)
		major := 0

		if match != nil {
			major, _ = strconv.Atoi(match[1])
		}

		if major < check.minimum {
			tool.Problem = fmt.Sprintf("version %d or later is required", check.minimum)
		}
	}

	return tool
}

// problems counts what makes the checkout unusable: a broken configuration,
// a missing Bash CLI when it is needed, and missing or outdated tools.
func (report doctorReport) problems(legacy bool) int {
	count := 0

	if report.ConfigError != "" {
		count++
	}

	if report.ExtensionError != "" {
		count++
	}

	for _, problem := range report.ExtensionSteps {
		if problem.Error {
			count++
		}
	}

	for _, plugin := range report.RemotePlugins {
		if plugin.Problem != "" {
			count++
		}
	}

	if legacy && report.RuntimeError != "" {
		count++
	}

	for _, tool := range report.Tools {
		if !tool.Optional && (tool.Path == "" || tool.Problem != "") {
			count++
		}
	}

	return count
}

func projectTools(config project.Effective) []string {
	var tools []string

	if config.CloudRun != nil {
		tools = append(tools, "gcloud")
	}

	if config.Kubernetes != nil {
		tools = append(tools, "kubectl")
	}

	if config.Compose != nil {
		tools = append(tools, "docker", "docker compose")
	}

	if len(config.Deployments.Helm) != 0 {
		tools = append(tools, "helm")
	}

	if len(config.Deployments.Terraform) != 0 {
		tools = append(tools, "terraform")
	}

	for _, image := range config.Images {
		tools = append(tools, "docker")

		if image.BakeFile != "" {
			tools = append(tools, "docker buildx")
		}
	}

	for _, task := range config.Tasks {
		if task.Image != "" {
			tools = append(tools, "docker")
		}
	}

	for _, db := range config.Databases {
		switch db.Dialect {
		case "postgres":
			tools = append(tools, "psql", "pg_dump", "pg_restore")
		case "mysql":
			tools = append(tools, "mysql", "mysqldump")
		}

		if db.MigrationsDirectory != "" {
			tools = append(tools, "sqitch")
		}

		if db.Proxy != nil && db.Proxy.CloudSQL != nil {
			tools = append(tools, "cloud-sql-proxy")
		}
	}

	for _, ref := range config.Secrets {
		if ref.Google != nil {
			tools = append(tools, "gcloud")
		}
	}

	return tools
}

func (report doctorReport) writeText(out io.Writer) error {
	text := newReport(out)
	text.text("Taito Go preview")
	text.line("Platform", report.Platform)
	text.line("Directory", report.Directory)

	if report.ProjectConfig != "" {
		text.line("Config", report.ProjectConfig)
	} else {
		text.line("Config", "no taito-config.sh found")
	}

	if report.NativeConfig != "" {
		text.line("Go config", report.NativeConfig)
	}

	if report.Environment != "" {
		text.line("Environment", report.Environment)
	}

	if report.ConfigError != "" {
		text.line("Config", report.ConfigError)
	}

	if report.RuntimeError == "" {
		text.line("Compatibility runtime", report.Runtime)
	} else {
		text.line("Compatibility runtime", report.RuntimeError)
	}

	for _, tool := range report.Tools {
		value := tool.Path

		if value == "" {
			value = "not found on PATH"
		}

		if tool.Version != "" {
			value += " (" + tool.Version + ")"
		}

		if tool.Problem != "" {
			value += ": " + tool.Problem
		}

		if tool.Optional {
			value += " (optional)"
		}

		text.line(tool.Name, value)
	}

	for _, check := range report.Extensions {
		text.line("Extension", check.summary())
	}

	if report.ExtensionError != "" {
		text.line("Extension", "error: "+report.ExtensionError)
	}

	writeAnchorProblems(text, report.ExtensionSteps)

	for _, plugin := range report.RemotePlugins {
		text.line("Remote plugin", plugin.summary())
	}

	return text.flush()
}
