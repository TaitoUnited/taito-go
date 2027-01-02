package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

type toolCheck struct {
	Name    string `json:"name"`
	Path    string `json:"path,omitempty"`
	Version string `json:"version,omitempty"`
	// Required is the version that tools.versions of taito.yaml asks for.
	Required string `json:"required,omitempty"`
	Problem  string `json:"problem,omitempty"`
	// Image is the tools image that the tool runs in, in container mode.
	Image string `json:"image,omitempty"`
	// unchecked tells that the tools image could not be looked into.
	unchecked bool
	// Install tells how to install a tool that is missing.
	Install string `json:"install,omitempty"`
	// OffPath is the directory of a tool that Homebrew has installed and
	// PATH lacks, and AddToPath the line that adds the directory to PATH.
	OffPath   string `json:"offPath,omitempty"`
	AddToPath string `json:"addToPath,omitempty"`
	Optional  bool   `json:"optional,omitempty"`
	// Note tells what some commands lack, and does not fail the check.
	Note string `json:"note,omitempty"`
}

type doctorReport struct {
	SchemaVersion int    `json:"schemaVersion"`
	Platform      string `json:"platform"`
	Directory     string `json:"directory"`
	NativeConfig  string `json:"config,omitempty"`
	ConfigError   string `json:"configError,omitempty"`
	// IgnoreWarning tells that .gitignore ignores all of .taito, where
	// the parts of the configuration are kept.
	IgnoreWarning string `json:"ignoreWarning,omitempty"`
	Environment   string `json:"environment,omitempty"`
	// BashConfig is a taito-config.sh of the Bash version of Taito CLI,
	// which config migrate converts.
	BashConfig string `json:"bashConfig,omitempty"`
	// ToolsMode is "host" or "container"; in container mode ToolsImage and
	// ToolsNetwork tell where the tools of the image run.
	ToolsMode    string `json:"toolsMode"`
	ToolsReason  string `json:"toolsReason,omitempty"`
	ToolsImage   string `json:"toolsImage,omitempty"`
	ToolsNetwork string `json:"toolsNetwork,omitempty"`
	// ToolsImageSource is the setting that ToolsImage comes from.
	// ToolsVariant is the variant of the taito-tools image, when the
	// image has one, and ToolsVariantReason why it is that one.
	ToolsImageSource   string      `json:"toolsImageSource,omitempty"`
	ToolsVariant       string      `json:"toolsVariant,omitempty"`
	ToolsVariantReason string      `json:"toolsVariantReason,omitempty"`
	ToolsError         string      `json:"toolsError,omitempty"`
	Tools              []toolCheck `json:"tools"`
	// PluginProblems are what the plugins of taito.yaml do not do where
	// their manifests place it; errors are problems.
	PluginProblems []pluginProblem `json:"pluginProblems,omitempty"`
	PluginError    string          `json:"pluginError,omitempty"`
	// RemotePlugins are the git and archive plugins of taito.yaml; missing
	// ones are fetched when a command needs them.
	RemotePlugins []remotePlugin `json:"remotePlugins,omitempty"`
	// SignIns tell whether the person is signed in to what the environment
	// of --env uses, which --strict checks outside CI/CD. One that is not
	// is a warning, never a problem.
	SignIns []signInCheck `json:"signIns,omitempty"`
}

// signInCheck is a step of auth that doctor checked.
type signInCheck struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	// Fix is the command that puts it in order.
	Fix string `json:"fix,omitempty"`
}

// versionCheck reads a tool's version and reports a problem when it is too
// old. Tools without a check are only looked up on PATH.
type versionCheck struct {
	executable string
	args       []string
	minimum    int // lowest supported major version, or 0
}

