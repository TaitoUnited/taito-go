package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// The environment variables that select where the tools run.
const (
	// toolsModeVariable is "host", for the tools on PATH, or "container",
	// for the tools of the tools image. It overrides tools.mode of the
	// user settings.
	toolsModeVariable = "TAITO_TOOLS"
	// toolsImageVariable overrides tools.image of taito.yaml.
	toolsImageVariable = "TAITO_TOOLS_IMAGE"
	// toolsNetworkVariable is the Docker network of the tool containers:
	// "host", another network, or "auto" (the default), which uses the
	// host network where a container reaches the host through it.
	toolsNetworkVariable = "TAITO_TOOLS_NETWORK"
	// toolsOptionsVariable holds extra options of docker run for the tool
	// containers, separated by spaces.
	toolsOptionsVariable = "TAITO_TOOLS_RUN_OPTIONS"
)

// lookPath finds a program on PATH; tests replace it.
var lookPath = exec.LookPath

// bridgeNetwork is the default network of Docker.
const bridgeNetwork = "bridge"

// The modes of the tools.
const (
	toolsOnHost      = "host"
	toolsInContainer = "container"
)

func validToolsMode(mode string) error {
	switch mode {
	case "", toolsOnHost, toolsInContainer:
		return nil
	default:
		return fmt.Errorf("must be %s or %s, not %q", toolsOnHost, toolsInContainer, mode)
	}
}

// toolsMode returns where the developer chose to run the tools:
// TAITO_TOOLS, or tools.mode of the user settings. It is "" when they
// chose nothing.
func (app *App) toolsMode() (string, error) {
	mode := os.Getenv(toolsModeVariable)

	if err := validToolsMode(mode); err != nil {
		return "", fmt.Errorf("%s %w", toolsModeVariable, err)
	}

	return cmp.Or(mode, app.settings.Tools.Mode), nil
}

// selectTools makes the runner of app run the tools where toolsMode says:
// on the host, or in containers of the tools image. When the developer
// chose neither, the tools run in the tools image if one is set, and on the
// host if none is.
func (app *App) selectTools() error {
	var err error

	if app.settings, err = loadUserSettings(); err != nil {
		return err
	}

	mode, err := app.toolsMode()

	if err != nil || mode == toolsOnHost {
		return err
	}

	// The configuration is read when the first tool runs: commands that
	// run no tool work without a project and without an image.
	project := func() string {
		config, err := app.resolve()

		if err != nil {
			return ""
		}

		return config.Directory
	}

	// The network is found with the runner that runs docker itself.
	docker := app.Runner
	network := sync.OnceValue(func() string { return app.toolsNetwork(docker) })

	// The image is chosen once for a command: with {variant}, choosing it
	// reads every environment of the project.
	image := sync.OnceValues(app.toolsImage)
	container := process.NewContainer(
		app.Runner,
		image,
		project,
		network,
		strings.Fields(os.Getenv(toolsOptionsVariable)),
	)

	// The image is checked, and pulled when missing, once for a command,
	// before its first tool.
	var (
		prepared  sync.Once
		imageFail error
	)

	container.Prepare = func(ctx context.Context, image string) error {
		prepared.Do(func() { imageFail = app.ensureToolsImage(ctx, docker, image) })

		return imageFail
	}

	// Whether an image is set is found when the first tool runs, as the
	// configuration is read only then.
	if mode == "" {
		container.Enabled = sync.OnceValue(func() bool {
			image, err := app.toolsImage()

			if err != nil {
				return false
			}

			if _, err := lookPath("docker"); err != nil {
				writeNote(
					app.Stderr,
					ui.Warn,
					"Docker is not installed, so the tools run from PATH and not in the tools image %s.\n"+
						"Set %s=%s to silence this note.",
					image,
					toolsModeVariable,
					toolsOnHost,
				)

				return false
			}

			return true
		})
	}

	app.Runner = container

	return nil
}

