package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestEveryCommandHasAnEffect(t *testing.T) {
	root := newRoot(&App{})
	known := []string{effectRead, effectLocal, effectChange, effectDestructive, effectSecrets}
	seen := map[string]bool{}

	for _, cmd := range leafCommands(root) {
		words := commandWords(cmd)
		seen[words] = true

		effect, ok := effects[words]

		if !ok {
			t.Errorf("command %q has no effect: add it to effects in effects.go", words)
		}

		if ok && !slices.Contains(known, effect) {
			t.Errorf("command %q has the unknown effect %q", words, effect)
		}

		if cmd.Annotations[annotationEffect] != effect {
			t.Errorf("command %q is marked %q, want %q",
				words, cmd.Annotations[annotationEffect], effect)
		}
	}

	for words := range effects {
		if !seen[words] {
			t.Errorf("effects names %q, which is not a command", words)
		}
	}

	if len(effectDescriptions) != len(known) {
		t.Errorf("effectDescriptions has %d entries, want %d", len(effectDescriptions), len(known))
	}
}

func TestCommandsListsTheTree(t *testing.T) {
	out := invoke(t, "", "commands", "--output", "json")

	if out.err != nil {
		t.Fatal(out.err)
	}

	var tree commandTree

	if err := json.Unmarshal([]byte(out.stdout), &tree); err != nil {
		t.Fatal(err)
	}

	if tree.SchemaVersion != 1 || tree.Program != rootName || tree.OptionOrder == "" ||
		len(tree.Effects) != 5 {
		t.Errorf("tree = %+v", tree)
	}

	global := []string{}

	for _, option := range tree.GlobalOptions {
		global = append(global, option.Name)
	}

	if want := []string{
		"--env",
		"--output",
		"--plan",
		"--timings",
		"--verbose",
		"--worktree",
	}; !slices.Equal(
		global,
		want,
	) {
		t.Errorf("global options = %v, want %v", global, want)
	}

	entries := map[string]commandEntry{}

	for _, entry := range tree.Commands {
		entries[entry.Command] = entry
	}

	// The actions of a container, such as secret, are listed; the commands
	// that build the documentation are not.
	for _, command := range []string{"secret read", "config validate", "zone apply", "commands"} {
		if _, ok := entries[command]; !ok {
			t.Errorf("the tree lacks %q", command)
		}
	}

	if _, ok := entries["docs reference"]; ok {
		t.Error("the tree lists docs reference")
	}

	deploy := entries["database migrate deploy"]

	if deploy.Effect != effectChange || !deploy.Plan || deploy.JSON || deploy.NeedsEnv ||
		!deploy.PassesArguments || len(deploy.ShortForms) == 0 || len(deploy.Examples) == 0 ||
		deploy.Usage != rootName+" database migrate deploy TARGET [ARG ...]" {
		t.Errorf("database migrate deploy = %+v", deploy)
	}

	if entry := entries["deploy"]; !entry.NeedsEnv || entry.Effect != effectChange {
		t.Errorf("deploy = %+v", entry)
	}

	if entry := entries["database drop"]; entry.Effect != effectDestructive {
		t.Errorf("database drop = %+v", entry)
	}

	if entry := entries["secret read"]; entry.Effect != effectSecrets {
		t.Errorf("secret read = %+v", entry)
	}
}

func TestCommandsFiltersByEffect(t *testing.T) {
	out := invoke(t, "", "commands", "--effect", "destructive")

	if out.err != nil {
		t.Fatal(out.err)
	}

	for _, want := range []string{"database drop", "environment destroy", "compose down"} {
		if !strings.Contains(out.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, out.stdout)
		}
	}

	if strings.Contains(out.stdout, "compose status") {
		t.Errorf("output lists a command that reads:\n%s", out.stdout)
	}

	out = invoke(t, "", "commands", "--effect", "harmless")

	var usage UsageError

	if !errors.As(out.err, &usage) || !strings.Contains(out.err.Error(), `not "harmless"`) {
		t.Errorf("err = %v", out.err)
	}
}

func TestTaskEffect(t *testing.T) {
	config := `version: 1
name: demo
tasks:
  lint:
    command: echo lint
    effect: read
  release:
    command: echo release
`
	out := invoke(t, config, "task", "list", "--output", "json")

	if out.err != nil {
		t.Fatal(out.err)
	}

	var list taskList

	if err := json.Unmarshal([]byte(out.stdout), &list); err != nil {
		t.Fatal(err)
	}

	effects := map[string]string{}

	for _, task := range list.Tasks {
		effects[task.Name] = task.Effect
	}

	if effects["lint"] != effectRead || effects["release"] != effectChange {
		t.Errorf("effects = %v", effects)
	}

	out = invoke(
		t,
		strings.Replace(config, "effect: read", "effect: harmless", 1),
		"task", "list",
	)

	if out.err == nil || !strings.Contains(out.err.Error(), "effect") {
		t.Errorf("err = %v", out.err)
	}
}

