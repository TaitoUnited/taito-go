package bridge

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// linkHelp lists the configured links as open and link commands.
func linkHelp(getenv func(string) string) string {
	links := parseLinks(getenv)

	var out strings.Builder

	out.WriteString("PROJECT: LINKS\n\n")

	for _, verb := range []string{"open", "link"} {
		for _, l := range links {
			fmt.Fprintf(
				&out,
				"  %s %s\n    %s\n\n",
				verb,
				strings.ReplaceAll(l.Prototype, "-", " "),
				l.Description,
			)
		}
	}

	return out.String()
}

// helpReference returns the command reference with the configured links
// before the database operations.
func (step nativeStep) helpReference() string {
	var out strings.Builder

	links := linkHelp(step.getenv)

	for line := range strings.Lines(step.showFile("help.txt", false)) {
		if strings.TrimSuffix(line, "\n") == "PROJECT: DATABASE OPERATIONS" {
			out.WriteString(links)
		}

		out.WriteString(line)
	}

	return out.String()
}

var separatorLine = regexp.MustCompile(`(?m)^[[:space:]]*---$`)

// help returns the full reference, or the quick examples and commands that
// start with filter.
func (step nativeStep) help(filter string) string {
	var out strings.Builder

	out.WriteString("\n")

	if filter == "" {
		out.WriteString(separatorLine.ReplaceAllString(step.helpReference(), ""))
		return out.String()
	}

	prefix := strings.ReplaceAll(filter, "-", " ")

	var examples strings.Builder

	if data, err := os.ReadFile(
		filepath.Join(step.getenv("taito_cli_path"), "help.txt"),
	); err == nil {
		inExamples := false

		for line := range strings.Lines(string(data)) {
			text := strings.TrimSuffix(line, "\n")

			if strings.HasPrefix(text, "QUICK EXAMPLES") {
				inExamples = true
			}

			if strings.HasPrefix(text, "OPTIONS") {
				inExamples = false
			}

			if inExamples && strings.HasPrefix(text, "    "+prefix) {
				examples.WriteString(text[2:] + "\n")
			}
		}
	}

	command := false

	var commands strings.Builder

	for line := range strings.Lines(step.helpReference()) {
		text := strings.TrimSuffix(line, "\n")

		if commandLine.MatchString(text) && strings.HasPrefix(text, "  "+prefix) {
			command = true
		}

		if command {
			commands.WriteString(text + "\n")
		}

		if text == "" {
			command = false
		}
	}

	// A heading without lines under it would only look like a result.
	if examples.Len() > 0 {
		out.WriteString("QUICK EXAMPLES\n\n" + examples.String() + "\n")
	}

	if commands.Len() > 0 {
		out.WriteString("COMMANDS\n\n" + separatorLine.ReplaceAllString(commands.String(), ""))
	}

	return out.String()
}

var commandLine = regexp.MustCompile(`^  [a-zA-Z]+`)

func (step nativeStep) printHelp() error {
	step.printf("%s", step.help(step.first()))
	return nil
}

