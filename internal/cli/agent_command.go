package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// agentNone is the decision on a command line that the policy has nothing
// to say of: the agent program decides as it does without the hook.
const agentNone = "none"

// hookClaudeCode names the hook format of Claude Code.
const hookClaudeCode = "claude-code"

// agentCheck is what the policy for AI agents says of a shell command
// line.
type agentCheck struct {
	SchemaVersion int `json:"schemaVersion"`
	// Decision is allow, when every command of the line is one of Taito
	// that only reads; ask, when a person has to approve one; deny, when
	// the policy refuses one; and none otherwise.
	Decision string `json:"decision"`
	Reason   string `json:"reason,omitempty"`
	// Commands are the commands of Taito in the line.
	Commands []agentVerdict `json:"commands"`
}

// agentTampering are the words of a command line that turn the detection
// of an agent off.
func agentTampering(command shellCommand) bool {
	names := append([]string{agentVariable}, agentVariables...)
	words := slices.Concat(command.assignments, command.words)

	for _, word := range words {
		for _, name := range names {
			if word == name || strings.HasPrefix(word, name+"=") {
				return true
			}
		}

		for _, prefix := range agentPrefixes {
			if strings.HasPrefix(word, prefix) {
				return true
			}
		}
	}

	return false
}

// checkCommands decides what the policy says of the commands of a shell
// command line that starts in directory.
func (app *App) checkCommands(
	ctx context.Context,
	commands []shellCommand,
	directory string,
) agentCheck {
	check := agentCheck{SchemaVersion: 1, Decision: agentNone, Commands: []agentVerdict{}}
	others, unclear, tampering := false, false, false

	for index := 0; index < len(commands); index++ {
		command := commands[index]
		tampering = tampering || agentTampering(command)

		// What the shell changes, and the variables that a line sets, can
		// make any command of the line another one.
		unclear = unclear || command.unclear || len(command.assignments) > 0

		words, wrapped := unwrapCommand(command.words)
		others = others || wrapped

		switch {
		case len(words) == 0:
		case words[0] == "cd" && len(words) == 2 && !command.unclear:
			if target := words[1]; filepath.IsAbs(target) {
				directory = target
			} else {
				directory = filepath.Join(directory, target)
			}

		// The line that a shell runs with -c holds commands as well.
		case shellWithLine(words) != "":
			others = true
			commands = slices.Insert(commands, index+1, splitShell(shellWithLine(words))...)
		case filepath.Base(words[0]) == rootName:
			// Only the bare name is known to be this program.
			others = others || words[0] != rootName
			sub := &App{
				Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: io.Discard,
				Runner: app.Runner, Dir: directory, checkOnly: true, cachedPlugins: true,
			}

			var checked agentChecked

			// A command that ends before the check, such as one for help
			// or one with wrong usage, runs nothing.
			if err := run(ctx, sub, words[1:]); errors.As(err, &checked) {
				check.Commands = append(check.Commands, checked.verdict)
			} else if err != nil {
				others = true
			}
		default:
			others = true
		}
	}

	reads := len(check.Commands) > 0

	for _, verdict := range check.Commands {
		reads = reads && verdict.Reads

		switch {
		case verdict.Decision == agentDeny && check.Decision != agentDeny:
			check.Decision, check.Reason = agentDeny, verdict.Reason
		case verdict.Decision == agentAsk && check.Decision == agentNone:
			check.Decision, check.Reason = agentAsk, verdict.Reason
		}
	}

	switch {
	case check.Decision != agentNone:
	case tampering && len(check.Commands) > 0:
		check.Decision = agentAsk
		check.Reason = "the command line turns the policy for AI agents off"
	case reads && !others && !unclear && !tampering:
		check.Decision = agentAllow
	}

	return check
}

// commandWrappers are the commands that run the command that follows
// them.
var commandWrappers = []string{"env", "command", "exec", "nohup", "time", "sudo"}

