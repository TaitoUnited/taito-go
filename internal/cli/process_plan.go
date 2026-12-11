package cli

import (
	"fmt"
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
	ToolsImage string `json:"toolsImage,omitempty"`
	// InheritedVariables names the variables that the steps get without
	// the plan printing their values, such as the settings of taito.yaml
	// that Docker Compose gets for a project with a legacy section.
	InheritedVariables []string `json:"inheritedVariables,omitempty"`
	// Proxy tells whether a database command starts the proxy of its
	// database around the steps, which do not show it.
	Proxy string            `json:"proxy,omitempty"`
	Steps []process.Command `json:"steps"`
}

func newProcessPlan(config project.Effective, image string, steps []process.Command) processPlan {
	return processPlan{
		SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment, ToolsImage: image,
		InheritedVariables: inheritedVariables(steps), Steps: steps,
	}
}

// inheritedVariables returns the sorted names of the Inherited entries of
// steps.
func inheritedVariables(steps []process.Command) []string {
	var names []string

	for _, step := range steps {
		for _, entry := range step.Inherited {
			name, _, _ := strings.Cut(entry, "=")
			names = append(names, name)
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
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

// writeProcessPlan prints the configuration, the environment, the tools
// image, if the tools of the steps run in one, and the proxy of a database
// command as comments, followed by one shell-quoted line per step.
func writeProcessPlan(out io.Writer, plan processPlan) error {
	header := newReport(out)
	header.line("# Configuration", plan.ConfigPath)
	header.line("# Environment", plan.Environment)

	if plan.ToolsImage != "" {
		header.line("# Tools image", plan.ToolsImage)
	}

	// The values may hold a password: the plan counts them, and the JSON
	// plan names them.
	if names := plan.InheritedVariables; len(names) > 0 {
		header.line("# Variables", fmt.Sprintf("%d more from %s, values not shown (names with --output json)", len(names), project.ConfigName))
	}

	if plan.Proxy != "" {
		header.line("# Proxy", plan.Proxy)
	}

	if err := header.flush(); err != nil {
		return err
	}

	for _, step := range plan.Steps {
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

	return ui.Write(out, ui.Text(line))
}