// ensureToolsImage makes sure that Docker has image: when it does not, it
// says so and pulls it, with the output of docker pull on stderr.
func (app *App) ensureToolsImage(ctx context.Context, docker process.Runner, image string) error {
	present, err := toolsImagePresent(ctx, docker, image)

	if err != nil || present {
		return err
	}

	writeNote(
		app.Stderr,
		ui.Muted,
		"Pulling the tools image %s, which is not on this computer.",
		image,
	)

	// The output shows, and its last line is the reason of a failure.
	var output strings.Builder

	pull := process.New("", "docker", "pull", image)
	pull.Label = "tools image pull"
	err = docker.Run(
		ctx,
		pull,
		process.IO{Stdout: app.Stderr, Stderr: io.MultiWriter(app.Stderr, &output)},
	)

	if err == nil || process.IsInterrupted(ctx, err) {
		return err
	}

	reason := err.Error()

	if lines := strings.Split(strings.TrimSpace(output.String()), "\n"); lines[len(lines)-1] != "" {
		reason = strings.TrimSpace(lines[len(lines)-1])
	}

	return missingImageError(image, reason)
}

// missingImageError tells that the tools image cannot be used, and what to
// do instead.
func missingImageError(image, reason string) error {
	return fmt.Errorf(
		"tools image %q is not available: %s; set %s or tools.image to another image, or %s=%s to use the tools on PATH",
		image,
		reason,
		toolsImageVariable,
		toolsModeVariable,
		toolsOnHost,
	)
}

// toolsImagePresent reports whether Docker has image, without pulling it.
func toolsImagePresent(ctx context.Context, docker process.Runner, image string) (bool, error) {
	inspect := process.New("", "docker", "image", "inspect", "--format", "{{.Id}}", image)
	inspect.Label = "tools image check"

	_, err := docker.Output(ctx, inspect, nil)

	switch {
	case err == nil:
		return true, nil
	case process.StderrContains(err, "No such image", "No such object"):
		return false, nil
	default:
		return false, fmt.Errorf("check the tools image %q: %w", image, err)
	}
}

// toolsNetwork returns the Docker network of the tool containers:
// TAITO_TOOLS_NETWORK, or the host network where it reaches the host.
func (app *App) toolsNetwork(docker process.Runner) string {
	if network := cmp.Or(
		os.Getenv(toolsNetworkVariable),
		app.settings.Tools.Network,
	); network != "" &&
		network != "auto" {
		return network
	}

	image, err := app.toolsImage()

	if err != nil {
		return bridgeNetwork
	}

	cache := newNetworkCache()

	if network := cache.read(); network != "" {
		return network
	}

	network := bridgeNetwork
	reaches, checked := hostNetworkReachesHost(docker, image)

	// Without an answer, such as without the image, the next command asks
	// again.
	if !checked {
		return network
	}

	if reaches {
		network = process.HostNetwork
	} else {
		writeNote(
			app.Stderr,
			ui.Warn,
			"tool containers cannot use the network of this computer, so they reach its local ports as %s.\n"+
				"A cluster or a server that accepts only the name localhost stays out of reach. With Docker Desktop, enable host\n"+
				"networking in Settings > Resources > Network. Set %s=%s to silence this note.",
			process.HostAlias,
			toolsNetworkVariable,
			bridgeNetwork,
		)
	}

	cache.write(network)

	return network
}

// hostNetworkReachesHost reports whether a container of image on the host
// network reaches a port on the loopback address of this computer. It does
// on Linux; in a Docker virtual machine it depends on the product and its
// settings. checked is false when the check could not run, such as when
// Docker has no such image: the check never pulls one, which could take
// longer than its timeout.
func hostNetworkReachesHost(docker process.Runner, image string) (reaches, checked bool) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")

	if err != nil {
		return false, false
	}

	defer listener.Close()

	reached := make(chan struct{})

	go func() {
		if connection, err := listener.Accept(); err == nil {
			_ = connection.Close()

			close(reached)
		}
	}()

	_, port, _ := net.SplitHostPort(listener.Addr().String())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)

	defer cancel()

	probe := process.New(
		"",
		"docker",
		"run",
		"--rm",
		"--network",
		process.HostNetwork,
		"--pull=never",
		"--entrypoint",
		"bash",
		image,
		"-c",
		"exec 3<>/dev/tcp/127.0.0.1/"+port,
	)
	probe.Label = "tools network check"

	_, err = docker.Output(ctx, probe, io.Discard)

	var exited interface{ ExitCode() int }

	// Docker exits with 125 or more when it could not run the command.
	if err != nil && (!errors.As(err, &exited) || exited.ExitCode() >= 125) {
		return false, false
	}

	select {
	case <-reached:
		return true, true
	case <-time.After(200 * time.Millisecond):
		return false, true
	}
}

