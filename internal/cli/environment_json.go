package cli

import (
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// workflowJSONHelp describes the JSON form of the workflows that only read.
const workflowJSONHelp = "With --output json it prints one object with a 'steps' list: each step names its 'terraform' module,\n" +
	"'pulumi' program or 'helm' release and holds the 'result' of 'terraform output -json', 'pulumi stack\n" +
	"output --json' or 'helm status --output json'. The values of sensitive Terraform outputs and the\n" +
	"secret outputs of Pulumi are left out, and of a Helm release only the name, namespace, version and\n" +
	"info are kept. The workflow may then have only Terraform output, Pulumi output and Helm\n" +
	"status steps."

type workflowResults struct {
	SchemaVersion int              `json:"schemaVersion"`
	ConfigPath    string           `json:"configPath"`
	Environment   string           `json:"environment,omitempty"`
	Workflow      string           `json:"workflow"`
	Steps         []workflowResult `json:"steps"`
}

type workflowResult struct {
	Terraform string          `json:"terraform,omitempty"`
	Pulumi    string          `json:"pulumi,omitempty"`
	Helm      string          `json:"helm,omitempty"`
	Action    string          `json:"action"`
	Result    json.RawMessage `json:"result"`
}

// writeWorkflowResults runs the steps of a workflow that only reads, each
// with the JSON output of its tool, and prints the results as one document.
func (app *App) writeWorkflowResults(
	cmd *cobra.Command,
	config project.Effective,
	name string,
	plan ops.WorkflowPlan,
) error {
	type query struct {
		// before are the commands that prepare the query, such as the
		// terraform init that selects the backend of the environment.
		before  []process.Command
		command process.Command
		clean   func([]byte) (json.RawMessage, error)
	}

	queries := make([]query, len(plan.Steps))

	// Check every step before any of them runs.
	for index, step := range plan.Steps {
		switch {
		case step.Terraform != "" && step.Action == "output" && len(step.Commands) >= 1:
			last := len(step.Commands) - 1
			queries[index] = query{
				step.Commands[:last], step.Commands[last].With("-json"), terraformOutputs,
			}
		case step.Pulumi != "" && step.Action == "output" && len(step.Commands) == 1:
			queries[index] = query{nil, step.Commands[0].With("--json"), pulumiOutputs}
		case step.Helm != "" && step.Action == "status" && len(step.Commands) == 1:
			queries[index] = query{nil, step.Commands[0].With("--output", "json"), helmStatus}
		default:
			return usageErrorf(
				cmd,
				"workflow %q step %d has no JSON output: --output json needs Terraform output, Pulumi output and Helm status steps",
				name,
				index+1,
			)
		}
	}

	results := workflowResults{
		SchemaVersion: 1,
		ConfigPath:    config.Path,
		Environment:   config.Environment,
		Workflow:      name,
	}

	for index, step := range plan.Steps {
		// What prepares the query prints to stderr: stdout is one document.
		for _, before := range queries[index].before {
			if err := app.Runner.Run(
				cmd.Context(), before, process.IO{Stdout: app.Stderr, Stderr: app.Stderr},
			); err != nil {
				return err
			}
		}

		output, err := app.Runner.Output(cmd.Context(), queries[index].command, app.Stderr)

		if err != nil {
			return err
		}

		result, err := queries[index].clean(output)

		if err != nil {
			return fmt.Errorf("workflow %q step %d: %w", name, index+1, err)
		}

		results.Steps = append(results.Steps, workflowResult{
			Terraform: step.Terraform, Helm: step.Helm, Pulumi: step.Pulumi,
			Action: step.Action, Result: result,
		})
	}

	return app.write(results, func(io.Writer) error { return nil })
}

// pulumiSecret is what "pulumi stack output" prints for a secret value.
const pulumiSecret = `"[secret]"`

// pulumiOutputs returns the outputs of "pulumi stack output --json"
// without the secret ones, whose values Pulumi replaces.
func pulumiOutputs(data []byte) (json.RawMessage, error) {
	var outputs map[string]json.RawMessage

	if err := json.Unmarshal(data, &outputs); err != nil {
		return nil, fmt.Errorf("decode Pulumi outputs: %w", err)
	}

	for name, value := range outputs {
		if string(value) == pulumiSecret {
			delete(outputs, name)
		}
	}

	return json.Marshal(outputs)
}

// terraformOutputs returns the outputs of "terraform output -json" without
// the values of the sensitive ones, which the text form hides too.
func terraformOutputs(data []byte) (json.RawMessage, error) {
	var outputs map[string]map[string]json.RawMessage

	if err := json.Unmarshal(data, &outputs); err != nil {
		return nil, fmt.Errorf("decode Terraform outputs: %w", err)
	}

	for _, output := range outputs {
		if string(output["sensitive"]) == "true" {
			delete(output, "value")
		}
	}

	return json.Marshal(outputs)
}

// helmStatus returns the fields of "helm status --output json" that its
// text form shows. The values, manifest, hooks and notes of the release
// are left out: they can hold secrets.
func helmStatus(data []byte) (json.RawMessage, error) {
	var release map[string]json.RawMessage

	if err := json.Unmarshal(data, &release); err != nil {
		return nil, fmt.Errorf("decode Helm release status: %w", err)
	}

	status := map[string]json.RawMessage{}

	for _, field := range []string{"name", "namespace", "version"} {
		if value, found := release[field]; found {
			status[field] = value
		}
	}

	// Of info only the fields that say how the release is: its notes and
	// descriptions are free text of the chart, which can hold a password.
	var info map[string]json.RawMessage

	if raw, found := release["info"]; found && json.Unmarshal(raw, &info) == nil {
		kept := map[string]json.RawMessage{}

		for _, field := range []string{"first_deployed", "last_deployed", "deleted", "status"} {
			if value, found := info[field]; found {
				kept[field] = value
			}
		}

		if encoded, err := json.Marshal(kept); err == nil {
			status["info"] = encoded
		}
	}

	return json.Marshal(status)
}
