package cli

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// userSettings are the settings of a developer, as opposed to those of a
// project in taito.yaml. They are read from settingsPath.
type userSettings struct {
	Tools toolsSettings `yaml:"tools"`
}

// toolsSettings tell where the tools run on this computer. An environment
// variable overrides each of them.
type toolsSettings struct {
	// Mode is "container" or "host"; TAITO_TOOLS overrides it.
	Mode string `yaml:"mode"`
	// Image is the tools image of projects that set no tools.image. As
	// there, {variant} stands for the variant that the project needs.
	Image string `yaml:"image"`
	// Network is the Docker network of the tool containers;
	// TAITO_TOOLS_NETWORK overrides it.
	Network string `yaml:"network"`
}

// settingsPath returns the user settings file: .taito/settings.yaml in
// TAITO_HOME, or in the home directory.
func settingsPath() string {
	home := cmp.Or(os.Getenv("TAITO_HOME"), os.Getenv("HOME"))

	if home == "" {
		home, _ = os.UserHomeDir()
	}

	if home == "" {
		return ""
	}

	return filepath.Join(home, ".taito", "settings.yaml")
}

// userDefaultsVariable names the user defaults file to read instead of
// ~/.taito/defaults.yaml, also in CI/CD, or is none to read none.
const userDefaultsVariable = "TAITO_USER_DEFAULTS"

// continuousIntegration reports whether Taito runs in CI/CD: taito_mode=ci, as the pipelines
// of Taito CLI (Bash) set, or CI=true, which most CI services set.
func continuousIntegration() bool {
	switch strings.ToLower(os.Getenv("CI")) {
	case "true", "1", "yes":
		return true
	}

	return os.Getenv("taito_mode") == "ci"
}

// developerFiles returns the options that select the developer's own
// files for taito.yaml: the user defaults, by default ~/.taito/defaults.yaml
// and in CI/CD none unless TAITO_USER_DEFAULTS names one, and the
// taito.user.yaml overrides of local, never in CI/CD.
func developerFiles(options project.LoadOptions) project.LoadOptions {
	ci := continuousIntegration()
	options.UserOverrides = !ci

	switch value := os.Getenv(userDefaultsVariable); {
	case value == "none":
	case value != "":
		options.UserDefaults, options.RequireUserDefaults = value, true
	case !ci && settingsPath() != "":
		options.UserDefaults = filepath.Join(filepath.Dir(settingsPath()), project.UserDefaultsName)
	}

	return options
}

// loadUserSettings reads the user settings. A missing file is no settings.
func loadUserSettings() (userSettings, error) {
	var settings userSettings

	path := settingsPath()

	if path == "" {
		return settings, nil
	}

	data, err := os.ReadFile(path)

	if errors.Is(err, fs.ErrNotExist) {
		return settings, nil
	}

	if err != nil {
		return settings, fmt.Errorf("read the user settings: %w", err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode(&settings); err != nil && !errors.Is(err, io.EOF) {
		return settings, fmt.Errorf("%s: %w", path, err)
	}

	if err := validToolsMode(settings.Tools.Mode); err != nil {
		return settings, fmt.Errorf("%s: tools.mode %w", path, err)
	}

	return settings, nil
}