// unwrapCommand returns the words of the command that words run through
// env, command and the like, and whether there was such a wrapper. The
// options and assignments of the wrapper are left out.
func unwrapCommand(words []string) ([]string, bool) {
	wrapped := false

	for len(words) > 0 && slices.Contains(commandWrappers, filepath.Base(words[0])) {
		wrapped = true
		words = words[1:]

		for len(words) > 0 {
			name, _, assignment := strings.Cut(words[0], "=")

			if !strings.HasPrefix(words[0], "-") && (!assignment || !environmentName(name)) {
				break
			}

			words = words[1:]
		}
	}

	return words, wrapped
}

// shellWithLine returns the command line that words give a shell with -c,
// or nothing.
func shellWithLine(words []string) string {
	if len(words) < 3 || !slices.Contains([]string{"sh", "bash", "zsh"}, filepath.Base(words[0])) {
		return ""
	}

	for index, word := range words[1 : len(words)-1] {
		if strings.HasPrefix(word, "-") && !strings.HasPrefix(word, "--") &&
			strings.HasSuffix(word, "c") {
			return words[index+2]
		}

		if !strings.HasPrefix(word, "-") {
			return ""
		}
	}

	return ""
}

// claudeCodeInput is what Claude Code gives a PreToolUse hook on stdin.
type claudeCodeInput struct {
	Cwd       string `json:"cwd"`
	ToolName  string `json:"tool_name"`
	ToolInput struct {
		Command string `json:"command"`
	} `json:"tool_input"`
}

// claudeCodeOutput is the answer of a PreToolUse hook.
type claudeCodeOutput struct {
	Output claudeCodeDecision `json:"hookSpecificOutput"`
}

type claudeCodeDecision struct {
	Event    string `json:"hookEventName"`
	Decision string `json:"permissionDecision"`
	Reason   string `json:"permissionDecisionReason"`
}

// runClaudeCodeHook answers Claude Code, which asks before it runs a
// shell command: it prints nothing for a command line that the policy has
// nothing to say of, and Claude Code then decides as it does without the
// hook.
func (app *App) runClaudeCodeHook(ctx context.Context) error {
	var input claudeCodeInput

	data, err := io.ReadAll(app.Stdin)

	if err != nil || json.Unmarshal(data, &input) != nil || input.ToolName != "Bash" {
		return nil //nolint:nilerr // A hook that cannot read its input leaves the decision to Claude Code.
	}

	directory := input.Cwd

	if directory == "" {
		if directory, err = app.workDir(); err != nil {
			return nil //nolint:nilerr // As above.
		}
	}

	check := app.checkCommands(ctx, splitShell(input.ToolInput.Command), directory)

	if check.Decision == agentNone {
		return nil
	}

	var reasons []string

	for _, verdict := range check.Commands {
		switch {
		// The answer of the person in Claude Code is the approval: the
		// command passes the policy once when it runs. Claude Code asks
		// only when nothing of the line is refused.
		case verdict.Decision == agentAsk && check.Decision == agentAsk:
			if err := expectApproval(verdict.root, verdict.args); err != nil {
				return err
			}

		// An approval that waits from an earlier question is not for a
		// line that is refused.
		case verdict.Decision == agentAsk:
			forgetApproval(verdict.root, verdict.args)
		}

		if verdict.Decision == check.Decision && verdict.Reason != "" {
			reasons = append(reasons, fmt.Sprintf(
				"%s %s (%s, %s): %s",
				rootName, verdict.Command, verdict.Effect, verdict.Environment, verdict.Reason,
			))
		}
	}

	reason := strings.Join(reasons, "\n")

	switch {
	case reason != "":
	case check.Decision == agentAllow:
		reason = rootName + ": the command only reads"
	default:
		reason = rootName + ": " + check.Reason
	}

	return json.NewEncoder(app.Stdout).Encode(claudeCodeOutput{claudeCodeDecision{
		Event: "PreToolUse", Decision: check.Decision, Reason: reason,
	}})
}

func (app *App) agentCommand() *cobra.Command {
	return app.group(
		"agent",
		"Set up and check the policy for AI agents",
		app.agentCheckCommand(),
		app.agentInitCommand(),
	)
}

