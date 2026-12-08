package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The environment variables that select where the tools run.
const (
	// toolsModeVariable is "host", for the tools on PATH, or "container",
	// for the tools of the tools image.
	toolsModeVariable = "TAITO_TOOLS"
	// toolsImageVariable overrides tools.image of taito.yaml.
	toolsImageVariable = "TAITO_TOOLS_IMAGE"
	// toolsOptionsVariable holds extra options of docker run for the tool
	// containers, separated by spaces.
	toolsOptionsVariable = "TAITO_TOOLS_RUN_OPTIONS"
)

// selectTools makes the runner of app run the tools where TAITO_TOOLS
// says: on the host, or in containers of the tools image.
func (app *App) selectTools() error {
	switch mode := os.Getenv(toolsModeVariable); mode {
	case "", "host":
		return nil
	case "container":
	default:
		return fmt.Errorf("%s must be host or container, not %q", toolsModeVariable, mode)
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

	app.Runner = process.NewContainer(app.Runner, app.toolsImage, project, strings.Fields(os.Getenv(toolsOptionsVariable)))

	return nil
}

// toolsImage returns the tools image: TAITO_TOOLS_IMAGE, or tools.image of
// taito.yaml.
func (app *App) toolsImage() (string, error) {
	if image := os.Getenv(toolsImageVariable); image != "" {
		return image, nil
	}

	if config, err := app.resolve(); err == nil && config.Tools != nil && config.Tools.Image != "" {
		return config.Tools.Image, nil
	}

	return "", errors.New("container mode needs a tools image: set tools.image in taito.yaml or " + toolsImageVariable)
}
