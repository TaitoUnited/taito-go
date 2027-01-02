package docgen

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// Annotations that the cli package sets on its commands.
const (
	AnnotationNative = "taito/native"
	AnnotationPlan   = "taito/plan"
	AnnotationJSON   = "taito/json"
	// AnnotationForwards marks commands that pass the arguments after
	// their first one on to another tool.
	AnnotationForwards = "taito/forwards"
	// AnnotationRemote marks commands that always reach a remote
	// environment, and so need --env.
	AnnotationRemote = "taito/remote"
	// AnnotationHooks marks commands that run the hooks of plugins.
	AnnotationHooks = "taito/hooks"
	// AnnotationEffect holds what a command changes: read, local, change,
	// destructive or secrets.
	AnnotationEffect = "taito/effect"
)

// link is a link to another page of the site, by root-relative path.
type link struct{ title, path string }

// cliPage groups top-level commands on one reference page.
type cliPage struct {
	file, title, description string
	commands                 []string
	// intro follows the description: Markdown with links, what the
	// commands have in common.
	intro   string
	related []link
}

var cliPages = []cliPage{
	{
		file:        "doctor",
		title:       rootName + " doctor",
		commands:    []string{"doctor"},
		description: "Check that taito.yaml loads and that the tools the project needs are installed.",
		intro: "Run `" + rootName + " doctor` after installing Taito, when a command fails because a tool is missing, " +
			"and with `--strict` in CI/CD to fail early.",
		related: []link{
			{"Installation", "start/installation/"},
			{"Containers and tools", "concepts/containers-and-tools/"},
			{"Troubleshooting", "guides/troubleshooting/"},
		},
	},
	{
		file:        "config",
		title:       rootName + " config",
		commands:    []string{"config"},
		description: "Validate and explain taito.yaml, and convert a taito-config.sh of Taito CLI (Bash) to it.",
		intro: "`validate` and `explain` read `taito.yaml` and change nothing. " +
			"`migrate` converts a project of Taito CLI (Bash), with its `taito-config.sh`, to `taito.yaml`.",
		related: []link{
			{"Validate and explain configuration", "guides/configure/validate-and-explain/"},
			{"Write taito.yaml", "guides/configure/write-taito-yaml/"},
			{"Migrate from the Bash version", "legacy/migrate/"},
			{"taito.yaml reference", "reference/config/"},
		},
	},
	{
		file:        "task",
		title:       rootName + " task",
		commands:    []string{"task"},
		description: "List and run the project tasks of taito.yaml and the tasks that plugins add.",
		intro: "Tasks are project commands, such as linting or loading test data, that the `tasks` section of " +
			"`taito.yaml` or a plugin defines. Environments can override them, so use `--env` for the tasks of an environment.",
		related: []link{
			{"Project tasks", "extend/tasks/"},
			{"tasks reference", "reference/config/tasks/"},
		},
	},
	{
		file:        "compose",
		title:       rootName + " compose",
		commands:    []string{"compose"},
		description: "Start, stop and inspect the Docker Compose services of a project during local development.",
		intro: "The commands run `docker compose` from the project root, with the project name and files of the " +
			"`compose` section of `taito.yaml`. `SERVICE` is a target of `compose.targets` or a Compose service name. " +
			"`--index` selects a replica of a service, starting at zero.",
		related: []link{
			{"Start, stop and restart", "guides/local-development/start-and-stop/"},
			{"Logs, shell and exec", "guides/local-development/logs-shell-exec/"},
			{"Copy files to and from containers", "guides/local-development/copy-files/"},
			{"Recreate and clean up", "guides/local-development/recreate-and-clean-up/"},
			{"compose reference", "reference/config/compose/"},
		},
	},
	{
		file:        "kubernetes",
		title:       rootName + " kubernetes",
		commands:    []string{"kubernetes"},
		description: "Inspect and troubleshoot the Kubernetes workloads of an environment: status, logs, shells, port forwarding and scaling.",
		intro: "The commands run `kubectl` with the context and namespace of the `kubernetes` section of `taito.yaml`, " +
			"so they usually need `--env`. `TARGET` is a target of `kubernetes.targets`; `show`, `edit`, `scale` and `wait` " +
			"also need its `controller`.",
		related: []link{
			{"Kubernetes operations", "guides/deploy/kubernetes/"},
			{"Targets", "concepts/targets/"},
			{"kubernetes reference", "reference/config/kubernetes/"},
		},
	},
	{
		file:        "cloud-run",
		title:       rootName + " cloud-run",
		commands:    []string{"cloud-run"},
		description: "Check, restart and follow the Google Cloud Run services of an environment, and open a shell in them.",
		intro: "The commands run `gcloud` with the project and region of the `cloudRun` section of `taito.yaml`, " +
			"so they usually need `--env`. `TARGET` is a target of `cloudRun.targets`.",
		related: []link{
			{"Cloud Run services", "guides/deploy/cloud-run/"},
			{"Google Cloud Run", "providers/google-cloud-run/"},
			{"cloudRun reference", "reference/config/cloud-run/"},
		},
	},
	{
		file:        "database",
		title:       rootName + " database",
		commands:    []string{"database"},
		description: "Connect to, dump, import, create, drop, migrate and proxy the databases of taito.yaml.",
		intro: "`TARGET` is a database of the `databases` section of `taito.yaml`. The commands run the PostgreSQL or MySQL " +
			"client tools on your computer and connect to the `host` and `port` of the database as its `user`; " +
			"for a remote database they start its `cloudSQL`, `kubernetes` or `ssh` proxy when it is not running. Commands that replace or remove data ask for " +
			"confirmation unless `--yes` is given.",
		related: []link{
			{"Connect and proxy", "guides/databases/connect/"},
			{"Dump, import and restore", "guides/databases/dump-import-restore/"},
			{"Create, drop and recreate", "guides/databases/create-drop-recreate/"},
			{"Schema migrations", "guides/databases/migrations/"},
			{"databases reference", "reference/config/databases/"},
		},
	},
	{
		file:        "secret",
		title:       rootName + " secret",
		commands:    []string{"secret"},
		description: "Read and write the secrets of taito.yaml directly in Google Secret Manager or Kubernetes.",
		intro: "`TARGET` is a secret of the `secrets` section of `taito.yaml`. The commands go directly to the store " +
			"that the secret names, with `gcloud` or `kubectl` and your own credentials.",
		related: []link{
			{"Read and write secrets", "guides/secrets/read-and-write/"},
			{"Secrets model", "concepts/secrets/"},
			{"secrets reference", "reference/config/secrets/"},
		},
	},
	{
		file:        "image",
		title:       rootName + " image",
		commands:    []string{"image"},
		description: "Build container images with Docker Bake, promote them between registries and load image archives.",
		intro: "`TARGET` is an image of the `images` section of `taito.yaml`. The commands run `docker buildx` or " +
			"`docker load` on your computer.",
		related: []link{
			{"Build and bake images", "guides/build-and-release/build-images/"},
			{"Promote images between environments", "guides/build-and-release/promote-images/"},
			{"Load images", "guides/build-and-release/load-images/"},
			{"images reference", "reference/config/images/"},
		},
	},
	{
		file:        "deploy",
		title:       rootName + " deploy",
		commands:    []string{"deploy"},
		description: "Run a deployment workflow: its Terraform modules, Helm releases, Docker Compose steps and tasks, in order.",
		intro: "`" + rootName + " deploy` runs a workflow of `deployments.workflows`. To run one Terraform module or " +
			"one Helm release of the `deployments` section on its own, use [`" + rootName + " terraform`](" +
			SiteBase + "reference/cli/terraform/) and [`" + rootName + " helm`](" + SiteBase + "reference/cli/helm/). " +
			"A deployment changes remote infrastructure: give `--env`, and check the commands with `--plan` first.",
		related: []link{
			{rootName + " terraform", "reference/cli/terraform/"},
			{rootName + " helm", "reference/cli/helm/"},
			{"Deployment workflows", "guides/deploy/workflows/"},
			{"deployments reference", "reference/config/deployments/"},
		},
	},
	{
		file:        "pulumi",
		title:       rootName + " pulumi",
		commands:    []string{"pulumi"},
		description: "Preview, update, read and destroy the stack of one Pulumi program of the deployments section.",
		intro: "`" + rootName + " pulumi stack` runs one program of `deployments.pulumi` on its own, for the stack and " +
			"the backend of the environment, and with the policy packs of the program in every preview and " +
			"update. [`" + rootName + " deploy`](" + SiteBase + "reference/cli/deploy/) runs the programs of a " +
			"workflow in order. The commands act on remote infrastructure: give `--env`, and check the " +
			"changes with `preview` first. Pulumi support is experimental: it is not verified against a " +
			"real cloud project yet.",
		related: []link{
			{rootName + " deploy", "reference/cli/deploy/"},
			{"Pulumi programs", "guides/deploy/pulumi/"},
			{"deployments reference", "reference/config/deployments/"},
		},
	},
	{
		file:        "terraform",
		title:       rootName + " terraform",
		commands:    []string{"terraform"},
		description: "Plan and apply one Terraform module of the deployments section.",
		intro: "`" + rootName + " terraform module` runs one module of `deployments.terraform` on its own, with the " +
			"backend, variables and credentials that `taito.yaml` gives it. [`" + rootName + " deploy`](" + SiteBase +
			"reference/cli/deploy/) runs the modules of a workflow in order. The commands change remote " +
			"infrastructure: give `--env`, and check the changes with `plan` first.",
		related: []link{
			{rootName + " deploy", "reference/cli/deploy/"},
			{"Terraform modules", "guides/deploy/terraform/"},
			{"Deployment workflows", "guides/deploy/workflows/"},
			{"deployments reference", "reference/config/deployments/"},
		},
	},
	{
		file:        "helm",
		title:       rootName + " helm",
		commands:    []string{"helm"},
		description: "Install, upgrade and roll back one Helm release of the deployments section, and list its revisions.",
		intro: "`" + rootName + " helm` runs one release of `deployments.helm` on its own, with the chart, values and " +
			"cluster that `taito.yaml` gives it. [`" + rootName + " deploy`](" + SiteBase + "reference/cli/deploy/) " +
			"runs the releases of a workflow in order. The commands change a remote cluster: give `--env`, and check " +
			"the commands with `--plan` first.",
		related: []link{
			{rootName + " deploy", "reference/cli/deploy/"},
			{"Helm releases", "guides/deploy/helm/"},
			{"Deployment workflows", "guides/deploy/workflows/"},
			{"deployments reference", "reference/config/deployments/"},
		},
	},
	{
		file:        "auth",
		title:       rootName + " auth",
		commands:    []string{"auth"},
		description: "Sign in to the cloud, the cluster and the registries of an environment with the provider's own tools.",
		intro: "`" + rootName + " auth --env dev` runs the sign-in commands of `gcloud`, `aws`, `az` and `docker` for what the " +
			"environment has in `taito.yaml`, and skips what is in order. Taito stores no credentials.",
		related: []link{
			{"Sign in to an environment", "guides/environments/sign-in/"},
			{"Containers and tools", "concepts/containers-and-tools/"},
			{"Secrets and registries in CI", "guides/ci-cd/secrets-and-registries/"},
		},
	},
	{
		file:        "promote",
		title:       rootName + " promote",
		commands:    []string{"promote"},
		description: "Promote the Git branch of one environment to the branch of the next, after checks and a review.",
		intro: "`" + rootName + " promote --env prod` is for a project whose CI/CD deploys an environment when its branch " +
			"gets commits. It checks that the branch of `promote.from` can be promoted, shows what would change, asks for " +
			"confirmation and moves the branch, so that the pipeline deploys it. The checks of GitHub Actions are " +
			"experimental.",
		related: []link{
			{
				"Promote a branch to the next environment",
				"guides/build-and-release/promote-branches/",
			},
			{"promote reference", "reference/config/promote/"},
			{"branch reference", "reference/config/branch/"},
			{"Promote images between environments", "guides/build-and-release/promote-images/"},
		},
	},
	{
		file:        "environment",
		title:       rootName + " environment",
		commands:    []string{"environment"},
		description: "Create, inspect and remove environments with the workflows that deployments.lifecycle names.",
		intro: "Each command runs the workflow that `deployments.lifecycle` maps it to, with the settings of the " +
			"environment that `--env` selects: `" + rootName + " environment apply --env dev` runs the `apply` workflow for `dev`. " +
			"See [`" + rootName + " deploy`](" + SiteBase + "reference/cli/deploy/#" + rootName + "-deploy) to run any workflow by name.",
		related: []link{
			{"Create an environment", "guides/environments/create/"},
			{"Inspect outputs and info", "guides/environments/inspect/"},
			{"Destroy an environment", "guides/environments/destroy/"},
			{"Environments and overrides", "concepts/environments/"},
		},
	},
	{
		file:        "zone",
		title:       rootName + " zone",
		commands:    []string{"zone"},
		description: "Apply, check and destroy the shared infrastructure of a zone with the workflows that deployments.lifecycle names.",
		intro: "Run the commands in a zone directory, whose `taito.yaml` has a `zone` section. Each runs the workflow that " +
			"`deployments.lifecycle` maps it to, with the settings of `taito.yaml` as they are: a zone has no environments, " +
			"so the commands take no `--env`.",
		related: []link{
			{"Create a zone", "guides/zones/create/"},
			{"Maintain and upgrade a zone", "guides/zones/maintain/"},
			{"Infrastructure zones", "concepts/zones/"},
			{"zone reference", "reference/config/zone/"},
		},
	},
	{
		file:        "links",
		title:       rootName + " links and open",
		commands:    []string{"links", "open", "wait"},
		description: "List the links of a project, such as its application and dashboards, and open them in the browser.",
		intro: "Links are URLs of a project that the `links` section of `taito.yaml` names. Environments override them, " +
			"so use `--env` for the links of a remote environment.",
		related: []link{
			{"Project links", "guides/links-and-tools/links/"},
			{"links reference", "reference/config/links/"},
		},
	},
	{
		file:        "random",
		title:       rootName + " random",
		commands:    []string{"random"},
		description: "Print a random string, passphrase or UUID from a cryptographically secure source.",
		intro: "`" + rootName + " random` works anywhere, without a project, and stores nothing. To make a random " +
			"value and store it as a secret, use `" + rootName + " secret generate`.",
		related: []link{
			{"Generate and rotate secrets", "guides/secrets/generated-secrets/"},
			{rootName + " secret", "reference/cli/secret/"},
		},
	},
	{
		file:        "upgrade",
		title:       rootName + " upgrade",
		commands:    []string{"upgrade"},
		description: "Install the latest release of Taito Go, or one version, and make it the " + rootName + " on PATH.",
		intro: "`" + rootName + " upgrade` works anywhere, without a project, for a `" + rootName +
			"` that was installed from a release.",
		related: []link{
			{"Installation", "start/installation/"},
			{rootName + " version", "reference/cli/version/"},
		},
	},
	{
		file:        "agent",
		title:       rootName + " agent",
		commands:    []string{"agent"},
		description: "Set a project up for AI agents, and ask what the policy for agents says of a command line.",
		intro: "Use `" + rootName + " agent init` once in a project that agents work on, and `" + rootName + " agent check` " +
			"to see what the policy says of a command before an agent runs it.",
		related: []link{
			{"Limit what an agent may change", "ai/agent-policy/"},
			{"What commands change", "ai/command-effects/"},
			{"`agents` in taito.yaml", "reference/config/agents/"},
		},
	},
	{
		file:        "approve",
		title:       rootName + " approve",
		commands:    []string{"approve"},
		description: "Approve the plan of a command that an AI agent wants to run and the policy makes a person approve.",
		intro: "Run `" + rootName + " approve` in your own terminal when an agent asks you to approve a plan. " +
			"In Claude Code with the hook of `" + rootName + " agent init` you approve in its permission prompt instead.",
		related: []link{
			{"Limit what an agent may change", "ai/agent-policy/"},
			{"`" + rootName + " agent`", "reference/cli/agent/"},
		},
	},
	{
		file:        "commands",
		title:       rootName + " commands",
		commands:    []string{"commands"},
		description: "List every command with what it changes, as a table or as JSON for scripts and AI agents.",
		intro: "Use `" + rootName + " commands` to see which commands only read and which change or remove " +
			"something, and `--output json` to give an AI agent or a script the whole command tree.",
		related: []link{
			{"AI agents", "ai/overview/"},
			{"What commands change", "ai/command-effects/"},
			{"Exit codes and errors", "reference/exit-codes/"},
		},
	},
	{
		file:        "version",
		title:       rootName + " version",
		commands:    []string{"version"},
		description: "Print the version of Taito Go and the release notes of the installed version.",
		intro:       "`" + rootName + " version` works anywhere, without a project.",
		related: []link{
			{"Installation", "start/installation/"},
			{"Command-line basics", "start/command-line-basics/"},
		},
	},
	{
		file:        "extension",
		title:       rootName + " extension",
		commands:    []string{"extension"},
		description: "Fetch remote plugins, draft manifests for plugins of Taito CLI (Bash) and test plugin steps.",
		intro: "Use `fetch` to fill the plugin cache ahead of time, such as in a CI/CD image, and `migrate` and `run` " +
			"when you write or convert a plugin.",
		related: []link{
			{"Remote plugins", "extend/remote-plugins/"},
			{"Writing a plugin", "extend/plugins/"},
			{"Testing a plugin", "extend/testing-plugins/"},
			{"taito-plugin.yaml reference", "reference/config/plugin-manifest/"},
		},
	},
	{
		file:        "ext",
		title:       rootName + " ext",
		commands:    []string{"ext"},
		description: "Helper commands that plugin steps call to print messages, ask questions, read secrets and reach databases.",
		intro: "The steps of plugins call these commands from their scripts, in any language. `" + rootName + " ext secret` and " +
			"`" + rootName + " ext database` read the step context that Taito passes to the step in `TAITO_CONTEXT`, so they work " +
			"only inside a running step.",
		related: []link{
			{"Extension SDK and helper commands", "extend/sdk/"},
			{"Writing a plugin", "extend/plugins/"},
		},
	},
}

