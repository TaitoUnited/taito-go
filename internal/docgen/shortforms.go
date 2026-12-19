package docgen

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/shortform"
)

// AnnotationShort holds the aliases (short forms) of a command, one per
// line.
const AnnotationShort = "taito/short"

// shortFormsPage is the file name of the reference page of the command
// aliases, without its extension.
const shortFormsPage = "command-aliases"

// aliasImport imports the box of a command and its aliases into a page.
const aliasImport = "import CommandAlias from '@components/CommandAlias.astro';\n\n"

// jsValue writes value as a JavaScript expression for an MDX attribute.
func jsValue(value any) string {
	var text strings.Builder

	encoder := json.NewEncoder(&text)
	encoder.SetEscapeHTML(false)

	if err := encoder.Encode(value); err != nil {
		panic(err)
	}

	return strings.TrimSpace(text.String())
}

// fullCommand is the usage of cmd with the options that its aliases stand
// for: --env for the environment of the address, and the options of the
// first alias. plain tells that it has no option that the command works
// without, so that it is the usage of the command too.
func fullCommand(cmd *cobra.Command) (text string, plain bool) {
	command := strings.TrimPrefix(commandPath(cmd), rootName+" ")
	words := []string{rootName, command}
	plain = true

	environment := "[--env ENV]"

	var options []string

	if forms := shortform.Of(command); len(forms) > 0 {
		form := forms[0]
		run := form.Runs[slices.IndexFunc(form.Runs, func(run shortform.Run) bool {
			return run.Command == command
		})]

		words = append(words, run.Options...)
		plain = len(run.Options) == 0

		if form.NeedsEnvironment {
			environment = "--env ENV"
		}

		arguments := strings.Fields(form.Arguments)

		for index, option := range run.ArgumentOptions {
			if index >= len(arguments) {
				break
			}

			name := strings.Trim(arguments[index], "[]")

			if name == arguments[index] {
				options = append(options, option+" "+name)
			} else {
				options = append(options, "["+option+" "+name+"]")
			}
		}
	}

	if cmd.Annotations[AnnotationRemote] != "" {
		environment = "--env ENV"
	}

	words = append(append(words, environment), options...)

	if _, arguments, ok := strings.Cut(cmd.Use, " "); ok {
		words = append(words, arguments)
	}

	return strings.Join(words, " "), plain
}

// documented returns the documented command with the words, or nil.
func documented(root *cobra.Command, words string) *cobra.Command {
	index := slices.IndexFunc(commands(root), func(cmd *cobra.Command) bool {
		return strings.TrimPrefix(commandPath(cmd), rootName+" ") == words
	})

	if index < 0 {
		return nil
	}

	return commands(root)[index]
}

// commandLink links the long form of a Run to its reference.
func commandLink(cmd *cobra.Command, run shortform.Run) string {
	text := strings.Join(slices.Concat([]string{rootName, run.Command}, run.Options), " ")

	return fmt.Sprintf(
		"[`%s`](%sreference/cli/%s/#%s)",
		text,
		SiteBase,
		pageOf(cmd),
		slug(commandPath(cmd)),
	)
}

// expansion shows what a Run of a form expands to, with every part of
// the form in place.
func expansion(form shortform.Form, run shortform.Run, cmd *cobra.Command) string {
	words := slices.Concat([]string{rootName, run.Command}, run.Options, []string{"--env", "ENV"})
	arguments := strings.Fields(form.Arguments)

	for _, option := range run.ArgumentOptions {
		if len(arguments) > 0 {
			words = append(words, option, strings.Trim(arguments[0], "[]"))
			arguments = arguments[1:]
		}
	}

	// A command without a target of its own has none in the expansion.
	if _, argument, _ := strings.Cut(cmd.Use, " "); form.Target != "" && argument != "" {
		words = append(words, form.Target)
	}

	return strings.Join(slices.Concat(words, arguments), " ")
}

