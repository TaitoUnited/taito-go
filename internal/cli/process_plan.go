package cli

import (
	"io"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

type processPlan struct {
	SchemaVersion int    `json:"schemaVersion"`
	ConfigPath    string `json:"configPath"`
	Environment   string `json:"environment,omitempty"`
	// ToolsImage is the image that the tools among the steps run in; it
	// is empty when they run from PATH.
	ToolsImage string            `json:"toolsImage,omitempty"`
	Steps      []process.Command `json:"steps"`
}

func newProcessPlan(config project.Effective, image string, steps []process.Command) processPlan {
	return processPlan{SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment, ToolsImage: image, Steps: steps}
}

// planToolsImage returns the tools image that steps run in: "" when none
// of them is a tool of the image, or the tools run from PATH.
func (app *App) planToolsImage(steps []process.Command) string {
	container, ok := app.Runner.(process.Container)
	tool := func(step process.Command) bool {
		return len(step.Arguments) > 0 && process.ContainerTool(step.Arguments[0])
	}

	if !ok || !slices.ContainsFunc(steps, tool) || !container.Active() {
		return ""
	}

	image, _ := container.Image()

	return image
}

// writeProcessPlan prints the configuration, the environment and the tools
// image, if the tools of the steps run in one, as comments
// followed by one shell-quoted line per step.
func writeProcessPlan(out io.Writer, config project.Effective, image string, steps []process.Command) error {
	header := newReport(out)
	header.line("# Configuration", config.Path)
	header.line("# Environment", environmentLabel(config.Environment))

	if image != "" {
		header.line("# Tools image", image)
	}

	if err := header.flush(); err != nil {
		return err
	}

	for _, step := range steps {
		if err := writePlanStep(out, step); err != nil {
			return err
		}
	}

	return nil
}

// writePlanStep prints step as a shell-quoted line. In a terminal the
// change of directory before the command is dimmed, so that the command
// stands out.
func writePlanStep(out io.Writer, step process.Command) error {
	line := step.String()
	prefix := "cd " + process.Quote(step.Directory) + " && "

	if command, found := strings.CutPrefix(line, prefix); found && step.Directory != "" {
		line = ui.Muted.Render(prefix) + command
	}

	_, err := io.WriteString(ui.Writer(out), line+"\n")

	return err
}