// rootName is the command that runs Taito Go.
const rootName = cliname.Command

// commandPath is the path of cmd as users type it, with rootName as the
// program name.
func commandPath(cmd *cobra.Command) string {
	return rootName + strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name())
}

// synopsis is the command path with its argument synopsis.
func synopsis(cmd *cobra.Command) string {
	if _, arguments, ok := strings.Cut(cmd.Use, " "); ok {
		return commandPath(cmd) + " " + arguments
	}

	return commandPath(cmd)
}

// commands lists the documented commands: the native leaf commands that
// are not hidden, in tree order. Hidden groups without native commands of
// their own, such as config, only group them.
func commands(root *cobra.Command) []*cobra.Command {
	var list []*cobra.Command
	var walk func(*cobra.Command)

	walk = func(cmd *cobra.Command) {
		for _, child := range cmd.Commands() {
			native := child.Annotations[AnnotationNative] != ""

			switch {
			case child.Hidden && native:
			case native && !child.HasSubCommands():
				list = append(list, child)
			default:
				walk(child)
			}
		}
	}
	walk(root)

	return list
}

// group is the top-level command of a documented command.
func group(cmd *cobra.Command) string {
	name, _, _ := strings.Cut(strings.TrimPrefix(commandPath(cmd), rootName+" "), " ")
	return name
}

