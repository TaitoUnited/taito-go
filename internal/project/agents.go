package project

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Agents is the policy for AI agents: the environments that an agent, such
// as Claude Code or Codex, may change with the commands of Taito. Without
// it an agent may change local, and a person approves every change of
// another environment. It is a guardrail and not a security boundary: what
// an agent can reach is decided by the credentials that it has.
type Agents struct {
	// Allow lists the environments that an agent may change without
	// asking, by name or pattern, such as `dev` and `pr-*`. A command that
	// removes data or resources still needs approval, except in local.
	Allow []string `yaml:"allow,omitempty" schema:"items=environment,unique"`
	// Approve lists the environments where a person approves each change
	// of an agent. An environment that no list names is treated like one
	// of these, except local, which an agent may change.
	Approve []string `yaml:"approve,omitempty" schema:"items=environment,unique"`
	// Deny lists the environments that an agent never changes. It wins
	// over `approve`, which wins over `allow`.
	Deny []string `yaml:"deny,omitempty" schema:"items=environment,unique"`
	// Secrets tells whether an agent may print secret values: with `deny`,
	// `taito-go secret read` works for an agent only with `--file`.
	Secrets string `yaml:"secrets,omitempty" schema:"enum=allow|deny" default:"deny"`
}

// AgentDecision is what the policy says of a change by an agent.
type AgentDecision int

const (
	// AgentAllowed lets the agent run the command.
	AgentAllowed AgentDecision = iota
	// AgentApproval needs a person to approve the command.
	AgentApproval
	// AgentDenied refuses the command.
	AgentDenied
)

// The rules that a decision comes from.
const (
	AgentRuleDeny        = "agents.deny"
	AgentRuleApprove     = "agents.approve"
	AgentRuleAllow       = "agents.allow"
	AgentRuleDestructive = "destructive"
	AgentRuleDefault     = "default"
)

func (agents *Agents) validate() error {
	if agents == nil {
		return nil
	}

	var problems []error

	lists := map[string][]string{
		"allow": agents.Allow, "approve": agents.Approve, "deny": agents.Deny,
	}

	for _, list := range []string{"allow", "approve", "deny"} {
		for index, name := range lists[list] {
			if slices.Contains(lists[list][:index], name) {
				problem := fmt.Errorf("agents.%s: %q is listed twice", list, name)
				problems = append(problems, entry(problem, "agents", list))
			}

			if !environmentKey.MatchString(name) {
				problem := fmt.Errorf(
					"agents.%s: %q must be an environment name or a pattern such as pr-*",
					list,
					name,
				)
				problems = append(problems, entry(problem, "agents", list))
			}
		}
	}

	if !slices.Contains([]string{"", "allow", "deny"}, agents.Secrets) {
		problem := fmt.Errorf("agents.secrets must be allow or deny, not %q", agents.Secrets)
		problems = append(problems, entry(problem, "agents", "secrets"))
	}

	return errors.Join(problems...)
}

// SecretsDenied tells whether an agent may not print secret values, which
// is so unless the policy says `secrets: allow`.
func (agents *Agents) SecretsDenied() bool { return agents == nil || agents.Secrets != "allow" }

// Decide tells whether an agent may change environment, with a command
// that removes data or resources when destructive is set, and the rule
// that decides it.
func (agents *Agents) Decide(environment string, destructive bool) (AgentDecision, string) {
	policy := Agents{}

	if agents != nil {
		policy = *agents
	}

	switch {
	case agentListed(policy.Deny, environment):
		return AgentDenied, AgentRuleDeny
	case agentListed(policy.Approve, environment):
		return AgentApproval, AgentRuleApprove
	case environment == LocalEnvironment:
		return AgentAllowed, AgentRuleAllow
	case !agentListed(policy.Allow, environment):
		return AgentApproval, AgentRuleDefault
	case destructive:
		return AgentApproval, AgentRuleDestructive
	}

	return AgentAllowed, AgentRuleAllow
}

// agentListed tells whether a list of the policy names environment, by
// name or by a pattern such as pr-*.
func agentListed(list []string, environment string) bool {
	return slices.ContainsFunc(list, func(entry string) bool {
		if prefix, pattern := strings.CutSuffix(entry, "*"); pattern {
			return len(environment) > len(prefix) && strings.HasPrefix(environment, prefix)
		}

		return entry == environment
	})
}

// Agents returns the policy for AI agents of the file, or nil when it has
// none or one that does not decode; resolving the file reports the latter.
func (file File) Agents() *Agents {
	root := dereference(file.root)

	if root == nil || root.Kind != yaml.MappingNode {
		return nil
	}

	index := keyIndex(root, "agents")

	if index < 0 {
		return nil
	}

	var agents Agents

	if err := root.Content[index+1].Decode(&agents); err != nil {
		return nil
	}

	return &agents
}
