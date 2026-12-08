package bridge

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// linkHelp lists the configured links as open and link commands.
func linkHelp(getenv func(string) string) string {
	links := parseLinks(getenv)

	var out strings.Builder

	out.WriteString("PROJECT: LINKS\n\n")

	for _, verb := range []string{"open", "link"} {
		for _, l := range links {
			fmt.Fprintf(&out, "  %s %s\n    %s\n\n", verb, strings.ReplaceAll(l.Prototype, "-", " "), l.Description)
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

	out.WriteString("QUICK EXAMPLES\n\n")

	if data, err := os.ReadFile(filepath.Join(step.getenv("taito_cli_path"), "help.txt")); err == nil {
		examples := false

		for line := range strings.Lines(string(data)) {
			text := strings.TrimSuffix(line, "\n")

			if strings.HasPrefix(text, "QUICK EXAMPLES") {
				examples = true
			}

			if strings.HasPrefix(text, "OPTIONS") {
				examples = false
			}

			if examples && strings.HasPrefix(text, "    "+prefix) {
				out.WriteString(text[2:] + "\n")
			}
		}
	}

	out.WriteString("\nCOMMANDS\n\n")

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

	out.WriteString(separatorLine.ReplaceAllString(commands.String(), ""))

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
	if err := step.require("taito_plugin_path", "taito_command", "taito_orig_command", "taito_env"); err != nil {
		return err
	}

	command := step.getenv("taito_command")
	env := step.getenv("taito_env")
	targetEnv := step.getenv("taito_target_env")
	options := step.getenv("taito_options")
	root := singleQuote(step.getenv("taito_command_root_context"))

	executed := step.getenv("taito_hook_command_executed") == "true" || step.getenv("taito_commands_only_chain") != ""

	// Aliases run additional commands after this one.
	after := ""

	switch {
	case command == "develop":
		after = fmt.Sprintf(`
    export taito_command_root_context=%s
    export taito_command_context='env apply'
    taito %s %s --clean --start --init`, root, options, process.Quote("env-apply:"+env))
	case command == "env-apply" && step.hasArg("--start"):
		after = fmt.Sprintf(`
      export taito_command_root_context=%s
      export taito_command_context='start'
      taito %s %s --restart`, root, options, process.Quote("start:"+env))

		if step.hasArg("--init") {
			after += " --init"
		}
	case command == "env-apply" && step.hasArg("--init"):
		after = fmt.Sprintf(`
      export taito_command_root_context=%s
      export taito_command_context='init'
      taito %s %s`, root, options, process.Quote("init:"+env))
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
		after = fmt.Sprintf(`
    trap %[10]s EXIT
    echo
    export taito_command_root_context=%[1]s
    export taito_command_context='db dump'
    echo -e '%[2]sdb dump%[3]s Dumping database'
    taito %[4]s %[5]s %[6]s %[7]s
    echo
    export taito_command_root_context=%[1]s
    export taito_command_context='db recreate'
    echo -e '%[2]sdb recreate%[3]s Recreating database'
    taito %[4]s %[8]s %[7]s
    echo
    export taito_command_root_context=%[1]s
    export taito_command_context='db import'
    echo -e '%[2]sdb import%[3]s Importing database'
    taito %[4]s %[9]s %[6]s %[7]s
  `, root, h1s, h1e, options, process.Quote("db-dump:"+targetEnv), process.Quote(dump), process.QuoteArgs(step.args[:min(1, len(step.args))]),
			process.Quote("db-recreate:"+destination), process.Quote("db-import:"+destination), process.Quote("rm -f "+process.Quote(dump)))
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
		step.println(rule, "Run 'taito env apply continue:"+targetEnv+"' to continue with database setup", rule)
	case command == "zone-apply":
		step.title()
		step.println(rule, "Run 'taito zone apply continue' to continue with zone setup", rule)
	}

	if executed {
		return nil
	}

	defaults := map[string]string{
		"env-apply-continue":  "Nothing to execute",
		"zone-apply-continue": "Nothing to execute",
		"build-prepare":       "Nothing to prepare",
		"build-release":       "DONE!",
		"init":                "Nothing to initialize",
		"secrets":             "No secrets available",
		"db-deploy":           "No database deployment plugin enabled",
	}

	if message, ok := defaults[command]; ok {
		step.title()
		step.println(message)

		return nil
	}

	return step.unknownCommand()
}

func (step nativeStep) unknownCommand() error {
	original := step.getenv("taito_orig_command")

	if original == " " {
		step.println("", "Unknown command")
		return ExitStatus(1)
	}

	step.title()

	if strings.HasPrefix(original, "-") {
		// An option in place of the command; never mangle it into words.
		step.println("Unknown option: '"+original+"'. This Taito CLI runtime does not know it.",
			"Put taito options before the command, and run 'taito -h' to list them.")

		return ExitStatus(1)
	}

	name := strings.ReplaceAll(original, "-", " ")

	if step.getenv("taito_target_env") == "local" && step.getenv("taito_target") == "" {
		step.println("Unknown command: '"+name+"'. If the command includes arguments,",
			"try to add colon before the arguments e.g. 'taito db add: article'.")
	} else {
		step.println("Unknown command: '" + name + "'.")
	}

	step.println("",
		"Perhaps one of the following commands is the one you meant to run. You",
		"may get this error also if you execute the command in a wrong directory,",
		"and therefore there are no plugins enabled that implement the command in",
		"question. Run 'taito -h' to get more help.")

	// Command substitution strips trailing newlines.
	suggestions := func(filter string) string {
		return strings.TrimRight(step.help(filter), "\n")
	}
	help := suggestions(original)

	if len(help) <= 5 {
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

	if len(help) <= 5 {
		// No help found for the command. Try without the last word.
		before, _ := beforeLast(original, "-")
		help = suggestions(before)
	}

	step.println(help)

	return ExitStatus(1)
}