// cliReference returns the CLI reference pages by file name.
func cliReference(root *cobra.Command) (map[string]string, error) {
	pages := map[string]string{}
	byGroup := map[string][]*cobra.Command{}

	for _, cmd := range commands(root) {
		byGroup[group(cmd)] = append(byGroup[group(cmd)], cmd)
	}

	for _, entry := range cliPages {
		for _, name := range entry.commands {
			delete(byGroup, name)
		}
	}

	for name := range byGroup {
		return nil, fmt.Errorf(
			"command %q has no reference page: add it to cliPages in internal/docgen",
			name,
		)
	}

	var index page

	index.frontMatterLabel(
		"CLI commands",
		"Every command of the taito CLI, grouped by what it works on, with links to its reference.",
		"Overview",
		0,
	)
	index.paragraph(
		"These pages describe every command of `taito`, the Taito Go command. Each command has its synopsis, " +
			"what it does and changes, its arguments and options, and examples. Run `" + rootName + " COMMAND --help` for the same help in the terminal.",
	)
	index.heading("Reading the synopsis")
	index.bullets([]string{
		"Words in capitals, such as `TARGET`, are arguments: usually the name of an entry of `taito.yaml`, such as a database or a Kubernetes target.",
		"Arguments in brackets, such as `[INDEX]`, are optional, and `...` means that the argument can repeat.",
		"Every command also takes the [global options](" + SiteBase + "reference/cli/global-options/), such as `--env`. " +
			"Put them after the command words: `" + rootName + " database connect --env dev database`.",
		"Commands that pass arguments on to another tool, such as `" + rootName + " task run`, read " + rootName + " options only before their first argument.",
	})
	index.heading("Preview and JSON output")
	index.markdown(
		"The **Supports** column of the tables below tells which commands support `--plan` (plan), which prints " +
			"the commands or changes without running them, and `--output json` (JSON). A plan also has a JSON form. " +
			"Other commands reject these options with exit status 2.",
	)

	// The sidebar lists the pages by title, so that a command is found by
	// its name. The index keeps the order of cliPages, which is by use.
	titles := make([]string, len(cliPages))

	for index, entry := range cliPages {
		titles[index] = entry.title
	}

	slices.Sort(titles)

	for _, entry := range cliPages {
		order := slices.Index(titles, entry.title)

		var p page

		// The description is the lede of the page, under its title, so
		// the text starts with the introduction.
		p.frontMatter(entry.title, entry.description, order+10)
		p.WriteString(aliasImport)
		p.markdown(entry.intro)

		var (
			rows  [][]string
			local [][]string
			found []*cobra.Command
		)

		for _, cmd := range commands(root) {
			if !slices.Contains(entry.commands, group(cmd)) {
				continue
			}

			found = append(found, cmd)
			anchor := slug(commandPath(cmd))
			link := fmt.Sprintf(
				"[`%s`](%sreference/cli/%s/#%s)",
				commandPath(cmd),
				SiteBase,
				entry.file,
				anchor,
			)
			rows = append(rows, []string{link, cell(cmd.Short + "."), features(cmd)})
			local = append(
				local,
				[]string{
					fmt.Sprintf("[`%s`](#%s)", commandPath(cmd), anchor),
					cell(cmd.Short + "."),
					features(cmd),
				},
			)
		}

		// A page of several commands starts with a table of them.
		if len(found) > 1 {
			p.table([]string{"Command", "What it does", "Supports"}, local)
		}

		p.markdown(
			"Every command also takes the [global options](" + SiteBase + "reference/cli/global-options/).",
		)

		for _, cmd := range found {
			if err := writeCommand(&p, cmd); err != nil {
				return nil, err
			}
		}

		p.related(entry.related)
		// A page without a box does not import it.
		body := p.String()

		if !strings.Contains(body, "<CommandAlias") {
			body = strings.Replace(body, aliasImport, "", 1)
		}

		pages[entry.file+".mdx"] = body

		index.heading(fmt.Sprintf("[%s](%sreference/cli/%s/)", entry.title, SiteBase, entry.file))
		index.paragraph(entry.description)
		index.table([]string{"Command", "Description", "Supports"}, rows)
	}

	index.heading(fmt.Sprintf("[Command aliases](%sreference/cli/%s/)", SiteBase, shortFormsPage))
	index.markdown(
		"Most commands have an alias with the target and the environment in the command, such as `" + rootName +
			" restart:server:dev` or `" + rootName + " db connect:dev`. " +
			"See [Command aliases](" + SiteBase + "reference/cli/" + shortFormsPage + "/) for every alias and the command that it runs.",
	)
	index.heading("Unknown commands")
	index.markdown(
		"A command that is neither a command of these pages, an alias nor a command of a plugin fails with exit status 2 " +
			"and names the closest command. In a directory whose nearest configuration is a `taito-config.sh` of Taito CLI (Bash), " +
			"every command that needs the configuration stops and names `" + rootName + " config migrate`: " +
			"see [Migrate from the Bash version](" + SiteBase + "legacy/migrate/).",
	)
	pages["index.mdx"] = index.String()
	pages["global-options.mdx"] = globalOptions(root)
	pages[shortFormsPage+".mdx"] = shortForms(root)

	return pages, nil
}