var versionChecks = map[string]versionCheck{
	"cloud-sql-proxy": {"cloud-sql-proxy", []string{"--version"}, 0},
	"docker":          {"docker", []string{"version", "--format", "{{.Client.Version}}"}, 0},
	"docker compose":  {"docker", []string{"compose", "version", "--short"}, 2},
	"docker buildx":   {"docker", []string{"buildx", "version"}, 0},
	"gcloud":          {"gcloud", []string{"version"}, 0},
	"git":             {"git", []string{"--version"}, 0},
	"helm":            {"helm", []string{"version", "--short"}, 3},
	"kubectl":         {"kubectl", []string{"version", "--client"}, 0},
	"mysql":           {"mysql", []string{"--version"}, 0},
	"node":            {"node", []string{"--version"}, 0},
	"pulumi":          {"pulumi", []string{"version"}, 3},
	"psql":            {"psql", []string{"--version"}, 0},
	"sqitch":          {"sqitch", []string{"--version"}, 0},
	"terraform":       {"terraform", []string{"version"}, 0},
}

// versionNumber finds the version in the first line that a tool prints,
// such as "Terraform v1.15.8" or "psql (PostgreSQL) 18.6".
var versionNumber = regexp.MustCompile(`(\d+)\.\d+(\.\d+)?`)

// toolVersion returns the version number in the output of a version check.
func toolVersion(line string) string {
	// MariaDB prints the protocol version of the client first:
	// "mysql  Ver 15.1 Distrib 10.11.18-MariaDB".
	if _, distribution, found := strings.Cut(line, "Distrib "); found {
		line = distribution
	}

	return versionNumber.FindString(line)
}

// installHints tell how to install the tools: with Homebrew on macOS where
// a formula has the tool, and from the page of the tool elsewhere.
var installHints = map[string]struct{ brew, page string }{
	"cloud-sql-proxy": {"", "https://cloud.google.com/sql/docs/postgres/sql-proxy#install"},
	"docker":          {"", "https://docs.docker.com/get-docker/"},
	"docker buildx":   {"", "https://docs.docker.com/get-docker/"},
	"docker compose":  {"", "https://docs.docker.com/get-docker/"},
	"gcloud":          {"", "https://cloud.google.com/sdk/docs/install"},
	"git":             {"brew install git", "https://git-scm.com/downloads"},
	"helm":            {"brew install helm", "https://helm.sh/docs/intro/install/"},
	"kubectl":         {"brew install kubectl", "https://kubernetes.io/docs/tasks/tools/"},
	"mysql":           {"brew install mysql-client", "https://dev.mysql.com/downloads/"},
	"mysqldump":       {"brew install mysql-client", "https://dev.mysql.com/downloads/"},
	"node":            {"brew install node", "https://nodejs.org/en/download"},
	"pulumi":          {"brew install pulumi/tap/pulumi", "https://www.pulumi.com/docs/install/"},
	"pg_dump":         {"brew install libpq", "https://www.postgresql.org/download/"},
	"pg_restore":      {"brew install libpq", "https://www.postgresql.org/download/"},
	"psql":            {"brew install libpq", "https://www.postgresql.org/download/"},
	"sqitch":          {"", "https://sqitch.org/download/"},
	"ssh":             {"", "https://www.openssh.com/portable.html"},
	"terraform": {
		"brew install hashicorp/tap/terraform",
		"https://developer.hashicorp.com/terraform/install",
	},
}

// installHint returns how to install a tool on a platform, or "".
func installHint(name, platform string) string {
	hint := installHints[name]

	if platform == "darwin" && hint.brew != "" {
		return hint.brew
	}

	return hint.page
}

// kegOnly names the Homebrew formulas of installHints that Homebrew does
// not link into its bin directory, by their tools: installed, the tools are
// still not on PATH.
var kegOnly = map[string]string{
	"mysql":      "mysql-client",
	"mysqldump":  "mysql-client",
	"pg_dump":    "libpq",
	"pg_restore": "libpq",
	"psql":       "libpq",
}

// homebrewPrefixes are where Homebrew is on Apple silicon and on Intel.
var homebrewPrefixes = []string{"/opt/homebrew", "/usr/local"}

// offPath returns the directory of a tool that is not on PATH, when one of
// the Homebrew prefixes has it in a formula of kegOnly, or "". Taito tells
// about the directory and does not use it: PATH decides which tools run.
func offPath(name, platform string, prefixes []string) string {
	formula, known := kegOnly[name]

	if !known || platform != "darwin" {
		return ""
	}

	for _, prefix := range prefixes {
		directory := filepath.Join(prefix, "opt", formula, "bin")

		if _, err := exec.LookPath(filepath.Join(directory, name)); err == nil {
			return directory
		}
	}

	return ""
}