func (app *App) agentCheckCommand() *cobra.Command {
	hook := ""

	return app.command(spec{
		use:   "check [COMMAND LINE ...]",
		short: "Tell what the policy for AI agents says of a command line",
		json:  true,
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(
				&hook,
				"hook",
				"",
				"answer the agent program that asks on stdin before it runs a command: "+hookClaudeCode,
			)
		},
		long: "Check tells what the policy for AI agents says of a shell command line, without running it. The\n" +
			"decision is 'allow' when every command of the line is one of " + rootName + " that only reads or\n" +
			"plans, 'ask' when a person has to approve one, 'deny' when the policy refuses one, and 'none'\n" +
			"for everything else, such as a line with other commands or with a change that the policy allows.\n\n" +
			"The command line is one argument in quotes, which may hold several commands with '&&', ';' and\n" +
			"pipes, or the words of one command after '--'. The commands of " + rootName + " are read as\n" +
			"they run, with their aliases, options and tasks.\n\n" +
			"With '--hook claude-code' it is a PreToolUse hook of Claude Code, which '" + rootName + " agent init'\n" +
			"sets up: it reads the question of Claude Code on stdin and answers it. Claude Code then runs what\n" +
			"only reads without asking, asks the person before a command that needs approval, with the\n" +
			"reason, and blocks what the policy refuses. The answer of the person is the approval: the\n" +
			"command passes the policy once, within ten minutes. An agent may not run the hook itself.",
		example: examples(
			rootName+" agent check -- "+rootName+" deploy --env prod app",
			rootName+" agent check \"cd app && "+rootName+" db deploy:stag\"",
			rootName+" agent check --output json -- "+rootName+" links --env dev",
		),
		run: func(cmd *cobra.Command, args []string) error {
			switch {
			case hook == hookClaudeCode:
				return app.runClaudeCodeHook(cmd.Context())
			case hook != "":
				return usageErrorf(cmd, "--hook must be %s, not %q", hookClaudeCode, hook)
			case len(args) == 0:
				return usageErrorf(cmd, "give the command line to check")
			}

			directory, err := app.workDir()

			if err != nil {
				return err
			}

			commands := []shellCommand{{words: args}}

			if len(args) == 1 {
				commands = splitShell(args[0])
			}

			check := app.checkCommands(cmd.Context(), commands, directory)

			return app.writeValue(check, func(out io.Writer) error {
				blocks := []ui.Block{
					ui.Text(strings.TrimSuffix(check.Decision+": "+check.Reason, ": ")),
				}

				if len(check.Commands) > 0 {
					table := ui.Table{
						Header: []string{"Command", "Effect", "Environment", "Decision"},
					}

					for _, verdict := range check.Commands {
						table.Row(
							verdict.Command,
							verdict.Effect,
							verdict.Environment,
							verdict.Decision,
						)
					}

					blocks = append(blocks, &table)
				}

				return ui.Write(out, blocks...)
			})
		},
	})
}

// The marks around the section that agent init keeps in the instructions
// of a project.
const (
	instructionsStart = "<!-- taito-go:agents:start -->"
	instructionsEnd   = "<!-- taito-go:agents:end -->"
)