// features lists the output options that cmd supports, for the index.
func features(cmd *cobra.Command) string {
	switch {
	case cmd.Annotations[AnnotationPlan] != "" && cmd.Annotations[AnnotationJSON] != "":
		return "plan, JSON"
	case cmd.Annotations[AnnotationPlan] != "":
		return "plan"
	case cmd.Annotations[AnnotationJSON] != "":
		return "JSON"
	default:
		return "-"
	}
}

// slug is the anchor that Starlight gives a heading of plain words.
func slug(heading string) string { return strings.ReplaceAll(heading, " ", "-") }

func writeCommand(p *page, cmd *cobra.Command) error {
	p.heading(commandPath(cmd))
	p.paragraph(cmd.Short + ".")

	// A command with aliases shows them in a box under its heading, with
	// the command and the options that an alias stands for above them.
	// The box is the component docs/src/components/CommandAlias.astro; the
	// Markdown version of the page writes it as a code block and a line.
	if short := cmd.Annotations[AnnotationShort]; short != "" {
		full, plain := fullCommand(cmd)
		p.markdown(fmt.Sprintf(
			"<CommandAlias command={%s} aliases={%s} />",
			jsValue(full),
			jsValue(strings.Split(short, "\n")),
		))

		// The box shows the command as the alias runs it. Where that has
		// an option that the command does not need, the usage follows.
		if !plain {
			p.code("sh", synopsis(cmd))
		}
	} else {
		p.code("sh", synopsis(cmd))
	}

	for _, paragraph := range paragraphs(cmd.Long) {
		p.markdown(helpText(paragraph, argumentNames(cmd)))
	}

	switch {
	case cmd.Annotations[AnnotationPlan] != "":
		p.paragraph(
			"Supports `--plan`, which prints what the command would run without running it; " +
				"add `--output json` for a plan in JSON.",
		)
	case cmd.Annotations[AnnotationJSON] != "":
		p.paragraph("Supports `--output json`.")
	}

	if effect := cmd.Annotations[AnnotationEffect]; effect != "" {
		p.paragraph(fmt.Sprintf(
			"Effect: `%s`; see [what the effects mean](/ai/command-effects/).", effect,
		))
	}

	switch name := strings.TrimPrefix(commandPath(cmd), rootName+" "); cmd.Annotations[AnnotationHooks] {
	case "workflow":
		p.paragraph(
			fmt.Sprintf(
				"Runs the hooks of plugins that name `%s`, and the plugin steps with `workflow: %s` among its steps; "+
					"see [Add a hook](/extend/plugins/#add-a-hook) and [Add a step to a workflow](/extend/plugins/#add-a-step-to-a-workflow).",
				name,
				name,
			),
		)
	case "true":
		p.paragraph(
			fmt.Sprintf(
				"Runs the hooks of plugins that name `%s`; see [Add a hook](/extend/plugins/#add-a-hook).",
				name,
			),
		)
	}

	if cmd.Annotations[AnnotationForwards] != "" {
		if first := arguments(cmd); len(first) > 0 {
			name := first[0]
			p.paragraph(
				fmt.Sprintf(
					"Put "+rootName+" options, such as `--env`, before `%s`: Taito stops reading options there and passes "+
						"the arguments after `%s` on unchanged. After it, `--plan`, and `--env` with an environment of taito.yaml, "+
						"are refused with exit status 2; to pass them on anyway, put `--` before `%s`.",
					name,
					name,
					name,
				),
			)
		}
	}

	arguments, err := argumentRows(cmd)

	if err != nil {
		return err
	}

	if len(arguments) > 0 {
		p.WriteString("**Arguments**\n\n")
		p.table([]string{"Argument", "Required", "Description"}, arguments)
	}

	if options := flagRows(cmd.LocalNonPersistentFlags()); len(options) > 0 {
		p.WriteString("**Options**\n\n")
		p.table([]string{"Option", "Short", "Type", "Default", "Description"}, options)
	}

	if cmd.Example == "" {
		return fmt.Errorf("%s has no examples", commandPath(cmd))
	}

	p.WriteString("**Examples**\n\n")
	p.code("sh", dedent(cmd.Example))

	return nil
}