// addToPath returns the line of a shell that puts directory on PATH.
func addToPath(directory string) string {
	return `export PATH="` + directory + `:$PATH"`
}

// missingToolHint tells how to put the tool on PATH that err could not
// start, when Homebrew has it in a directory that PATH lacks, or "".
func missingToolHint(err error, platform string, prefixes []string) string {
	var missing *exec.Error

	if !errors.As(err, &missing) || !errors.Is(missing, exec.ErrNotFound) {
		return ""
	}

	directory := offPath(missing.Name, platform, prefixes)

	if directory == "" {
		// Pulumi is not in the tools image, so container mode does not
		// bring it either.
		if name := filepath.Base(missing.Name); name == "pulumi" {
			return "Pulumi and Node.js run from this computer, also when the other tools run in the " +
				"tools image. Install Pulumi: " + installHint(
				name,
				platform,
			)
		}

		return ""
	}

	return fmt.Sprintf(
		"%s is in %s, which is not on PATH. Add it, such as in ~/.zshrc:\n  %s",
		missing.Name,
		directory,
		addToPath(directory),
	)
}

func (app *App) doctor(ctx context.Context, strict bool) error {
	report, err := app.discover()

	if err != nil {
		return err
	}

	tools := []string{"git"}

	var required map[string]string
	var cloudRun bool
	var signIns []ops.SignInStep

	if report.NativeConfig != "" {
		report.IgnoreWarning = oldIgnoreRule(filepath.Dir(report.NativeConfig))
	}

	if report.NativeConfig != "" || app.env != "" {
		config, err := app.resolve()

		if err != nil {
			report.ConfigError = err.Error()
		} else {
			report.Environment = config.Environment
			cloudRun = config.CloudRun != nil

			// Like the versions, the sign-ins are read from the tools, so
			// only --strict checks them.
			if strict && app.env != "" && !ciMode() {
				signIns = app.signInSteps(config)
			}

			tools = append(tools, projectTools(config)...)

			if config.Tools != nil {
				required = config.Tools.Versions
			}
		}
	}

	if report.ConfigError == "" && (report.NativeConfig != "" || app.env != "") {
		report.checkGoPlugins(app)
	}

	// The tools of tools.versions are tools of the project too.
	tools = slices.AppendSeq(tools, maps.Keys(required))

	if report.NativeConfig != "" {
		report.RemotePlugins = inspectRemotePlugins(report.NativeConfig)
	}

	report.ToolsMode = toolsOnHost

	slices.Sort(tools)
	tools = slices.Compact(tools)

	// Without a Container runner the developer chose the host.
	container, ok := app.Runner.(process.Container)
	var inImage *imageTools

	switch {
	case !ok:
	case container.Active():
		report.ToolsMode = toolsInContainer
		inImage = &imageTools{}

		if report.ToolsImage, err = container.Image(); err != nil {
			report.ToolsError = err.Error()
			inImage.problem = "no tools image is set"
		} else {
			if choice, err := app.chooseToolsImage(); err == nil &&
				choice.Image == report.ToolsImage {
				report.ToolsImageSource, report.ToolsVariant, report.ToolsVariantReason = choice.Source, choice.Variant, choice.Reason
			}

			inImage.image = report.ToolsImage
			report.ToolsError = inImage.inspect(ctx, container.Runner, tools)

			if report.ToolsError == "" {
				report.ToolsNetwork = container.Network()
			}
		}
	default:
		report.ToolsReason = "Docker is not installed"

		if _, err := app.toolsImage(); err != nil {
			report.ToolsReason = "no tools image is set"
		}
	}

	for _, name := range tools {
		tool := app.checkTool(ctx, name, required[name], strict, inImage)

		if name == "gcloud" && cloudRun && strict && inImage == nil && tool.Path != "" {
			tool.Note = app.gcloudComponentsNote(ctx)
		}

		report.Tools = append(report.Tools, tool)
	}

	report.checkSignIns(ctx, app, signIns)

	if err := app.write(report, report.writeText); err != nil || !strict {
		return err
	}

	if problems := report.problems(); problems > 0 {
		return fmt.Errorf("doctor found %d problem(s)", problems)
	}

	return nil
}