// agentInstructions is the section on Taito for the agent instructions of
// a project with environments.
func agentInstructions(environments []string) string {
	names := slices.DeleteFunc(
		slices.Clone(environments),
		func(name string) bool { return name == project.LocalEnvironment },
	)
	list := "local (no `--env`, or `--env local`)"

	if len(names) > 0 {
		list += ", " + strings.Join(names, ", ")
	}

	return "## Taito Go\n\n" +
		"This project uses Taito Go, run as `" + rootName + "` (not `taito`, which is the\n" +
		"older Bash version); its configuration is `taito.yaml`.\n" +
		"Docs: https://taitounited.github.io/taito-go/ (add `.md` to a page path,\n" +
		"without the trailing slash, for Markdown; full text in `llms-full.txt`).\n\n" +
		"- Discover: `" + rootName + " commands --output json` (every command and what it changes),\n" +
		"  `" + rootName + " COMMAND --help`, `" + rootName + " config explain --env ENV`, `" + rootName + " task list`,\n" +
		"  `" + rootName + " doctor --env ENV`.\n" +
		"- After editing taito.yaml, run `" + rootName + " config validate`.\n" +
		"- Put options after the command words (`" + rootName + " links --env dev`). For `task run`,\n" +
		"  `compose exec`, `compose run`, `kubernetes exec` and `database migrate`, put\n" +
		"  them before the target (`" + rootName + " task run --env dev NAME ARGS`).\n" +
		"- Environments: " + list + ". Only these exist.\n" +
		"  Without `--env`, the built-in providers never reach a remote service, but\n" +
		"  tasks, plugins, image builds and zone workflows can; when a command asks for\n" +
		"  `--env`, ask me which environment I mean.\n" +
		"- The project has a policy for agents (`" + rootName + " config explain --env ENV` shows\n" +
		"  it). A command that it refuses exits with status 77: do not work around it,\n" +
		"  and do not set `TAITO_AGENT`. Show me the plan and ask me; when the message\n" +
		"  names a plan, ask me to run `" + rootName + " approve PLAN`, and then run the command again.\n" +
		"- Before any command that changes an environment, run it with `--plan` (and\n" +
		"  `--dry-run` for deploy and environment commands) and ask me before running it.\n" +
		"  Never pass `--yes` unless I ask. A plan skips the operation, but it can\n" +
		"  execute the plan program of a plugin: read the `plugins` of taito.yaml before\n" +
		"  planning in a repository you do not know.\n" +
		"- Never print secret values: no `" + rootName + " secret read` to stdout; use `--file` or pipes.\n" +
		"- Do not sign in to cloud providers or clusters; tell me when authentication fails.\n" +
		"- Set `TAITO_ERRORS=json` to get the error of a failed command as JSON on stderr.\n"
}

// writeInstructions puts section between its marks in the file at path,
// in place of the section that is there, or at the end. It tells whether
// the file changed.
func writeInstructions(path, section string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // A file of the project.

	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	current := string(data)
	block := instructionsStart + "\n" + section + instructionsEnd + "\n"
	updated := ""

	start := strings.Index(current, instructionsStart)
	end := strings.Index(current, instructionsEnd)

	switch {
	case start >= 0 && end > start:
		rest := strings.TrimPrefix(current[end+len(instructionsEnd):], "\n")
		updated = current[:start] + block + rest
	case strings.TrimSpace(current) == "":
		updated = block
	default:
		updated = strings.TrimRight(current, "\n") + "\n\n" + block
	}

	if updated == current {
		return false, nil
	}

	return true, os.WriteFile(
		path,
		[]byte(updated),
		0o644,
	) //nolint:gosec // Instructions are for everyone to read.
}

// claudeCodeHookCommand is the hook that agent init adds to the settings
// of Claude Code.
const claudeCodeHookCommand = rootName + " agent check --hook " + hookClaudeCode

// writeClaudeCodeHook adds the hook to the Claude Code settings at path,
// and tells whether the file changed. The settings keep what they have;
// their keys are written in the order of the alphabet.
func writeClaudeCodeHook(path string) (bool, error) {
	var settings map[string]any

	data, err := os.ReadFile(path) //nolint:gosec // A file of the project.

	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return false, err
	case len(bytes.TrimSpace(data)) > 0:
		if err := json.Unmarshal(data, &settings); err != nil || settings == nil {
			return false, fmt.Errorf("%s does not hold a JSON object: fix or remove it", path)
		}
	}

	if settings == nil {
		settings = map[string]any{}
	}

	// What is there and is not what Claude Code reads is not rewritten.
	hooks, isObject := settings["hooks"].(map[string]any)

	if _, set := settings["hooks"]; set && !isObject {
		return false, fmt.Errorf(
			"%s: hooks is not an object: fix it, and run the command again",
			path,
		)
	}

	if hooks == nil {
		hooks = map[string]any{}
	}

	before, isList := hooks["PreToolUse"].([]any)

	if _, set := hooks["PreToolUse"]; set && !isList {
		return false, fmt.Errorf(
			"%s: hooks.PreToolUse is not a list: fix it, and run the command again", path,
		)
	}

	if hasClaudeCodeHook(before) {
		return false, nil
	}

	hooks["PreToolUse"] = append(before, map[string]any{
		"matcher": "Bash",
		"hooks": []any{
			map[string]any{"type": "command", "command": claudeCodeHookCommand},
		},
	})
	settings["hooks"] = hooks

	var out bytes.Buffer

	encoder := json.NewEncoder(&out)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(settings); err != nil {
		return false, err
	}

	if err := os.MkdirAll(
		filepath.Dir(path),
		0o755,
	); err != nil { //nolint:gosec // A directory of the project.
		return false, err
	}

	return true, os.WriteFile(
		path,
		out.Bytes(),
		0o644,
	) //nolint:gosec // Settings of the project are for everyone to read.
}