// networkCache remembers the network that toolsNetwork found for a Docker
// endpoint, so that the check does not run for every command.
type networkCache struct {
	path, key string
}

type cachedNetwork struct {
	Network string    `json:"network"`
	Checked time.Time `json:"checked"`
}

func newNetworkCache() networkCache {
	directory, err := os.UserCacheDir()

	if err != nil {
		return networkCache{}
	}

	// The Docker endpoint is that of DOCKER_HOST or of the context, which
	// the Docker configuration names.
	key := os.Getenv("DOCKER_HOST") + "|" + os.Getenv("DOCKER_CONTEXT")
	config := os.Getenv("DOCKER_CONFIG")

	if config == "" {
		if home, err := os.UserHomeDir(); err == nil {
			config = filepath.Join(home, ".docker")
		}
	}

	if info, err := os.Stat(filepath.Join(config, "config.json")); err == nil {
		key += "|" + info.ModTime().UTC().Format(time.RFC3339Nano)
	}

	return networkCache{path: filepath.Join(directory, "taito", "tools-network.json"), key: key}
}

func (cache networkCache) entries() map[string]cachedNetwork {
	entries := map[string]cachedNetwork{}

	if data, err := os.ReadFile(cache.path); err == nil {
		_ = json.Unmarshal(data, &entries)
	}

	return entries
}

// read returns the cached network, or "". A host network is trusted for a
// week; another answer for an hour, because a setting of Docker changes it.
func (cache networkCache) read() string {
	if cache.path == "" {
		return ""
	}

	entry, found := cache.entries()[cache.key]
	age := 7 * 24 * time.Hour

	if entry.Network != process.HostNetwork {
		age = time.Hour
	}

	if !found || time.Since(entry.Checked) > age {
		return ""
	}

	return entry.Network
}

func (cache networkCache) write(network string) {
	if cache.path == "" {
		return
	}

	// Keep the answers for other Docker endpoints that are still fresh.
	entries := cache.entries()

	for key, entry := range entries {
		if time.Since(entry.Checked) > 7*24*time.Hour {
			delete(entries, key)
		}
	}

	entries[cache.key] = cachedNetwork{Network: network, Checked: time.Now().UTC()}
	data, err := json.Marshal(entries)

	if err != nil || os.MkdirAll(filepath.Dir(cache.path), 0o755) != nil {
		return
	}

	_ = os.WriteFile(cache.path, data, 0o644)
}

// defaultToolsRepository is the repository of the tools image of a
// project that sets none, which taito uses with the tag VARIANT-VERSION of
// this release (see defaultToolsImage). The tools-image workflow publishes
// the tags of each release there.
const defaultToolsRepository = "ghcr.io/taitounited/taito-tools"

// variantPlaceholder in a tools image stands for the variant that the
// project needs.
const variantPlaceholder = "{variant}"