// checkSignIns runs the checks of the steps of auth whose tool was found.
func (report *doctorReport) checkSignIns(ctx context.Context, app *App, steps []ops.SignInStep) {
	for _, step := range steps {
		if step.Check == nil || report.missing(step.Check[0]) {
			continue
		}

		_, err := app.Runner.Output(ctx, process.New(report.Directory, step.Check...), io.Discard)
		check := signInCheck{Name: step.Title, OK: err == nil}

		if err != nil {
			check.Fix = rootName + " auth --env " + report.Environment
		}

		report.SignIns = append(report.SignIns, check)
	}
}

// missing reports whether the tool of the report with name was not found.
func (report *doctorReport) missing(name string) bool {
	return slices.ContainsFunc(report.Tools, func(tool toolCheck) bool {
		return tool.Name == name && (tool.Path == "" || tool.Problem != "")
	})
}

// discover finds the configuration of the project.
func (app *App) discover() (doctorReport, error) {
	directory, err := app.workDir()

	if err != nil {
		return doctorReport{}, err
	}

	bashConfig, err := project.Find(directory, project.LegacyConfigName)

	if err != nil {
		return doctorReport{}, err
	}

	nativeConfig, err := project.Find(directory, project.ConfigName)

	if err != nil {
		return doctorReport{}, err
	}

	return doctorReport{
		SchemaVersion: 1,
		Platform:      runtime.GOOS + "/" + runtime.GOARCH,
		Directory:     directory,
		NativeConfig:  nativeConfig,
		BashConfig:    bashConfig,
	}, nil
}

// checkGoPlugins adds the problems of the plugins of taito.yaml.
func (report *doctorReport) checkGoPlugins(app *App) {
	config, err := app.resolve()

	if err != nil {
		return
	}

	problems, err := checkGoPlugins([]project.Effective{config})

	if err != nil {
		report.PluginError = err.Error()
		return
	}

	for _, message := range problems.errors {
		report.PluginProblems = append(report.PluginProblems, pluginProblem{true, message})
	}

	for _, message := range problems.warnings {
		report.PluginProblems = append(report.PluginProblems, pluginProblem{false, message})
	}
}

// pluginProblem is a problem of a plugin of taito.yaml: an error, or a
// warning about what does not run.
type pluginProblem struct {
	Error   bool   `json:"error,omitempty"`
	Message string `json:"message"`
}

func (problem pluginProblem) String() string {
	if problem.Error {
		return "error: " + problem.Message
	}

	return "warning: " + problem.Message
}

// toolsImagePath stands for the path of a tool that runs in the tools
// image.
const toolsImagePath = "in the tools image"

// imageTools is what doctor found in the tools image in container mode.
type imageTools struct {
	image string
	// found holds the tools that the image has, by their programs.
	found map[string]bool
	// problem tells why the tools were not checked.
	problem string
}

// executable returns the program of the tool name.
func executable(name string) string {
	if check, known := versionChecks[name]; known {
		return check.executable
	}

	return name
}

// inspect checks that Docker has the image, without pulling it, and which
// of tools the image has, with one container. It returns the problem of
// the image, or "".
func (images *imageTools) inspect(
	ctx context.Context,
	docker process.Runner,
	tools []string,
) string {
	present, err := toolsImagePresent(ctx, docker, images.image)

	switch {
	case err != nil:
		images.problem = "the tools image could not be checked"

		return err.Error()
	case !present:
		images.problem = "the tools image is not on this computer"

		return fmt.Sprintf(
			"tools image %q is not on this computer: the first command that runs a tool pulls it, or run "+
				"\"docker pull %s\" now; to use another image, set %s or tools.image, or %s=%s to use the tools on PATH",
			images.image,
			images.image,
			toolsImageVariable,
			toolsModeVariable,
			toolsOnHost,
		)
	}

	var programs []string

	for _, name := range tools {
		if program := executable(
			name,
		); process.ContainerTool(program) &&
			!slices.Contains(programs, program) {
			programs = append(programs, program)
		}
	}

	images.found = map[string]bool{}

	if len(programs) == 0 {
		return ""
	}

	check := process.New(
		"",
		slices.Concat([]string{
			"docker",
			"run",
			"--rm",
			"--pull",
			"never",
			"--entrypoint",
			"sh",
			images.image,
			"-c",
			`for tool; do command -v "$tool" > /dev/null && echo "$tool"; done; true`,
			"sh",
		}, programs)...)
	check.Label = "tools image contents check"
	output, err := docker.Output(ctx, check, nil)

	if err != nil {
		images.found = nil
		images.problem = "the tools in the image could not be listed"

		return fmt.Sprintf("list the tools in the tools image %q: %v", images.image, err)
	}

	for line := range strings.Lines(string(output)) {
		images.found[strings.TrimSpace(line)] = true
	}

	return ""
}