// paragraphs splits help text at blank lines and joins the hard-wrapped
// lines of each paragraph.
func paragraphs(text string) []string {
	var list []string

	for paragraph := range strings.SplitSeq(text, "\n\n") {
		if joined := joinItems(paragraph); joined != "" {
			list = append(list, joined)
		}
	}

	return list
}

// listItem matches the start of an item of a list in terminal help.
var listItem = regexp.MustCompile(`^(- |\d+\. )`)

// joinItems joins the lines of a paragraph of terminal help into one, and
// those of an indented list into one line for each item, so that the page
// shows a list as a list.
func joinItems(paragraph string) string {
	var lines []string

	for raw := range strings.SplitSeq(paragraph, "\n") {
		line := joinLines(raw)
		// Help indents its lists, so a wrapped line of prose that happens
		// to start like an item is none.
		indented := strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t")

		switch {
		case line == "":
		case len(lines) == 0 || indented && listItem.MatchString(line):
			lines = append(lines, line)
		default:
			lines[len(lines)-1] += " " + line
		}
	}

	return strings.Join(lines, "\n")
}

// helpPattern finds what terminal help writes plainly and pages show as
// code: quoted text such as 'taito helm history', the commands of other
// tools such as kubectl exec, and words such as options (--env), paths,
// file names, taito.yaml settings (deployments.lifecycle, passwordEnv),
// variables and the arguments of the command.
var helpPattern = regexp.MustCompile(`'(?P<quoted>[^'\s][^']*[^'\s])'` +
	`|\b(?P<tool>docker compose [a-z]+|docker buildx (?:bake|imagetools create)|docker (?:load|save|run)|docker|` +
	`kubectl (?:exec|cp|port-forward|edit|scale|rollout status)|kubectl|helm (?:upgrade|history|rollback)|helm|` +
	`terraform (?:init|plan|apply|output|destroy)|terraform|sqitch (?:add|deploy|revert|rebase|log)|` +
	`pg_dump|pg_restore|pgcli|psql|mysqldump|mysql|gcloud)\b` +
	`|(?P<before>^|[\s(])(?P<word>--?[a-z][a-z-]*(?:=[\w./-]+)?` +
	`|~?/[\w.-]+(?:/[\w.-]+)*` +
	`|[\w-]+\.(?:yaml|yml|sh|md|json)` +
	`|[a-z][a-zA-Z]*\.[a-z][a-zA-Z.]*[a-zA-Z]` +
	`|[a-z]+[A-Z][a-zA-Z]*` +
	`|[a-z][a-z0-9]*_[a-z0-9_]+` +
	`|[A-Z][A-Z0-9]*_[A-Z0-9_]+(?:=\S+)?` +
	`|(?P<capitals>[A-Z]{3,}))\b`)