func TestReportError(t *testing.T) {
	step := &process.StepError{
		Index:   2,
		Total:   3,
		Command: process.New("", "helm", "upgrade", "app"),
		Err:     processtest.ExitError(4),
	}

	for _, test := range []struct {
		name string
		err  error
		want errorDetails
	}{
		{
			"usage",
			UsageError{Command: rootName + " links", Err: errors.New("links does not support --plan")},
			errorDetails{
				Kind: errorUsage, Message: "links does not support --plan",
				Hint:    "Run '" + rootName + " links --help' for usage.",
				Command: rootName + " links", ExitStatus: 2,
			},
		},
		{
			"configuration",
			configuration(errors.New(`environment "nope" is not defined`)),
			errorDetails{
				Kind: errorConfiguration, Message: `environment "nope" is not defined`,
				Hint:       "Run '" + rootName + " config validate' to check the configuration.",
				ExitStatus: 1,
			},
		},
		{
			"step",
			step,
			errorDetails{
				Kind: errorTool, Message: "step 2 of 3 failed: helm upgrade app",
				Step:       &errorStep{Index: 2, Total: 3, Command: "helm upgrade app"},
				ExitStatus: 4,
			},
		},
		{"tool", processtest.ExitError(7), errorDetails{Kind: errorTool, ExitStatus: 7}},
		{"cancelled", errCancelled, errorDetails{Kind: errorCancelled, ExitStatus: 130}},
		{
			"interrupted",
			process.Interrupted{Signal: syscall.SIGTERM},
			errorDetails{Kind: errorInterrupted, ExitStatus: 143},
		},
		{"other", errors.New("boom"), errorDetails{Kind: errorOther, Message: "boom", ExitStatus: 1}},
	} {
		got := reportError(test.err).Error

		if got.Kind != test.want.Kind || got.Message != test.want.Message ||
			got.Hint != test.want.Hint || got.Command != test.want.Command ||
			got.ExitStatus != test.want.ExitStatus ||
			(got.Step == nil) != (test.want.Step == nil) ||
			got.Step != nil && *got.Step != *test.want.Step {
			t.Errorf("%s: reportError = %+v, want %+v", test.name, got, test.want)
		}
	}

	// A usage error stays one inside a configuration error.
	usage := usageErrorf(newRoot(&App{}), "wrong")

	if got := reportError(configuration(usage)).Error; got.Kind != errorUsage {
		t.Errorf("kind = %q", got.Kind)
	}
}

func TestWriteFailure(t *testing.T) {
	err := configuration(errors.New("boom"))

	var out bytes.Buffer

	code := writeFailure(&out, err, true, func(string) { t.Error("text was written") })

	var report errorReport

	if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil {
		t.Fatal(decodeErr)
	}

	if code != 1 || report.Error.Kind != errorConfiguration || report.Error.Message != "boom" ||
		strings.Count(out.String(), "\n") != 1 {
		t.Errorf("code = %d, output = %q", code, out.String())
	}

	text := ""
	code = writeFailure(&out, err, false, func(message string) { text = message })

	if code != 1 || text != "boom" {
		t.Errorf("code = %d, text = %q", code, text)
	}

	// An external command that failed has told why itself.
	code = writeFailure(&out, processtest.ExitError(7), false, func(string) {
		t.Error("text was written")
	})

	if code != 7 {
		t.Errorf("code = %d", code)
	}
}

func TestWantsJSON(t *testing.T) {
	for _, test := range []struct {
		args []string
		want bool
	}{
		{[]string{"links", "--output", "json"}, true},
		{[]string{"-o", "json", "links"}, true},
		{[]string{"links", "--output=json"}, true},
		{[]string{"links", "-ojson"}, true},
		{[]string{"links", "--output", "text"}, false},
		{[]string{"links"}, false},
		{[]string{"links", "--output"}, false},
		{[]string{"task", "run", "x", "--", "--output", "json"}, false},
	} {
		if got := wantsJSON(test.args); got != test.want {
			t.Errorf("wantsJSON(%v) = %v", test.args, got)
		}
	}
}

func TestJSONErrors(t *testing.T) {
	variable := func(value string) func(string) string {
		return func(name string) string {
			if name == "TAITO_ERRORS" {
				return value
			}

			return ""
		}
	}

	if jsonErrors(&App{}, []string{"links"}, variable("")) {
		t.Error("errors are JSON by default")
	}

	if !jsonErrors(&App{}, []string{"links"}, variable("json")) ||
		!jsonErrors(&App{output: "json"}, nil, variable("")) ||
		!jsonErrors(&App{}, []string{"bogus", "-o", "json"}, variable("")) {
		t.Error("errors are not JSON when asked for")
	}
}

func TestResolveMarksConfigurationErrors(t *testing.T) {
	out := invoke(t, fixtureConfig, "links", "--env", "nope")

	if got := reportError(out.err).Error; got.Kind != errorConfiguration || got.ExitStatus != 1 {
		t.Errorf("error = %+v (%v)", got, out.err)
	}

	out = invoke(t, "version: 1\nname: demo\nbogus: 1\n", "links")

	if got := reportError(out.err).Error; got.Kind != errorConfiguration {
		t.Errorf("error = %+v (%v)", got, out.err)
	}
}