// checkTool looks a tool up on PATH, or in the tools image of inImage
// when the tool runs there. With version it also runs the tool to read its
// version, and compares it with the required one, if any.
func (app *App) checkTool(
	ctx context.Context,
	name, required string,
	version bool,
	inImage *imageTools,
) toolCheck {
	check, known := versionChecks[name]
	executable := name

	if known {
		executable = check.executable
	}

	tool := toolCheck{Name: name, Required: required}
	tool.Path, _ = exec.LookPath(executable)

	// In container mode the tool is that of the tools image, which the
	// version check then runs. Installing it on the host would not help.
	if inImage != nil && process.ContainerTool(executable) {
		tool.Path, tool.Image = "", inImage.image

		switch {
		case inImage.found == nil:
			tool.Problem, tool.unchecked = inImage.problem, true

			return tool
		case !inImage.found[executable]:
			return tool
		}

		tool.Path = toolsImagePath
	}

	if tool.Path == "" {
		if tool.OffPath = offPath(name, runtime.GOOS, homebrewPrefixes); tool.OffPath != "" {
			tool.AddToPath = addToPath(tool.OffPath)
		} else {
			tool.Install = installHint(name, runtime.GOOS)
		}
	}

	if tool.Path == "" || !version || !known {
		return tool
	}

	output, err := process.Use(app.Runner).
		Output(ctx, process.New("", append([]string{executable}, check.args...)...), nil)

	if err != nil {
		tool.Problem = "version check failed: " + strings.TrimSpace(process.Stderr(err))
		return tool
	}

	tool.Version, _, _ = strings.Cut(strings.TrimSpace(string(output)), "\n")

	number := toolVersion(tool.Version)

	if check.minimum > 0 {
		major, _, _ := strings.Cut(number, ".")

		if found, _ := strconv.Atoi(major); found < check.minimum {
			tool.Problem = fmt.Sprintf("version %d or later is required", check.minimum)
		}
	}

	if required != "" && !project.VersionMatches(required, number) {
		tool.Problem = fmt.Sprintf("the project requires version %s", required)
	}

	return tool
}

// gcloudComponentsNote names the gcloud component that cloud-run shell
// needs when this computer lacks it. An installation of gcloud from
// packages lists no components, and gets no note.
func (app *App) gcloudComponentsNote(ctx context.Context) string {
	output, err := process.Use(app.Runner).Output(ctx, process.New(
		"", "gcloud", "components", "list", "--only-local-state", "--format=value(id)",
	), nil)
	installed := strings.Fields(string(output))

	if err != nil || len(installed) == 0 || slices.Contains(installed, "beta") {
		return ""
	}

	return "cloud-run shell needs: gcloud components install beta"
}

