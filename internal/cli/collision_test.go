package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/bridge"
)

// legacyCommand matches Bash plugin command files such as "secret-show-50".
var legacyCommand = regexp.MustCompile(`^([a-z0-9]+(?:-[a-z0-9]+)*)-[0-9]{2}$`)

// TestNativeCommandsDoNotShadowBashCommands guards the shared namespace: a
// native command takes over every Bash command below its path.
func TestNativeCommandsDoNotShadowBashCommands(t *testing.T) {
	plugins, err := filepath.Glob(filepath.Join("..", "..", "legacy", "plugins", "*", "*"))

	if err != nil || len(plugins) == 0 {
		t.Fatalf("find Bash plugin commands: %v", err)
	}

	// Handlers that moved to Go keep their command names.
	for _, handler := range bridge.NativeHandlers() {
		plugins = append(plugins, filepath.Join("..", "..", "legacy", "plugins", handler))
	}

	legacy := map[string]string{}

	for _, path := range plugins {
		if info, err := os.Stat(
			path,
		); err == nil && info.IsDir() ||
			filepath.Base(filepath.Dir(path)) == "hooks" {
			continue
		}

		if match := legacyCommand.FindStringSubmatch(filepath.Base(path)); match != nil {
			legacy[strings.ReplaceAll(match[1], "-", " ")] = path
		}
	}

	if legacy["secret show"] == "" || legacy["db proxy"] == "" {
		t.Fatalf("Bash command discovery found only %d commands", len(legacy))
	}

	root := newRoot(&App{})

	for name, path := range legacy {
		switch name {
		case "random string", "random words", "random uuid", "readme", "version":
			// These native commands retain the same public syntax.
			continue
		}

		// A zone that runs its zone plugins takes the 1.x commands; see
		// legacyZone and TestZoneCommandsOfA1xZoneGoToTheRuntime.
		if strings.HasPrefix(name, "zone ") {
			continue
		}

		// The native secret export needs --dir; without an option the
		// command goes to the runtime in a project that it runs: see
		// legacySecretExport.
		if name == "secret export" {
			continue
		}

		if isNative(root, strings.Fields(name)) {
			t.Errorf("native command shadows Bash command %q (%s)", name, path)
		}
	}
}
