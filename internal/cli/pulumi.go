package cli

import (
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// pulumiHelp describes what every command of a Pulumi program does the
// same way.
const pulumiHelp = "Every command names the stack, which is the name of the environment unless the program sets\n" +
	"stack, and the backend of the environment as PULUMI_BACKEND_URL: it never uses the stack that was\n" +
	"selected or the backend that was logged in to earlier, and fails when the environment has no\n" +
	"backend. Pulumi does not get the PULUMI_OPTION_ variables of the shell. Pulumi and Node.js run from\n" +
	"this computer, with the dependencies that the package manager of the project installed.\n\n" +
	"Options after -- go to Pulumi for this run, after those of the program, such as --exclude or\n" +
	"--target. Taito refuses the options that it manages, such as --stack, --policy-pack and --yes, and\n" +
	"a word that is neither an option nor the value of the option before it."

// pulumiPolicyHelp tells about the policy packs of a preview and an update.
const pulumiPolicyHelp = "It always checks the policy packs of the program with --policy-pack, by default\n" +
	"@taito/infra-policies, found in the node_modules of the program or of a directory above it. It fails\n" +
	"when a pack is not installed, and --plan shows the option. --image-tag gives the program an image\n" +
	"tag as TAITO_IMAGE_TAG; without it the program gets none, also when the shell has the variable."

// interactive tells whether a person can answer a tool in a terminal.
func (app *App) interactive() bool { return stdinIsTerminal(app.Stdin) }

func (app *App) pulumiCommand() *cobra.Command {
	action := func(use, short, long, example string) *cobra.Command {
		var (
			imageTag string
			yes      bool
		)

		name, _, _ := cutWord(use)
		changes, tagged := name == "up" || name == "destroy", name == "up" || name == "preview"

		return app.command(spec{
			use:     use,
			short:   short,
			long:    long + "\n\n" + pulumiHelp,
			example: example,
			args:    cobra.MinimumNArgs(1),
			targets: pulumiTargets,
			remote:  true,
			flags: func(flags *pflag.FlagSet) {
				if tagged {
					flags.StringVar(&imageTag, "image-tag", "",
						"the image tag that the program gets as TAITO_IMAGE_TAG")
				}

				if changes {
					flags.BoolVar(
						&yes,
						"yes",
						false,
						"do not let Pulumi ask for a confirmation (--yes); required without a terminal",
					)
				}
			},
			steps: func(cmd *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				programs, extra, dashed := splitAtDash(cmd, args)

				if len(programs) != 1 {
					return nil, usageErrorf(
						cmd,
						"%s takes one program; write the options of Pulumi after --",
						cmd.CommandPath(),
					)
				}

				if dashed && len(extra) == 0 {
					return nil, usageErrorf(cmd, "-- needs an option of Pulumi after it")
				}

				if imageTag != "" && !ops.ValidImageTag(imageTag) {
					return nil, usageErrorf(cmd, "invalid deployment image tag %q", imageTag)
				}

				commands, err := ops.Pulumi(config, programs[0], cmd.Name(), ops.PulumiOptions{
					ImageTag:    imageTag,
					Approve:     yes,
					Interactive: app.interactive(),
					Extra:       extra,
				})

				if err == nil {
					err = app.refusePulumiQuestion(cmd, commands)
				}

				if note := ops.PulumiPreviewNote(config, programs[0]); err == nil &&
					cmd.Name() == "preview" && note != "" {
					writeNote(app.Stderr, ui.Warn, "%s", note)
				}

				return commands, err
			},
		})
	}

	return app.group("stack", "Preview, update or read the stack of a configured Pulumi program",
		action(
			"preview PROGRAM [-- OPTION...]",
			"Show the changes that Pulumi would make to a stack",
			"Preview runs pulumi preview --diff for the stack of a program of deployments.pulumi in the\n"+
				"environment. Pulumi runs the program, reads the state and calls its providers, but changes\n"+
				"nothing; --plan only prints the command. "+pulumiPolicyHelp,
			examples(
				rootName+" pulumi stack preview --env dev base",
				"# Preview with the images of a commit",
				rootName+" pulumi stack preview --env dev --image-tag \"$COMMIT_SHA\" app",
			),
		),
		action(
			"up PROGRAM [-- OPTION...]",
			"Update the stack of a Pulumi program",
			"Up runs pulumi up for the stack of a program of deployments.pulumi in the environment. Pulumi\n"+
				"shows its preview and asks for a confirmation unless --yes is given; without a terminal, --yes is\n"+
				"required. With createStack, the stack is created first when it does not exist. "+
				pulumiPolicyHelp,
			examples(
				"# Deploy a program that no pipeline deploys, such as the data and the permissions",
				rootName+" pulumi stack up --env dev base",
				"# The first deployment of a program that has a load balancer",
				rootName+" pulumi stack up --env dev base -- --exclude '**LoadBalancer**'",
				"# Print the pulumi command only",
				rootName+" pulumi stack up --env dev --plan base",
			),
		),
		action(
			"output PROGRAM [-- OPTION...]",
			"Print the outputs of the stack of a Pulumi program",
			"Output runs pulumi stack output for the stack of a program of deployments.pulumi in the\n"+
				"environment. It changes nothing. Secret values print as [secret]: Taito never passes\n"+
				"--show-secrets, and refuses it after --.",
			examples(
				rootName+" pulumi stack output --env dev base",
				"# As JSON",
				rootName+" pulumi stack output --env dev base -- --json",
			),
		),
		action(
			"destroy PROGRAM [-- OPTION...]",
			"Delete the resources of the stack of a Pulumi program",
			"Destroy runs pulumi destroy for the stack of a program of deployments.pulumi in the\n"+
				"environment. Pulumi shows what it deletes and asks for a confirmation unless --yes is given;\n"+
				"without a terminal, --yes is required. Pulumi does not run the program, so it needs no image tag\n"+
				"and checks no policy pack. The stack and its settings file stay. With createStack, the stack is\n"+
				"created first when it does not exist, and removed after its resources with pulumi stack rm\n"+
				"--preserve-config, so that the command also works for an environment that was never deployed.\n"+
				"A destroy of a part of the stack, with --target, --exclude, --exclude-protected or\n"+
				"--preview-only, keeps the stack.",
			examples(
				rootName+" pulumi stack destroy --env pr-12 app",
				"# In a pipeline",
				rootName+" pulumi stack destroy --env pr-12 --yes app",
			),
		),
	)
}

// cutWord returns the first word of text.
func cutWord(text string) (string, string, bool) {
	for index, char := range text {
		if char == ' ' {
			return text[:index], text[index+1:], true
		}
	}

	return text, "", false
}

// refusePulumiQuestion fails before anything runs when a pulumi command
// of commands would ask for a confirmation that nobody can give: without
// a terminal pulumi up and destroy stop unless they have --yes, and an AI
// agent does not answer in a terminal either. A plan tells what the run
// needs, and the plan that Taito makes to ask a person for an approval
// fails, so that no approval is spent on a run that stops here.
func (app *App) refusePulumiQuestion(cmd *cobra.Command, commands []process.Command) error {
	action := ops.PulumiAsks(commands)

	if action == "" {
		return nil
	}

	agent, _ := agentDetected(environ())

	if app.interactive() && !agent {
		return nil
	}

	switch {
	case app.plan && app.nested:
		// The plan of a person at a terminal has no terminal of its own.
		if !app.unanswered && !agent {
			return nil
		}
	case app.plan:
		who := "Without a terminal, nobody can"

		if app.interactive() {
			who = "An AI agent does not"
		}

		writeNote(
			app.Stderr, ui.Warn,
			"%s answer the confirmation of pulumi %s: "+
				"to run this, pass --yes, and plan it with the same options.",
			who, action,
		)

		return nil
	}

	return questionError{
		usageErrorf(
			cmd,
			"pulumi %s asks for a confirmation, which needs a person at a terminal: pass --yes",
			action,
		),
	}
}
