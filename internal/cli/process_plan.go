package cli

import (
	"io"

	"github.com/TaitoUnited/taito-cli/internal/process"
	"github.com/TaitoUnited/taito-cli/internal/project"
)

type processPlan struct {
	SchemaVersion int               `json:"schemaVersion"`
	ConfigPath    string            `json:"configPath"`
	Environment   string            `json:"environment,omitempty"`
	Steps         []process.Command `json:"steps"`
}

func newProcessPlan(config project.Effective, steps []process.Command) processPlan {
	return processPlan{SchemaVersion: 1, ConfigPath: config.Path, Environment: config.Environment, Steps: steps}
}

// writeProcessPlan prints the configuration and environment as comments
// followed by one shell-quoted line per step.
func writeProcessPlan(out io.Writer, config project.Effective, steps []process.Command) error {
	header := newReport(out)
	header.line("# Configuration", config.Path)
	header.line("# Environment", environmentLabel(config.Environment))

	if err := header.flush(); err != nil {
		return err
	}

	for _, step := range steps {
		if _, err := io.WriteString(out, step.String()+"\n"); err != nil {
			return err
		}
	}

	return nil
}