// helpText formats a paragraph of terminal help as Markdown.
func helpText(text string, names []string) string { return inline(codify(text, names)) }

// codify marks as code the quoted text, tool commands and words that
// helpPattern finds outside the code spans of text. Words in capitals
// become code only when they are among names, the arguments of a command.
func codify(text string, names []string) string {
	parts := strings.Split(text, "`")

	for index := 0; index < len(parts); index += 2 {
		parts[index] = helpPattern.ReplaceAllStringFunc(parts[index], func(match string) string {
			groups := helpPattern.FindStringSubmatch(match)
			group := func(name string) string { return groups[helpPattern.SubexpIndex(name)] }

			switch {
			case group("quoted") != "":
				return "`" + group("quoted") + "`"
			case group("tool") != "":
				return "`" + group("tool") + "`"
			case group("capitals") != "" && !slices.Contains(names, group("capitals")):
				return match
			default:
				return group("before") + "`" + group("word") + "`"
			}
		})
	}

	return strings.Join(parts, "`")
}

// argumentNames lists the words in capitals of the synopsis of cmd.
func argumentNames(cmd *cobra.Command) []string {
	_, synopsis, _ := strings.Cut(cmd.Use, " ")

	return strings.FieldsFunc(synopsis, func(r rune) bool { return r < 'A' || r > 'Z' })
}

func dedent(text string) string {
	lines := strings.Split(text, "\n")

	for index, line := range lines {
		lines[index] = strings.TrimPrefix(line, "  ")
	}

	return strings.Join(lines, "\n")
}

// arguments splits the argument synopsis of a command into its arguments:
// "TARGET [PORT] [-- COMMAND [ARG ...]]" into TARGET, [PORT] and
// [-- COMMAND [ARG ...]]. A trailing ... belongs to the argument before it.
func arguments(cmd *cobra.Command) []string {
	_, synopsis, _ := strings.Cut(cmd.Use, " ")

	var list []string
	var current strings.Builder

	depth := 0

	for _, r := range synopsis + " " {
		switch {
		case r == ' ' && depth == 0:
			if word := current.String(); word == "..." && len(list) > 0 {
				list[len(list)-1] += " ..."
			} else if word != "" {
				list = append(list, word)
			}

			current.Reset()

			continue
		case r == '[':
			depth++
		case r == ']':
			depth--
		}

		current.WriteRune(r)
	}

	return list
}

func argumentRows(cmd *cobra.Command) ([][]string, error) {
	var rows [][]string

	for _, argument := range arguments(cmd) {
		description, found := argumentDoc(cmd, argument)

		if !found {
			return nil, fmt.Errorf(
				"%s: describe argument %s in argumentDocs of internal/docgen",
				commandPath(cmd),
				argument,
			)
		}

		required := "yes"

		if strings.HasPrefix(argument, "[") {
			required = "no"
		}

		rows = append(rows, []string{codeCell(argument), required, cell(description)})
	}

	return rows, nil
}

// argumentDoc finds the description of an argument of cmd: for the
// command, then for its groups, then for the argument name alone.
func argumentDoc(cmd *cobra.Command, argument string) (string, bool) {
	words := strings.Fields(strings.TrimPrefix(commandPath(cmd), rootName+" "))

	for length := len(words); length >= 0; length-- {
		key := strings.TrimSpace(strings.Join(words[:length], " ") + " " + argument)

		if description, found := argumentDocs[key]; found {
			return description, true
		}
	}

	return "", false
}

func flagRows(flags *pflag.FlagSet) [][]string {
	var rows [][]string

	flags.VisitAll(func(flag *pflag.Flag) {
		if flag.Hidden {
			return
		}

		short := "-"

		if flag.Shorthand != "" {
			short = "`-" + flag.Shorthand + "`"
		}

		value := flag.DefValue

		if value == "[]" || value == "false" && flag.Value.Type() == "bool" {
			value = ""
		}

		defaultValue := "-"

		if value != "" {
			defaultValue = codeCell(value)
		}

		usage := strings.ToUpper(flag.Usage[:1]) + flag.Usage[1:] + "."
		rows = append(
			rows,
			[]string{
				codeCell("--" + flag.Name),
				short,
				flagType(flag),
				defaultValue,
				cell(codify(usage, nil)),
			},
		)
	})

	return rows
}

func flagType(flag *pflag.Flag) string {
	switch flag.Value.Type() {
	case "bool":
		return "boolean"
	case "stringSlice":
		return "list of strings, comma-separated"
	case "int":
		return "integer"
	default:
		return flag.Value.Type()
	}
}