// shortForms writes the reference page of the short forms from the table
// of internal/shortform and the commands of root.
func shortForms(root *cobra.Command) string {
	var p page

	p.frontMatter(
		"Command aliases",
		"Every alias of a "+rootName+" command, such as restart:server:dev, with the command that it stands for.",
		2,
	)
	p.paragraph(
		"A command alias is a short way to write a command, with the target and the environment in it: `" +
			rootName + " restart:server:dev` " +
			"instead of `" + rootName + " kubernetes restart --env dev server`. It is shorthand and nothing more. " +
			"Taito expands it to the command in the right column and runs that command, so both behave the same, " +
			"take the same options and print the same errors.",
	)
	p.code("text", rootName+" "+shortform.Grammar)
	p.heading("The address")

	for _, item := range []string{
		"**`WORDS`** are the words of an alias of the tables below, of any command of this reference, or the name of a task of the project.",
		"**`ENV`** is a part of the address that names an environment: one that `taito.yaml` defines, one that a pattern such as `pr-*` matches, or `local`.",
		"**`TARGET`** is any other part: a name under `compose.targets`, `kubernetes.targets`, `cloudRun.targets`, `databases` and so on, as the command takes it.",
		"Both parts are optional. Write the target first: `restart:server:dev`. The other order works too, since the names tell which is which.",
		"Without a target, a command that takes an optional one acts on all of them, as `" + rootName + " restart:prod` restarts every Cloud Run service.",
		"Without an environment the command runs in `local`. An alias whose command needs `--env` needs the environment too.",
		"The words of an alias may be joined with a hyphen: `db-deploy:dev` is `db deploy:dev`. Scripts use it to keep a command in one word.",
		"Only the command words are read. Everything after them is passed to the command as it is, so arguments keep their colons: " +
			"`" + rootName + " forward:server:dev 9000:8080`, `" + rootName + " exec:server:dev curl http://localhost:8080`.",
	} {
		p.WriteString("- " + item + "\n")
	}

	p.WriteString("\n")
	p.markdown(
		"An address part that names both an environment and a target is refused with exit status 2, and the message shows the full command of " +
			"both readings. [`" + rootName + " config validate`](" + SiteBase + "reference/cli/config/#" + rootName + "-config-validate) " +
			"refuses a Compose, Kubernetes or Cloud Run target and a database that is named like an environment, so that this does not happen.",
	)
	p.markdown(
		"`--env` and an environment in the address together are refused too: select the environment once. " +
			"With `--plan` or `--verbose`, Taito prints the command that an alias stands for before it runs.",
	)

	var pending [][]string

	for _, group := range shortform.Groups {
		var rows [][]string

		for _, form := range shortform.InGroup(group) {
			for _, run := range form.Runs {
				cmd := documented(root, run.Command)

				if cmd == nil {
					pending = append(pending, []string{
						codeCell(rootName + " " + form.Synopsis()), cell(run.On.Label()),
					})

					continue
				}

				where := cell(run.On.Label())

				if len(form.Runs) == 1 && run.On == shortform.Any {
					where = "-"
				}

				_, argument, _ := strings.Cut(cmd.Use, " ")

				rows = append(rows, []string{
					codeCell(rootName + " " + form.SynopsisOf(argument != "")),
					codeCell(expansion(form, run, cmd)),
					where,
					commandLink(cmd, shortform.Run{Command: run.Command}),
				})
			}
		}

		p.heading(group)
		p.table([]string{"Alias", "Runs", "Where", "Command"}, rows)

		switch group {
		case "Containers":
			p.markdown(
				"**Where** tells which command an alias runs. Without an environment, and in an environment with `compose.host`, " +
					"it is the Docker Compose command. In another environment it is the command of the platform that has the target: " +
					"`kubernetes` first, then `cloudRun`.",
			)
		case "Databases":
			p.markdown(
				"The database may be left out when the project has one: `" + rootName + " db connect:dev`. With several, name it: " +
					"`" + rootName + " db connect:reports:dev`.",
			)
		case "Environments and deployment":
			p.markdown(
				"The workflow of `deploy` may be left out when `deployments.workflows` has one. `TAG` becomes `--image-tag`.",
			)
		case "Secrets":
			p.markdown(
				"The secret aliases take the name of a secret as their argument.",
			)
		case "Links and configuration":
			p.markdown(
				"`open` has its address after the name of the link: `" + rootName + " open app:dev`.",
			)
		}
	}

	p.heading("Commands and tasks")
	p.table([]string{"Alias", "Runs"}, [][]string{
		{
			codeCell(rootName + " " + shortform.CommandSynopsis),
			cell(
				"`" + rootName + " COMMAND --env ENV TARGET ARG ...`, for every command of this reference: `" +
					rootName + " database connect:main:dev`, `" + rootName + " config explain:dev`",
			),
		},
		{
			codeCell(rootName + " " + shortform.TaskSynopsis),
			cell(
				"`" + rootName + " task run --env ENV TASK ARG ...`, for a task of the project. With a target, the task " +
					"`TASK-TARGET` when the project has one, and otherwise `TASK` with `TARGET` as its first argument",
			),
		},
	})
	p.markdown(
		"A command wins over an alias of the same name, and an alias over a task: run a task that an alias hides with " +
			"[`" + rootName + " task run`](" + SiteBase + "reference/cli/task/#" + rootName + "-task-run).",
	)

	if len(pending) > 0 {
		p.heading("Not available yet")
		p.paragraph("These aliases have no command yet.")
		p.table([]string{"Alias", "Where"}, pending)
	}

	p.heading("Commands of Taito CLI (Bash) that are gone")
	p.paragraph(
		"These commands of the Bash version have no command in this version. They fail with what to do instead, " +
			"unless the project has a task of that name.",
	)

	var retired [][]string

	for _, command := range shortform.RetiredCommands {
		// A form whose command exists by now is no longer gone.
		if form, found := shortform.Find(shortform.Key(strings.Fields(command.Name))); found &&
			slices.ContainsFunc(form.Runs, func(run shortform.Run) bool {
				return documented(root, run.Command) != nil
			}) {
			continue
		}

		retired = append(retired, []string{
			codeCell(rootName + " " + command.Name), cell(sentence(command.Instead)),
		})
	}

	p.table([]string{"Command", "Instead"}, retired)
	p.heading("In scripts")
	p.markdown(
		"Use the full command in scripts, CI/CD workflows and documentation, and the alias at the prompt. " +
			"The full command does not depend on the names of the project: `" + rootName + " kubernetes restart --env dev server` " +
			"means the same after someone adds an environment or a target, and fails with a clear message when the target is gone, " +
			"while the meaning of `restart:server:dev` comes from what `taito.yaml` defines when it runs. The full command is also " +
			"what `--plan`, `--verbose` and error messages show, so a log reads the same as the script.",
	)
	p.related([]link{
		{"Command-line basics", "start/command-line-basics/"},
		{"Core commands", "start/core-commands/"},
		{"Targets", "concepts/targets/"},
		{"Environments and overrides", "concepts/environments/"},
	})

	return p.String()
}

// sentence starts text with a capital letter and ends it with a period.
func sentence(text string) string {
	if text == "" {
		return ""
	}

	return strings.ToUpper(text[:1]) + text[1:] + "."
}