// releaseVersionPattern matches the versions that the release workflows
// publish an image for: MAJOR.MINOR.PATCH with an optional pre-release
// part, such as 1.0.0 or 1.0.0-preview.1. A development build
// ("development") and the 0.0.0-… versions of packaging tests have no
// image.
var releaseVersionPattern = regexp.MustCompile(`^[1-9][0-9]*\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

// defaultToolsImage returns the tools image of a project that sets none:
// the image of this release, with a placeholder for the variant, or "" for
// a build that is not a release, so that it never pulls a tag that does not
// exist.
func defaultToolsImage() string {
	if defaultToolsRepository == "" || !releaseVersionPattern.MatchString(runtimeVersion) {
		return ""
	}

	return defaultToolsRepository + ":" + variantPlaceholder + "-" + runtimeVersion
}

// toolsImageChoice is the tools image of a command and why it is that one.
type toolsImageChoice struct {
	// Image is the image reference.
	Image string `json:"image"`
	// Source is the setting that the image comes from.
	Source string `json:"source"`
	// Variant is the variant of the taito-tools image that replaced
	// {variant}, and Reason why it is that one. Both are empty for an
	// image without {variant}.
	Variant string `json:"variant,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// String describes the choice, such as "taito-tools:gcp (variant gcp: the
// project uses Google Cloud in cloudRun)".
func (choice toolsImageChoice) String() string {
	if choice.Variant == "" {
		return fmt.Sprintf("%s (%s)", choice.Image, choice.Source)
	}

	return fmt.Sprintf("%s (variant %s: %s)", choice.Image, choice.Variant, choice.Reason)
}

// toolsImage returns the tools image: TAITO_TOOLS_IMAGE, tools.image of
// taito.yaml, tools.image of the user settings, or the default one, with
// {variant} replaced by the variant that the project needs.
func (app *App) toolsImage() (string, error) {
	choice, err := app.chooseToolsImage()

	return choice.Image, err
}

// chooseToolsImage returns the tools image and why it is that one.
func (app *App) chooseToolsImage() (toolsImageChoice, error) {
	config, configErr := app.resolve()
	var choice toolsImageChoice

	switch {
	case os.Getenv(toolsImageVariable) != "":
		choice = toolsImageChoice{Image: os.Getenv(toolsImageVariable), Source: toolsImageVariable}
	case configErr == nil && config.Tools != nil && config.Tools.Image != "":
		choice = toolsImageChoice{
			Image:  config.Tools.Image,
			Source: "tools.image of " + project.ConfigName,
		}
	case app.settings.Tools.Image != "":
		choice = toolsImageChoice{
			Image:  app.settings.Tools.Image,
			Source: "tools.image of the user settings",
		}
	case defaultToolsImage() != "":
		choice = toolsImageChoice{Image: defaultToolsImage(), Source: "the image of this release"}
	default:
		return choice, fmt.Errorf(
			"container mode needs a tools image: set tools.image in taito.yaml or %s; "+
				"this build (version %s) is not a release and has no image of its own",
			toolsImageVariable,
			runtimeVersion,
		)
	}

	// taito.yaml is validated when it is read; the variable and the user
	// settings are checked here, before docker gets the image.
	if !project.ValidImageReference(choice.Image) {
		return choice, fmt.Errorf(
			"%s %q is not an image reference: it cannot start with - or contain whitespace",
			choice.Source,
			choice.Image,
		)
	}

	if !strings.Contains(choice.Image, variantPlaceholder) {
		return choice, nil
	}

	choice.Variant, choice.Reason = app.toolsVariant(config, configErr)
	choice.Image = strings.ReplaceAll(choice.Image, variantPlaceholder, choice.Variant)

	return choice, nil
}

// toolsVariant returns the variant of the taito-tools image for config,
// and why: tools.variant, or the variant that has the CLIs of the clouds
// that the project uses in any of its environments. The variant is the
// same for every environment, so that switching between them does not pull
// another image.
func (app *App) toolsVariant(config project.Effective, configErr error) (variant, reason string) {
	if configErr != nil {
		return project.ToolsBase, "no project configuration"
	}

	if config.Tools != nil && config.Tools.Variant != "" {
		return config.Tools.Variant, "tools.variant of " + project.ConfigName
	}

	file, err := app.load()

	if err != nil {
		return project.ToolsBase, "no project configuration"
	}

	uses := file.Clouds()

	return project.ToolsVariant(uses), cloudsReason(uses)
}

// cloudsReason tells which clouds uses are, and which settings show them.
func cloudsReason(uses []project.CloudUse) string {
	if len(uses) == 0 {
		return "the project uses no cloud CLI"
	}

	parts := make([]string, len(uses))

	for index, use := range uses {
		parts[index] = fmt.Sprintf(
			"%s in %s",
			project.CloudNames[use.Cloud],
			strings.Join(use.Settings, ", "),
		)
	}

	return "the project uses " + strings.Join(parts, "; ")
}