func globalOptions(root *cobra.Command) string {
	var p page

	p.frontMatter(
		"Global options",
		"The options that every "+rootName+" command takes, the environment variables that Taito reads, and its exit statuses.",
		1,
	)
	p.paragraph("Every command takes these options in addition to its own.")
	p.heading("Options")
	p.table(
		[]string{"Option", "Short", "Type", "Default", "Description"},
		flagRows(root.PersistentFlags()),
	)
	p.paragraph(
		"Put global options after the command words, as in `" + rootName + " links --env dev` or " +
			"`" + rootName + " database connect --env dev database`. They also work before the command words, as in " +
			"`" + rootName + " --env dev links`. An option of a command does not work there.",
	)
	p.paragraph(
		"`--env` selects an environment of the `environments` section of taito.yaml. Without it, commands run in " +
			"`local`: the base configuration with the overrides of `environments.local`, if taito.yaml defines it. " +
			"`--env local` is the same, and works whether or not taito.yaml defines `local`.",
	)
	p.heading("Commands that pass arguments on")

	var passing []string

	for _, cmd := range commands(root) {
		if cmd.Annotations[AnnotationForwards] != "" {
			passing = append(
				passing,
				fmt.Sprintf(
					"[`%s`](%sreference/cli/%s/#%s)",
					synopsis(cmd),
					SiteBase,
					pageOf(cmd),
					slug(commandPath(cmd)),
				),
			)
		}
	}

	p.paragraph(
		"These commands pass the arguments after their first argument on to another tool, and stop reading " + rootName + " " +
			"options there. Put them before the first argument.",
	)
	p.bullets(passing)
	p.paragraph(
		"After the first argument, `--plan`, and `--env` with an environment of taito.yaml, are refused with exit status 2, " +
			"so that a misplaced option never runs the command for real or in the wrong environment. Other " + rootName + " options there get a " +
			"warning and are passed on. A `--` before the first argument passes everything after it on unchanged.",
	)
	p.heading("Plan and JSON output")
	p.paragraph(
		"`--plan` works with the commands that support it, and `--output json` with the commands that have a JSON form; " +
			"the [command reference](" + SiteBase + "reference/cli/) says which. Other commands reject them with exit status 2. In a terminal a plan is laid out for reading: the settings under a heading, and the steps numbered. In a pipe or a file it is shell: each step is a command line, and the rest are comments.",
	)
	p.heading("Environment variables")

	var rows [][]string

	for _, variable := range environmentVariables {
		name := codeCell(variable[0])

		if strings.Contains(variable[0], " ") {
			name = cell(variable[0])
		}

		rows = append(rows, []string{name, cell(variable[1])})
	}

	p.table([]string{"Variable", "Description"}, rows)
	p.heading("Exit status")
	p.paragraph(
		"Taito exits with status 0 on success, 2 for invalid arguments or options, 77 when the policy for AI agents refuses the command, 130 when a confirmation is declined, " +
			"and 128 plus the signal number when a signal ends it, such as 130 for Ctrl-C. When an external command fails, Taito exits with its status.",
	)
	p.related([]link{
		{"Command-line basics", "start/command-line-basics/"},
		{"Environments and overrides", "concepts/environments/"},
		{"Exit codes and errors", "reference/exit-codes/"},
	})

	return p.String()
}

// pageOf is the reference page of a documented command.
func pageOf(cmd *cobra.Command) string {
	for _, entry := range cliPages {
		if slices.Contains(entry.commands, group(cmd)) {
			return entry.file
		}
	}

	return ""
}

// environmentVariables lists the variables that the Go commands read.
var environmentVariables = [][2]string{
	{
		"TAITO_VERBOSE",
		"`1`, `true` or `yes` prints each external command before it runs, like `--verbose`. `taito_verbose` works too.",
	},
	{
		"TAITO_TIMINGS",
		"`1`, `true` or `yes` prints how long each external program took when a command ends, like `--timings`: set it once for the commands of a CI job.",
	},
	{
		"TAITO_ERRORS",
		"`json` prints the error of a failed command as one line of JSON on stderr, as `--output json` does, also for the commands that do not take `--output json`; see [Exit codes and errors](/reference/exit-codes/#errors-as-json).",
	},
	{
		"TAITO_AGENT",
		"`1` tells that an AI agent runs the command, so that the [policy for agents](/ai/agent-policy/) applies; `0` tells that a person does, also in the terminal of an agent program. Without it, Taito detects an agent from the variables that agent programs set, such as `CLAUDECODE`.",
	},
	{
		"taito_mode",
		"`ci` runs in CI/CD mode: questions take their default answers, `" + rootName + " ext open` prints URLs instead of opening them, and changes that need confirmation need `--yes`.",
	},
	{
		"TAITO_DEBUG",
		"`1`, `true` or `yes` makes `--verbose` of `" + rootName + " config migrate` also print the commands that evaluate `taito-config.sh`. `taito_debug` works too.",
	},
	{
		"TAITO_HOME",
		"The directory whose `.taito` directory holds the user settings (`taito-config.sh`) and the plugin cache (`plugins`). Defaults to `HOME`.",
	},
	{
		"TAITO_TOOLS",
		"Where the commands in `" + rootName + " --help` run their tools: `host` from `PATH`, `container` in containers of the tools image. " +
			"It overrides `tools.mode` of `~/.taito/settings.yaml`. Without either, the tools run in the tools image when one is set and Docker is installed, and from `PATH` otherwise.",
	},
	{
		"TAITO_TOOLS_IMAGE",
		"The tools image of container mode. It overrides `tools.image` of `taito.yaml`, which overrides `tools.image` of `~/.taito/settings.yaml`. `{variant}` in it stands for the variant of the `taito-tools` image that the project needs; an image without `{variant}` is used as it is.",
	},
	{
		"TAITO_TOOLS_NETWORK",
		"The Docker network of the tool containers: `host`, `bridge` or the name of another network. It overrides `tools.network` of `~/.taito/settings.yaml`. " +
			"Unset or `auto` uses the host network where a container reaches this computer through it, and `bridge` where it does not.",
	},
	{
		"TAITO_TOOLS_RUN_OPTIONS",
		"Extra options of `docker run` for the tool containers, separated by spaces.",
	},
	{
		"TAITO_CONTEXT",
		"Set for extension steps: the JSON file that describes the command. The `" + rootName + " ext` helpers read it.",
	},
	{
		"TAITO_OUTPUT",
		"Set for extension steps: the file that steps write their outputs and secrets to, as `" + rootName + " ext secret set` does.",
	},
	{
		"The `passwordEnv` of a database",
		"The variable that `passwordEnv` names in a database of taito.yaml holds the password of the database user.",
	},
	{
		"The `secretEnv` of a task",
		"The variables that `secretEnv` lists in a task of taito.yaml must be set when the task runs; they are passed on to it.",
	},
}