// hasClaudeCodeHook tells whether the PreToolUse entries hold the hook of
// Taito for shell commands: a command hook that runs agent check --hook,
// under a matcher that takes Bash.
func hasClaudeCodeHook(entries []any) bool {
	for _, entry := range entries {
		group, _ := entry.(map[string]any)
		matcher, _ := group["matcher"].(string)
		commands, _ := group["hooks"].([]any)

		if matcher != "" && matcher != "*" &&
			!slices.Contains(strings.Split(matcher, "|"), "Bash") {
			continue
		}

		for _, command := range commands {
			hook, _ := command.(map[string]any)
			line, _ := hook["command"].(string)

			if hook["type"] == "command" && strings.Contains(line, "agent check --hook") {
				return true
			}
		}
	}

	return false
}

func (app *App) agentInitCommand() *cobra.Command {
	return app.command(spec{
		use:   "init",
		short: "Set a project up for AI agents",
		args:  cobra.NoArgs,
		long: "Init sets the project up for AI agents, and can be run again after a change:\n\n" +
			"It adds the hook '" + claudeCodeHookCommand + "' to .claude/settings.json, so that\n" +
			"Claude Code asks Taito before it runs a shell command: what only reads runs without a question,\n" +
			"a command that needs approval asks the person, and a command that the policy refuses is\n" +
			"blocked. The other settings of the file stay, with the keys in the order of the alphabet.\n\n" +
			"It writes a section on Taito, with the commands, the rules and the environments of the project,\n" +
			"to AGENTS.md, or to CLAUDE.md in a project that has only that. The section is between two\n" +
			"comment lines, and init replaces what is between them; the rest of the file stays.\n\n" +
			"The policy itself is the 'agents' section of taito.yaml, which init does not change. Commit the\n" +
			"files, so that everyone who works on the project with an agent gets them.",
		example: examples(rootName + " agent init"),
		run: func(_ *cobra.Command, _ []string) error {
			file, err := app.load()

			if err != nil {
				return configuration(err)
			}

			root := filepath.Dir(file.Path)
			settings := filepath.Join(root, ".claude", "settings.json")
			instructions := filepath.Join(root, "AGENTS.md")
			claude := filepath.Join(root, "CLAUDE.md")

			if !regularFile(instructions) && regularFile(claude) {
				instructions = claude
			}

			hooked, err := writeClaudeCodeHook(settings)

			if err != nil {
				return err
			}

			written, err := writeInstructions(instructions, agentInstructions(file.Environments()))

			if err != nil {
				return err
			}

			state := func(changed bool, path, what string) string {
				verb := "Kept"

				if changed {
					verb = "Wrote"
				}

				relative, _ := filepath.Rel(root, path)

				return fmt.Sprintf("%s %s: %s", verb, relative, what)
			}

			blocks := []ui.Block{ui.Bullets(
				state(hooked, settings, "the hook of Claude Code"),
				state(written, instructions, "the instructions for agents"),
			)}

			// Claude Code reads CLAUDE.md, and not AGENTS.md by itself.
			if data, _ := os.ReadFile(
				claude,
			); instructions != claude && //nolint:gosec // A file of the project.
				!bytes.Contains(data, []byte("AGENTS.md")) {
				blocks = append(blocks, ui.Note(
					ui.Muted,
					"",
					"Claude Code reads CLAUDE.md: add the line @AGENTS.md to it, so that it reads the instructions.",
				))
			}

			if file.Agents() == nil {
				blocks = append(blocks, ui.Note(
					ui.Muted,
					"",
					"taito.yaml has no agents section: an agent may change local, and a person approves every "+
						"change of another environment.",
				))
			}

			return ui.Write(app.Stdout, blocks...)
		},
	})
}
