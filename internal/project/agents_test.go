package project

import (
	"strings"
	"testing"
)

func TestAgentsDecide(t *testing.T) {
	policy := &Agents{
		Allow:   []string{"dev", "pr-*", "stag", "prod"},
		Approve: []string{"stag", "local-shared"},
		Deny:    []string{"prod"},
	}

	for _, test := range []struct {
		policy      *Agents
		environment string
		destructive bool
		decision    AgentDecision
		rule        string
	}{
		{nil, "local", true, AgentAllowed, AgentRuleAllow},
		{nil, "dev", false, AgentApproval, AgentRuleDefault},
		{nil, "zone", false, AgentApproval, AgentRuleDefault},
		{policy, "local", true, AgentAllowed, AgentRuleAllow},
		{policy, "dev", false, AgentAllowed, AgentRuleAllow},
		{policy, "dev", true, AgentApproval, AgentRuleDestructive},
		{policy, "pr-12", false, AgentAllowed, AgentRuleAllow},
		{policy, "pr-", false, AgentApproval, AgentRuleDefault},
		{policy, "test", false, AgentApproval, AgentRuleDefault},
		{policy, "stag", false, AgentApproval, AgentRuleApprove},
		{policy, "prod", false, AgentDenied, AgentRuleDeny},
		{&Agents{Deny: []string{"local"}}, "local", false, AgentDenied, AgentRuleDeny},
		{&Agents{Approve: []string{"local"}}, "local", false, AgentApproval, AgentRuleApprove},
	} {
		decision, rule := test.policy.Decide(test.environment, test.destructive)

		if decision != test.decision || rule != test.rule {
			t.Errorf("Decide(%q, %v) = %v, %q; want %v, %q",
				test.environment, test.destructive, decision, rule, test.decision, test.rule)
		}
	}

	var none *Agents

	if !none.SecretsDenied() || !(&Agents{}).SecretsDenied() ||
		(&Agents{Secrets: "allow"}).SecretsDenied() {
		t.Error("SecretsDenied is wrong")
	}
}

func TestAgentsValidate(t *testing.T) {
	if err := (&Agents{Allow: []string{"dev", "pr-*"}, Secrets: "allow"}).validate(); err != nil {
		t.Error(err)
	}

	err := (&Agents{Allow: []string{"*"}, Deny: []string{"a b"}, Secrets: "maybe"}).validate()

	for _, want := range []string{`agents.allow: "*"`, `agents.deny: "a b"`, "agents.secrets"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v lacks %q", err, want)
		}
	}
}