// finishCommand runs command aliases, reminds about continuation commands,
// and handles commands that no plugin implemented.
func (step nativeStep) finishCommand() error {
	if err := step.require(
		"taito_plugin_path", "taito_command", "taito_orig_command", "taito_env",
	); err != nil {
		return err
	}

	command := step.getenv("taito_command")
	env := step.getenv("taito_env")
	targetEnv := step.getenv("taito_target_env")
	options := step.getenv("taito_options")
	root := singleQuote(step.getenv("taito_command_root_context"))

	executed := step.getenv("taito_hook_command_executed") == "true" ||
		step.getenv("taito_commands_only_chain") != ""

	// Aliases run additional commands after this one.
	after := ""

	switch {
	case command == "develop":
		after = fmt.Sprintf(`
    export taito_command_root_context=%s
    export taito_command_context='env apply'
    %s %s %s --clean --start --init`, root, process.Quote(commandName()), options, process.Quote("env-apply:"+env))
	case command == "env-apply" && step.hasArg("--start"):
		after = fmt.Sprintf(`
      export taito_command_root_context=%s
      export taito_command_context='start'
      %s %s %s --restart`, root, process.Quote(commandName()), options, process.Quote("start:"+env))

		if step.hasArg("--init") {
			after += " --init"
		}
	case command == "env-apply" && step.hasArg("--init"):
		after = fmt.Sprintf(`
      export taito_command_root_context=%s
      export taito_command_context='init'
      %s %s %s`, root, process.Quote(commandName()), options, process.Quote("init:"+env))
	case command == "db-copy-between":
		if err := step.require("taito_target_env", "taito_dest_env"); err != nil {
			return err
		}

		// The dump holds the data of the source database.
		if err := os.MkdirAll("tmp", 0o700); err != nil {
			return err
		}

		dump := fmt.Sprintf("./tmp/dump-%d.sql", time.Now().Unix())
		destination := step.getenv("taito_dest_env")
		h1s, h1e := step.getenv("H1Ps"), step.getenv("H1Pe")
		// The host runs the script in a subshell, whose exit removes the
		// dump, also after a failure.
		after = fmt.Sprintf(
			`
    trap %[10]s EXIT
    echo
    export taito_command_root_context=%[1]s
    export taito_command_context='db dump'
    echo -e '%[2]sdb dump%[3]s Dumping database'
    %[11]s %[4]s %[5]s %[6]s %[7]s
    echo
    export taito_command_root_context=%[1]s
    export taito_command_context='db recreate'
    echo -e '%[2]sdb recreate%[3]s Recreating database'
    %[11]s %[4]s %[8]s %[7]s
    echo
    export taito_command_root_context=%[1]s
    export taito_command_context='db import'
    echo -e '%[2]sdb import%[3]s Importing database'
    %[11]s %[4]s %[9]s %[6]s %[7]s
  `,
			root,
			h1s,
			h1e,
			options,
			process.Quote("db-dump:"+targetEnv),
			process.Quote(dump),
			process.QuoteArgs(step.args[:min(1, len(step.args))]),
			process.Quote(
				"db-recreate:"+destination,
			),
			process.Quote("db-import:"+destination),
			process.Quote("rm -f "+process.Quote(dump)),
			process.Quote(commandName()),
		)
	}

	// The script of db copy between ends with a line of its own, where the
	// option would run as a command.
	if after != "" && command != "db-copy-between" && step.hasArg("--clean") {
		after += " --clean"
	}

	if after != "" {
		executed = true

		if err := step.onHost("\n    " + after + "\n  "); err != nil {
			return err
		}
	}

	rule := "------------------------------------------------------------------------"

	switch {
	case command == "env-apply" && env != "local":
		step.title()
		step.println(
			rule,
			"Run '"+commandName()+" env apply continue:"+targetEnv+"' to continue with database setup",
			rule,
		)
	case command == "zone-apply":
		step.title()
		step.println(
			rule,
			"Run '"+commandName()+" zone apply continue' to continue with zone setup",
			rule,
		)
	}

	if executed {
		return nil
	}

	if message, ok := finishMessages[command]; ok {
		step.title()
		step.println(message)

		return nil
	}

	return step.unknownCommand()
}

// finishMessages are what command.finish prints for the commands that need
// no plugin to implement them.
var finishMessages = map[string]string{
	"env-apply-continue":  "Nothing to execute",
	"zone-apply-continue": "Nothing to execute",
	"build-prepare":       "Nothing to prepare",
	"build-release":       "DONE!",
	"init":                "Nothing to initialize",
	"secrets":             "No secrets available",
	"db-deploy":           "No database deployment plugin enabled",
}

// finishesWithoutHandler reports whether command.finish completes command
// when no plugin implements it: an alias that runs other commands, or a
// command with a message of its own.
func finishesWithoutHandler(command string, hasArg func(string) bool) bool {
	switch {
	case command == "develop", command == "db-copy-between":
		return true
	case command == "env-apply" && (hasArg("--start") || hasArg("--init")):
		return true
	}

	_, ok := finishMessages[command]

	return ok
}

func (step nativeStep) unknownCommand() error {
	// The escape codes of the styles stay out of pipes and files.
	step.streams.Stdout = ui.Writer(step.streams.Stdout)

	if step.getenv("taito_orig_command") != " " {
		step.title()
	}

	return step.reportUnknown()
}

// reportUnknown tells that no plugin implements the command, with the
// commands of the reference that come closest.
func (step nativeStep) reportUnknown() error {
	original := step.getenv("taito_orig_command")

	if original == " " {
		step.println("", "Unknown command")
		return ExitStatus(1)
	}

	if strings.HasPrefix(original, "-") {
		// An option in place of the command; never mangle it into words.
		step.println(
			"Unknown option: '"+original+"'. This Taito CLI runtime does not know it.",
			"Put "+commandName()+" options before the command, and run '"+commandName()+" -h' to list them.",
		)

		return ExitStatus(1)
	}

	step.println("Unknown command: '"+strings.ReplaceAll(original, "-", " ")+"'.",
		"No enabled plugin implements it. Check that you are in the right project",
		"directory, and run '"+commandName()+" -h' to list the commands.")

	// Command substitution strips trailing newlines.
	suggestions := func(filter string) string {
		return strings.TrimRight(step.help(filter), "\n")
	}
	help := suggestions(original)

	if help == "" {
		// No help found. Try with only the first letter of the last word.
		last := afterLast(original, "-")
		search := last

		if len(last) > 0 {
			search = last[:1]
		}

		if before, found := beforeLast(original, "-"); found {
			search = before + " " + search
		}

		help = suggestions(search)
	}

	if help == "" {
		// No help found for the command. Try without the last word.
		before, found := beforeLast(original, "-")

		if found {
			help = suggestions(before)
		}
	}

	if help != "" {
		step.println("", "Perhaps you meant one of these:", help)
	}

	return ExitStatus(1)
}