// problems counts what makes the checkout unusable: a broken configuration,
// a plugin that cannot run, and missing or outdated tools.
func (report doctorReport) problems() int {
	count := 0

	if report.ConfigError != "" {
		count++
	}

	if report.ToolsError != "" {
		count++
	}

	if report.PluginError != "" {
		count++
	}

	for _, problem := range report.PluginProblems {
		if problem.Error {
			count++
		}
	}

	for _, plugin := range report.RemotePlugins {
		if plugin.Problem != "" {
			count++
		}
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

	// Pulumi and the Node.js of its programs run on this computer, also in
	// container mode: the tools image has neither.
	if len(config.Deployments.Pulumi) != 0 {
		tools = append(tools, "pulumi", "node")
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

		// ssh runs on this computer, with the keys and SSH config of the
		// user, also in container mode.
		if db.Proxy != nil && db.Proxy.SSH != nil {
			tools = append(tools, "ssh")
		}
	}

	for _, ref := range config.Secrets {
		if ref.Google != nil {
			tools = append(tools, "gcloud")
		}

		if ref.AWS != nil {
			tools = append(tools, "aws")
		}
	}

	return tools
}

// tone tells how the tool stands: found, missing or with a problem. A
// missing optional tool is only a warning.
func (tool toolCheck) tone() ui.Tone {
	switch {
	case tool.Path != "" && tool.Problem == "":
		return ui.Good
	case tool.Optional:
		return ui.Warn
	default:
		return ui.Bad
	}
}

// writeText prints the report. In a terminal the project is a tree and
// the tools are a table; elsewhere every finding is a line of a label and a value, as scripts
// expect it.
func (report doctorReport) writeText(out io.Writer) error {
	general, extensions := &ui.Fields{}, &ui.Fields{}
	report.general(general)

	if !ui.Terminal(out) {
		for _, tool := range report.Tools {
			general.Toned(tool.tone(), tool.Name, tool.summary())
		}

		report.extensions(general)
		report.signIns(general)

		return ui.Write(out, general)
	}

	general.Tree = true
	report.signIns(general)
	blocks := []ui.Block{general}

	if len(report.Tools) > 0 {
		tools := &ui.Table{
			Border: true,
			Header: []string{"", "Tool", "Location", "Version", "Notes"},
		}
		wrong := 0

		for _, tool := range report.Tools {
			tone := tool.tone()
			tools.Row(
				tone.Mark(),
				tool.Name,
				tone.Render(tool.location()),
				tool.Version,
				tone.Render(tool.notes()),
			)

			if tone == ui.Bad {
				wrong++
			}
		}

		blocks = append(blocks, ui.Text(""), tools)

		if report.extensions(extensions); !extensions.Empty() {
			blocks = append(blocks, ui.Text(""), extensions)
		}

		blocks = append(blocks, ui.Text(""), toolsStatus(wrong))

		// The line to copy is outside the table, which would wrap it.
		if lines := report.pathLines(); len(lines) > 0 {
			blocks = append(blocks, ui.Text(""),
				ui.Text("Put the installed tools on PATH, such as in ~/.zshrc:"))

			for _, line := range lines {
				blocks = append(blocks, ui.Text("  "+line))
			}
		}
	} else if report.extensions(extensions); !extensions.Empty() {
		blocks = append(blocks, ui.Text(""), extensions)
	}

	return ui.Write(out, blocks...)
}

// pathLines returns the lines that put the tools that were found outside
// PATH on it, each once.
func (report doctorReport) pathLines() []string {
	var lines []string

	for _, tool := range report.Tools {
		if tool.AddToPath != "" && !slices.Contains(lines, tool.AddToPath) {
			lines = append(lines, tool.AddToPath)
		}
	}

	return lines
}

// toolsStatus sums the tools up: wrong of them are missing or not the
// version that the project requires.
func toolsStatus(wrong int) ui.Status {
	switch wrong {
	case 0:
		return ui.Status{Tone: ui.Good, Text: "Every tool that the project needs was found"}
	case 1:
		return ui.Status{Tone: ui.Bad, Text: "1 tool that the project needs is missing or wrong"}
	default:
		return ui.Status{
			Tone: ui.Bad,
			Text: fmt.Sprintf("%d tools that the project needs are missing or wrong", wrong),
		}
	}
}

// general adds what the report says about the project.
func (report doctorReport) general(text *ui.Fields) {
	text.Heading("Taito Go")
	text.Add("Platform", report.Platform)
	text.Add("Directory", report.Directory)

	if report.NativeConfig != "" {
		text.Add("Config", report.NativeConfig)
	} else {
		text.Add("Config", "no "+project.ConfigName+" found")
	}

	if report.BashConfig != "" && report.NativeConfig == "" {
		text.Toned(ui.Warn, "Bash version", report.BashConfig+
			" is the configuration of the Bash version of Taito CLI; convert it with '"+
			rootName+" config migrate'")
	}

	if report.Environment != "" {
		text.Add("Environment", report.Environment)
	}

	if report.ConfigError != "" {
		text.Toned(ui.Bad, "Config", report.ConfigError)
	}

	if report.IgnoreWarning != "" {
		text.Toned(ui.Warn, "Git", report.IgnoreWarning)
	}

	switch {
	case report.ToolsError != "":
		text.Toned(ui.Bad, "Tools", "container: "+report.ToolsError)
	case report.ToolsMode == "container":
		text.Add(
			"Tools",
			fmt.Sprintf("container (image %s, %s network)", report.ToolsImage, report.ToolsNetwork),
		)

		switch {
		case report.ToolsVariant != "":
			text.Add("Tools variant", report.ToolsVariant+": "+report.ToolsVariantReason)
		case report.ToolsImageSource != "":
			text.Add("Tools image from", report.ToolsImageSource)
		}
	case report.ToolsReason != "":
		text.Add("Tools", fmt.Sprintf("%s (%s)", report.ToolsMode, report.ToolsReason))
	default:
		text.Add("Tools", report.ToolsMode)
	}
}

// signIns adds what the report says about the sign-ins of the person.
func (report doctorReport) signIns(text *ui.Fields) {
	for _, check := range report.SignIns {
		if check.OK {
			text.Toned(ui.Good, "Sign-in", check.Name)
		} else {
			text.Toned(ui.Warn, "Sign-in", check.Name+": not in order; run '"+check.Fix+"'")
		}
	}
}

// extensions adds the plugins of the project.
func (report doctorReport) extensions(text *ui.Fields) {
	if report.PluginError != "" {
		text.Toned(ui.Bad, "Plugin", "error: "+report.PluginError)
	}

	for _, problem := range report.PluginProblems {
		text.Add("Plugin", problem.String())
	}

	for _, plugin := range report.RemotePlugins {
		text.Add("Remote plugin", plugin.summary())
	}
}

// location tells where the tool is.
func (tool toolCheck) location() string {
	switch {
	case tool.unchecked:
		return "in the tools image, not checked"
	case tool.Path == "" && tool.Image != "":
		return "not in the tools image"
	case tool.Path == "":
		return "not found on PATH"
	}

	return tool.Path
}

// requirement tells which version the project requires, when the version
// of the tool is not shown: a version check that ran under --strict and
// failed needs no hint.
func (tool toolCheck) requirement() string {
	switch {
	case tool.Version != "" || tool.Required == "":
		return ""
	case tool.Path == "" || tool.Problem != "":
		return "the project requires " + tool.Required
	default:
		return "the project requires " + tool.Required + "; --strict checks it"
	}
}

// notes tells the rest about the tool: how to install it, the version
// that the project requires, what is wrong with it, and that it is
// optional.
func (tool toolCheck) notes() string {
	var notes []string

	if tool.Install != "" {
		notes = append(notes, "install: "+tool.Install)
	}

	if tool.OffPath != "" {
		notes = append(notes, "installed in "+tool.OffPath)
	}

	if requirement := tool.requirement(); requirement != "" {
		notes = append(notes, requirement)
	}

	if tool.Problem != "" {
		notes = append(notes, tool.Problem)
	}

	if tool.Optional {
		notes = append(notes, "optional")
	}

	if tool.Note != "" {
		notes = append(notes, tool.Note)
	}

	return strings.Join(notes, "; ")
}

// summary tells everything about the tool on one line.
func (tool toolCheck) summary() string {
	value := tool.location()

	if tool.Install != "" {
		value += "; install: " + tool.Install
	}

	if tool.OffPath != "" {
		value += "; installed in " + tool.OffPath + ", add it: " + tool.AddToPath
	}

	if tool.Version != "" {
		value += " (" + tool.Version + ")"
	} else if requirement := tool.requirement(); requirement != "" {
		value += " (" + requirement + ")"
	}

	if tool.Problem != "" {
		value += ": " + tool.Problem
	}

	if tool.Optional {
		value += " (optional)"
	}

	if tool.Note != "" {
		value += "; " + tool.Note
	}

	return value
}
