package cli

import (
	"cmp"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// agentVariable tells Taito who runs it: 1 an AI agent, 0 a person, also
// in the terminal of an agent program.
const agentVariable = "TAITO_AGENT"

// agentVariables are set by the programs of AI agents in the shells that
// they run commands in, and agentPrefixes start the names of such
// variables.
var (
	agentVariables = []string{"CLAUDECODE", "AI_AGENT", "CURSOR_AGENT", "GEMINI_CLI"}
	agentPrefixes  = []string{"CODEX_"}
)

// environ is the environment of the process, which the tests replace.
var environ = os.Environ

// agentDetected tells whether an AI agent runs the command, from its
// environment, with the variable that tells so.
func agentDetected(environment []string) (bool, string) {
	values := map[string]string{}

	for _, entry := range environment {
		if name, value, found := strings.Cut(entry, "="); found {
			values[name] = value
		}
	}

	switch value := values[agentVariable]; {
	case value == "0" || value == "false" || value == "no":
		return false, ""
	case value != "":
		return true, agentVariable
	}

	for _, name := range agentVariables {
		if values[name] != "" {
			return true, name
		}
	}

	for name, value := range values {
		for _, prefix := range agentPrefixes {
			if strings.HasPrefix(name, prefix) && value != "" {
				return true, prefix + "*"
			}
		}
	}

	return false, ""
}

// agentExitStatus is the exit status of a command that the policy for AI
// agents refused: the one of sysexits for a lack of permission.
const agentExitStatus = 77

// agentRefusal is the error of a command that the policy for AI agents
// refused.
type agentRefusal struct {
	// kind is errorDenied or errorApproval.
	kind, message, hint string
}

func (err agentRefusal) Error() string { return err.message }
func (agentRefusal) ExitCode() int     { return agentExitStatus }

const (
	agentAskHint = "Show the person what it would run, with --plan, and ask them to run the command themselves."
	agentNoHint  = "Do not try another way to make the change. Tell the person, who can run the command themselves."
)

// agentPolicy returns the policy for AI agents of the project, or nil
// outside a project and for a taito.yaml that does not load, and the
// environment that the command runs for.
func (app *App) agentPolicy() (*project.Agents, string) {
	environment := app.env
	file, err := app.load()

	if err != nil {
		return nil, cmp.Or(environment, project.LocalEnvironment)
	}

	if environment == "" && file.IsZone() {
		return file.Agents(), project.ZoneEnvironment
	}

	// The command reports an environment that taito.yaml does not define.
	if _, err := file.Resolve(environment); err != nil {
		return file.Agents(), project.LocalEnvironment
	}

	return file.Agents(), cmp.Or(environment, project.LocalEnvironment)
}

// taskEffect is the effect of the task that args name: the one that it
// declares, or change, also for a task that the configuration lacks, which
// task run reports.
func (app *App) taskEffect(args []string) string {
	file, err := app.load()

	if err != nil || len(args) == 0 {
		return effectChange
	}

	config, err := file.Resolve(app.env)

	if err != nil {
		return effectChange
	}

	task, _, err := findTask(config, args[0])

	if err != nil {
		return effectChange
	}

	return cmp.Or(task.Effect, effectChange)
}

// checkAgent refuses cmd when an AI agent runs it and the policy of the
// project does not let agents run it.
func (app *App) checkAgent(cmd *cobra.Command, args []string) error {
	words := commandWords(cmd)

	// The ext commands are what the steps of plugins call.
	if words == "ext" || strings.HasPrefix(words, "ext ") {
		return nil
	}

	effect := cmp.Or(cmd.Annotations[annotationEffect], effectChange)

	if words == "task run" {
		effect = app.taskEffect(args)
	}

	return app.agentGate(words, effect, cmd.Flags().Changed("file"))
}

// agentGate refuses a command with effect, named by its words, when an AI
// agent runs it and the policy does not allow it. toFile tells that a
// command that reads secrets writes them to a file.
func (app *App) agentGate(words, effect string, toFile bool) error {
	if app.plan || effect == effectRead || effect == effectLocal {
		return nil
	}

	if agent, _ := agentDetected(environ()); !agent {
		return nil
	}

	policy, environment := app.agentPolicy()

	if effect == effectSecrets {
		if words != "secret read" || toFile || !policy.SecretsDenied() {
			return nil
		}

		return agentRefusal{
			kind:    errorDenied,
			message: "agents may not print secret values (agents.secrets in taito.yaml)",
			hint: "Write the value to a private file with --file, or let a task read it through secretRefs. " +
				"Never print the value.",
		}
	}

	verb := "change"

	if effect == effectDestructive {
		verb = "remove data or resources of"
	}

	switch decision, rule := policy.Decide(environment, effect == effectDestructive); decision {
	case project.AgentDenied:
		return agentRefusal{
			kind: errorDenied,
			message: fmt.Sprintf(
				"agents may not %s %s (%s in taito.yaml)", verb, environment, rule,
			),
			hint: agentNoHint,
		}
	case project.AgentApproval:
		reason := map[string]string{
			project.AgentRuleApprove:     "agents.approve in taito.yaml",
			project.AgentRuleDestructive: "the command removes data or resources",
			project.AgentRuleDefault:     "agents.allow in taito.yaml does not name it",
		}[rule]

		return agentRefusal{
			kind: errorApproval,
			message: fmt.Sprintf(
				"a person must approve when an agent wants to %s %s (%s)",
				verb,
				environment,
				reason,
			),
			hint: agentAskHint,
		}
	case project.AgentAllowed:
	}

	return nil
}

// agentSummary tells what the policy lets an AI agent do in the
// environment of config, for config explain.
func agentSummary(config project.Effective) string {
	environment := cmp.Or(config.Environment, project.ZoneEnvironment)
	summary := ""

	switch decision, rule := config.Agents.Decide(environment, false); {
	case decision == project.AgentDenied:
		summary = "an AI agent may not change " + environment + " (agents.deny)"
	case decision == project.AgentApproval && rule == project.AgentRuleApprove:
		summary = "a person approves each change of " + environment + " by an AI agent (agents.approve)"
	case decision == project.AgentApproval:
		summary = "a person approves each change of " + environment +
			" by an AI agent (agents.allow does not name it)"
	case environment == project.LocalEnvironment:
		summary = "an AI agent may change " + environment
	default:
		summary = "an AI agent may change " + environment +
			" (agents.allow); a person approves what removes data or resources"
	}

	if config.Agents.SecretsDenied() {
		return summary + "; it may not print secret values"
	}

	return summary + "; it may print secret values (agents.secrets)"
}
