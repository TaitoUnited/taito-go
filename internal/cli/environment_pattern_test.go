package cli

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

const patternFixture = fixtureConfig + `  "pr-*":
    extends: dev
    kubernetes:
      namespace: ns-${env.name}
`

// A name that a pattern matches works with --env as a named environment
// does: explain shows the pattern, plans use the substituted settings, and
// the remote commands accept it.
func TestPatternEnvironmentCommands(t *testing.T) {
	out := invoke(t, patternFixture, "config", "explain", "--env", "pr-42")

	if out.err != nil || !strings.Contains(out.stdout, "pr-42\n") ||
		!strings.Contains(out.stdout, "Pattern              pr-*\n") ||
		!strings.Contains(out.stdout, "dev-ctx (ns-pr-42)") {
		t.Errorf("explain: %v\n%s", out.err, out.stdout)
	}

	out = invoke(t, patternFixture, "-o", "json", "config", "explain", "--env", "pr-42")

	var report explanation

	if err := json.Unmarshal(
		[]byte(out.stdout),
		&report,
	); err != nil || report.Pattern != "pr-*" ||
		report.Environment != "pr-42" {
		t.Errorf("explain json: %v, %+v\n%s", err, report, out.stdout)
	}

	out = invoke(t, patternFixture, "--plan", "kubernetes", "scale", "--env", "pr-42", "web", "2")

	if out.err != nil ||
		!strings.Contains(out.stdout, `"--context" "dev-ctx" "--namespace" "ns-pr-42"`) {
		t.Errorf("plan: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	out = invoke(t, patternFixture, "config", "explain", "--env", "pr-")

	if out.err == nil || !strings.Contains(out.err.Error(), "defined environments: dev, pr-*;") {
		t.Errorf("pr-: %v", out.err)
	}

	if out := invoke(t, patternFixture, "config", "validate"); out.err != nil {
		t.Errorf("validate: %v", out.err)
	}
}

// Completion offers the prefix of a pattern and takes a matching name as
// the environment.
func TestPatternEnvironmentCompletion(t *testing.T) {
	for prefix, want := range map[string]string{
		"kubernetes scale --env=p":       "kubernetes scale --env=pr-",
		"kubernetes scale --env pr-7 w":  "kubernetes scale --env pr-7 web",
		"kubernetes scale --env=pr-7 w":  "kubernetes scale --env=pr-7 web",
		"kubernetes scale -e pr-7 w":     "kubernetes scale -e pr-7 web",
		"kubernetes scale --env":         "kubernetes scale --env pr-",
		"kubernetes scale --env=pr-7 --": "",
	} {
		out := invoke(t, patternFixture, "-q", "autocomplete", prefix)
		lines := strings.Split(strings.TrimSpace(out.stdout), "\n")

		if out.err != nil || want != "" && !slices.Contains(lines, want) {
			t.Errorf("autocomplete %q lacks %q: %v\n%s", prefix, want, out.err, out.stdout)
		}
	}
}