// argumentDocs describes arguments by command path and argument, by group
// and argument, or by argument alone.
var argumentDocs = map[string]string{ //nolint:gosec // Documentation text, not credentials.
	"agent check [COMMAND LINE ...]":          "A shell command line as one argument in quotes, or the words of one command after `--`.",
	"approve [PLAN]":                          "The name of the plan, such as `a41f9c2e`. Without it, the plans that wait are listed.",
	"upgrade [VERSION]":                       "The version to install, such as `1.0.0-preview.16` or `v1.0.0-preview.16`. Defaults to the latest release.",
	"extension migrate DIR":                   "The extension directory, whose plugin directories have handler files.",
	"extension run MANIFEST":                  "The taito-plugin.yaml of the plugin.",
	"extension run STEP":                      "A step name, a command such as `\"vault login\"`, or `steps/N` or `hooks/N` for the Nth step or hook, starting at zero.",
	"extension run [ARG ...]":                 "Arguments that replace the `args` of the context.",
	"ext title TEXT":                          "The title.",
	"ext note TEXT ...":                       "The lines of the note.",
	"ext confirm QUESTION":                    "The question, without the `[Y/n]` that Taito adds.",
	"ext open URL":                            "The URL to open.",
	"ext secret NAME":                         "The name of a secret of the step context.",
	"ext database env [TARGET]":               "A database of the context. Defaults to the command target when it is a database, then the database called database, then the only one.",
	"task run NAME":                           "A task of `tasks` in taito.yaml, or `PLUGIN.TASK` of a plugin. `" + rootName + " task list` lists them.",
	"task run [ARG ...]":                      "Arguments for the command of the task. `-h` or `--help` alone shows the help of the task.",
	"open LINK":                               "A link of `links` in taito.yaml, or `LINK:/PATH` for a path under it. `" + rootName + " links` lists them.",
	"wait LINK":                               "A link of `links` in taito.yaml. `" + rootName + " links` lists them.",
	"wait [LINK ...]":                         "More links to wait for.",
	"compose [SERVICE]":                       "A target of `compose.targets` or a Compose service. Without it, the command applies to every service.",
	"compose SERVICE":                         "A target of `compose.targets` or a Compose service.",
	"compose COMMAND":                         "The executable to run in the container.",
	"compose [ARG ...]":                       "Arguments of the executable.",
	"compose copy-to SOURCE":                  "A local path.",
	"compose copy-to DESTINATION":             "A path in the container.",
	"compose copy-from SOURCE":                "A path in the container.",
	"compose copy-from DESTINATION":           "A local path.",
	"cloud-run [TARGET]":                      "A target of `cloudRun.targets`. Without it, the command applies to every service of `cloudRun.targets`.",
	"cloud-run TARGET":                        "A target of `cloudRun.targets`.",
	"cloud-run execute JOB":                   "A job of `cloudRun.jobs`.",
	"kubernetes TARGET":                       "A target of `kubernetes.targets`.",
	"kubernetes [INDEX]":                      "The pod of the target, starting at zero, in name order of the running pods. Defaults to 0.",
	"kubernetes COMMAND":                      "The executable to run in the pod.",
	"kubernetes [ARG ...]":                    "Arguments of the executable.",
	"kubernetes [CONTAINER]":                  "A container of the pod. Defaults to the container of the target.",
	"kubernetes copy-to SOURCE":               "A local path.",
	"kubernetes copy-to DESTINATION":          "A path in the pod.",
	"kubernetes copy-from SOURCE":             "A path in the pod.",
	"kubernetes copy-from DESTINATION":        "A local path.",
	"kubernetes forward LOCAL:REMOTE":         "The local port and the port of the pod, such as `9000:8080`.",
	"kubernetes scale REPLICAS":               "The number of replicas.",
	"kubernetes wait [TIMEOUT]":               "How long to wait, as a Go duration such as `90s` or `5m`. Defaults to `2m`.",
	"deploy WORKFLOW":                         "A workflow of `deployments.workflows`.",
	"terraform module MODULE":                 "A module of `deployments.terraform`.",
	"pulumi stack PROGRAM":                    "A program of `deployments.pulumi`.",
	"pulumi stack [-- OPTION...]":             "Options of Pulumi for this run, after those of the program, such as `--exclude`.",
	"helm RELEASE":                            "A release of `deployments.helm`.",
	"helm rollback REVISION":                  "The revision to roll back to, from `" + rootName + " helm history`.",
	"image TARGET":                            "An image of `images` in taito.yaml.",
	"image promote [TARGET]":                  "An image of `images` in taito.yaml that has a `promote` section. Leave it out with `--all`.",
	"image load FILE":                         "An image archive, such as one from docker save, relative to the project root.",
	"image load [FILE ...]":                   "More image archives.",
	"database TARGET":                         "A database of `databases` in taito.yaml.",
	"secret add [NAME]":                       "The name of the new secret, such as `api-key.secret` or `api-key`. Without it, the command asks in a terminal.",
	"secret generate [TARGET ...]":            "Secrets of `secrets` in taito.yaml. Leave them out with `--all`.",
	"secret remove [TARGET ...]":              "Secrets of `secrets` in taito.yaml. Leave them out with `--all`.",
	"secret export [TARGET ...]":              "Secrets of `secrets` in taito.yaml. Leave them out with `--all`.",
	"database connect [-- CLIENT OPTION ...]": "Options that are passed on to the client, such as `-c 'SELECT 1'` for psql.",
	"database dump [-- DUMP OPTION ...]":      "Options that are passed on to pg_dump or mysqldump, such as `--schema-only`.",
	"database dump FILE":                      "The file to write the dump to. An existing file is replaced only when the dump succeeds.",
	"database import FILE":                    "The SQL file to run.",
	"database restore FILE":                   "The archive to restore, from `pg_dump --format=custom`.",
	"database migrate TARGET":                 "A database of `databases` with a `migrationsDirectory` or a `migrate` setting.",
	"database migrate [ARG ...]":              "Options and arguments that are passed on to the sqitch command, or to the task of `migrate`.",
	"database proxy TARGET":                   "A database of `databases` with a `proxy`.",
	"database proxy [PORT]":                   "The local port. Defaults to `proxy.local.port`, then the port of the database.",
	"database proxy [-- COMMAND [ARG ...]]":   "A command to run while the proxy is up. The proxy stops when the command exits.",
	"secret TARGET":                           "A secret of `secrets` in taito.yaml.",
	"random string [LENGTH]":                  "The number of characters, from 1 to 4096. Defaults to 40.",
	"random words [COUNT]":                    "The number of words, from 1 to 256. Defaults to 6.",
}
