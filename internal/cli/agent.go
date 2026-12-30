package cli

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	// personVariables have such a prefix and are settings that a person
	// has in their own shell.
	personVariables = []string{"CODEX_HOME", "CODEX_API_KEY"}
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
			if strings.HasPrefix(name, prefix) && value != "" &&
				!slices.Contains(personVariables, name) {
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
// outside a project and for a taito.yaml that does not load, the
// environment that the command runs for, and the directory of the project,
// or the working directory outside one.
func (app *App) agentPolicy() (*project.Agents, string, string, *project.Effective) {
	environment := cmp.Or(app.env, project.LocalEnvironment)
	file, err := app.load()

	if err != nil {
		directory, _ := app.workDir()

		return nil, environment, directory, nil
	}

	root := filepath.Dir(file.Path)

	// The command reports an environment that taito.yaml does not define,
	// and a configuration that does not resolve.
	config, err := file.Resolve(app.env)

	if err != nil {
		return file.Agents(), project.LocalEnvironment, root, nil
	}

	if app.env == "" && file.IsZone() {
		environment = project.ZoneEnvironment
	}

	// The policy is that of the configuration that the command runs with,
	// with its variables in place.
	return config.Agents, environment, root, &config
}

// The decisions of the policy on a command.
const (
	agentAllow = "allow"
	agentAsk   = "ask"
	agentDeny  = "deny"
)

// agentVerdict is what the policy for AI agents says of a command.
type agentVerdict struct {
	// Decision is agentAllow, agentAsk, when a person has to approve the
	// command, or agentDeny.
	Decision string `json:"decision"`
	// Command is the command without the name of the program, Effect its
	// effect and Environment the environment that it runs for.
	Command     string `json:"command"`
	Effect      string `json:"effect"`
	Environment string `json:"environment"`
	// Reads tells that the command changes nothing: it reads, or plans.
	Reads bool `json:"reads"`
	// Reason tells why the command is not allowed, and hint what the
	// agent does then.
	Reason string `json:"reason,omitempty"`
	hint   string
	// root is the directory of the project, and args the command line.
	root string
	args []string
}

// agentChecked is the error that ends a command that was only checked
// against the policy, by agent check, before it runs anything.
type agentChecked struct{ verdict agentVerdict }

func (agentChecked) Error() string { return "the command was checked and did not run" }

// checkAgent refuses cmd when an AI agent runs it and the policy of the
// project does not let agents run it.
func (app *App) checkAgent(cmd *cobra.Command, args []string) error {
	agent, _ := agentDetected(environ())

	if !agent && !app.checkOnly {
		return nil
	}

	// The agent program runs its hook, with the environment that it gives
	// the agent. A command line of the agent that names the hook is
	// refused by the hook, as checkOnly.
	if !app.checkOnly && commandWords(cmd) == "agent check" && cmd.Flags().Changed("hook") {
		return nil
	}

	// A command that only reads or changes this computer, whatever
	// taito.yaml says, passes without the configuration being read: the
	// command reads it its own way, such as without fetching plugins.
	if !app.checkOnly && freeOfPolicy(cmd) {
		return nil
	}

	verdict := app.agentVerdict(cmd, args)

	if app.checkOnly {
		return agentChecked{verdict}
	}

	switch verdict.Decision {
	case agentDeny:
		return agentRefusal{kind: errorDenied, message: verdict.Reason, hint: verdict.hint}
	case agentAsk:
		// The person approved the command in the agent program, which
		// asked them through agent check.
		if takeApproval(verdict.root, verdict.args) {
			return nil
		}

		// Or the person approved the plan of the command with approve.
		approved, plan, err := app.takePlanApproval(
			cmd.Context(), verdict.root, app.forwardedWords(cmd, args),
		)

		if approved {
			return nil
		}

		if err != nil {
			return err
		}

		if plan != "" {
			verdict.hint = approveHint(plan)
		}

		return agentRefusal{kind: errorApproval, message: verdict.Reason, hint: verdict.hint}
	}

	return nil
}

// freeOfPolicy tells whether cmd reads or changes this computer only,
// and runs nothing of taito.yaml that could do more: a workflow or a task.
func freeOfPolicy(cmd *cobra.Command) bool {
	words := commandWords(cmd)
	group, _, _ := strings.Cut(words, " ")
	effect := cmd.Annotations[annotationEffect]

	return (effect == effectRead || effect == effectLocal) && words != "approve" &&
		group != "environment" && group != "zone" && !strings.HasPrefix(words, "database migrate")
}

// agentVerdict decides what the policy says of cmd with its arguments.
func (app *App) agentVerdict(cmd *cobra.Command, args []string) agentVerdict {
	words := commandWords(cmd)
	effect := cmp.Or(cmd.Annotations[annotationEffect], effectChange)

	policy, environment, root, config := app.agentPolicy()

	if config != nil {
		effect = refinedEffect(cmd, args, *config, words, effect)
	}

	if app.asksHelp(cmd, args) {
		effect = effectRead
	}

	verdict := agentVerdict{
		Decision: agentAllow, Command: words, Effect: effect, Environment: environment,
		Reads: app.plan || effect == effectRead,
		root:  root, args: app.args,
	}

	refuse := func(decision, reason, hint string) agentVerdict {
		verdict.Decision, verdict.Reason, verdict.hint = decision, reason, hint

		return verdict
	}

	switch {
	// An agent cannot answer the question that its program asks the
	// person.
	case words == "agent check" && cmd.Flags().Changed("hook"):
		return refuse(agentDeny,
			"agents may not run the hook of the agent program themselves", agentNoHint)
	case words == "approve":
		return refuse(agentDeny, "agents may not approve a plan",
			"Ask the person to run the command in their own terminal.")
	// The ext commands are what the steps of plugins call.
	case words == "ext" || strings.HasPrefix(words, "ext "):
		return verdict
	case app.plan || effect == effectRead || effect == effectLocal:
		return verdict
	case effect == effectSecrets:
		if words != "secret read" || cmd.Flags().Changed("file") || !policy.SecretsDenied() {
			return verdict
		}

		return refuse(
			agentDeny,
			"agents may not print secret values (agents.secrets in taito.yaml)",
			"Write the value to a private file with --file, or let a task read it through secretRefs. "+
				"Never print the value.",
		)
	}

	verb := "change"

	if effect == effectDestructive {
		verb = "remove data or resources of"
	}

	// Without --env a command changes this computer, unless the database
	// that it names is on another one.
	if host := remoteDatabase(config, words, args); host != "" &&
		environment == project.LocalEnvironment {
		if decision, _ := policy.Decide(environment, false); decision == project.AgentAllowed {
			return refuse(agentAsk,
				fmt.Sprintf(
					"a person must approve when an agent wants to %s a database on another computer (%s)",
					strings.Replace(verb, "data or resources of", "data of", 1),
					host,
				),
				agentAskHint)
		}
	}

	switch decision, rule := policy.Decide(environment, effect == effectDestructive); decision {
	case project.AgentDenied:
		return refuse(agentDeny,
			fmt.Sprintf("agents may not %s %s (%s in taito.yaml)", verb, environment, rule),
			agentNoHint)
	case project.AgentApproval:
		reason := map[string]string{
			project.AgentRuleApprove:     "agents.approve in taito.yaml",
			project.AgentRuleDestructive: "the command removes data or resources",
			project.AgentRuleDefault:     "agents.allow in taito.yaml does not name it",
		}[rule]

		return refuse(agentAsk,
			fmt.Sprintf(
				"a person must approve when an agent wants to %s %s (%s)",
				verb,
				environment,
				reason,
			),
			agentAskHint)
	case project.AgentAllowed:
	}

	return verdict
}

// remoteDatabase is the host of the database that a database command
// with args names, when it is on another computer, or nothing.
func remoteDatabase(config *project.Effective, words string, args []string) string {
	if config == nil || !strings.HasPrefix(words, "database ") || len(args) == 0 {
		return ""
	}

	if db, found := config.Databases[args[0]]; found && db.Remote() {
		return cmp.Or(db.Host, db.RemoteProxy())
	}

	return ""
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
