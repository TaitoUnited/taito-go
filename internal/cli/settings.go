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

	"go.yaml.in/yaml/v3"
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
