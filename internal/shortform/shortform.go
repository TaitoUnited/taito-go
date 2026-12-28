// Package shortform holds the short forms of the commands: the table that
// maps each of them to the command that it stands for, and the grammar of
// a short form on the command line.
//
// A short form is shorthand and nothing more. It has the target and the
// environment in the command, as in restart:server:dev, and expands to one
// command line of the long form, kubernetes restart --env dev server,
// which is the only implementation. The help, the reference page and the
// completion are made from the table.
package shortform

import (
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// Platform is where a command of a short form applies.
type Platform string

const (
	// Any applies everywhere.
	Any Platform = ""
	// Compose applies without an environment, and in an environment with
	// compose.host.
	Compose Platform = "compose"
	// Kubernetes applies in an environment with a kubernetes section that
	// has the target.
	Kubernetes Platform = "kubernetes"
	// CloudRun applies in an environment with a cloudRun section that has
	// the target.
	CloudRun Platform = "cloud-run"
	// Remote applies in an environment that is not a Compose server.
	Remote Platform = "remote"
)

// Label names the platform in messages and docs.
func (platform Platform) Label() string {
	switch platform {
	case Compose:
		return "Docker Compose"
	case Kubernetes:
		return "Kubernetes"
	case CloudRun:
		return "Cloud Run"
	case Remote:
		return "an environment without compose.host"
	default:
		return "every environment"
	}
}

// The kinds of targets that the address of a short form names.
const (
	Container = "TARGET"
	Database  = "DATABASE"
	Link      = "LINK"
	Workflow  = "WORKFLOW"
)

// Run is one command that a short form expands to.
type Run struct {
	// On is where the command applies. The first Run of a form that
	// applies is the expansion.
	On Platform
	// Command is the command of the long form, such as "compose start".
	Command string
	// Options are options that the expansion always has.
	Options []string
	// ArgumentOptions are the options that the first arguments of the
	// short form become, in order: --image-tag for the TAG of deploy:dev
	// TAG.
	ArgumentOptions []string
	// Pending marks a command that does not exist yet. The Run is left
	// out until the command tree has the command, and is in use from then
	// on: nothing else needs to change.
	Pending bool
}

// Words returns the words of the command.
func (run Run) Words() []string { return strings.Fields(run.Command) }

// Form is a short form: its words, and the commands that it expands to.
type Form struct {
	// Name is the words of the form, such as "db connect". On the command
	// line they may also be joined with a hyphen: db-connect.
	Name string
	// Group is the heading of the form in the help and the reference.
	Group string
	// Target is the kind of target that the address names, or empty for
	// a form without a target.
	Target string
	// DefaultTarget makes the only target of the kind the target of an
	// address without one.
	DefaultTarget bool
	// NeedsTarget makes the form one only with a target in its address:
	// without one, the word is not a form, and runs a task of that name.
	NeedsTarget bool
	// TrailingAddress lets the address follow the first argument instead:
	// open LINK:ENV.
	TrailingAddress bool
	// NeedsEnvironment marks a form whose commands all need an
	// environment.
	NeedsEnvironment bool
	// Arguments is the synopsis of the arguments after the form.
	Arguments string
	Runs      []Run
}

// Words returns the words of the form.
func (form Form) Words() []string { return strings.Fields(form.Name) }

// Key is the name with hyphens for spaces, which identifies the form.
func (form Form) Key() string { return Key(form.Words()) }

// Synopsis is the form as the help shows it, such as
// "restart[:TARGET][:ENV] [INDEX]".
func (form Form) Synopsis() string {
	text := form.Name

	switch {
	case form.TrailingAddress:
		text += " " + form.Target
	case form.NeedsTarget:
		text += ":" + form.Target
	case form.Target != "":
		text += "[:" + form.Target + "]"
	}

	if form.NeedsEnvironment {
		text += ":ENV"
	} else {
		text += "[:ENV]"
	}

	if form.Arguments != "" {
		text += " " + form.Arguments
	}

	return text
}

// SynopsisOf is the synopsis of the form for one of its commands, which
// takes a target or not: stop[:ENV] for environment down, which takes
// none, and stop[:TARGET][:ENV] for compose stop.
func (form Form) SynopsisOf(takesTarget bool) string {
	if !takesTarget && !form.TrailingAddress {
		form.Target, form.NeedsTarget = "", false
	}

	return form.Synopsis()
}

// Key joins the words of a command with hyphens. A word that is already
// hyphenated, such as db-deploy, has the key of its parts.
func Key(words []string) string { return strings.Join(words, "-") }

// Retired is a command of Taito CLI (Bash) that has no command in this
// version, with what to do instead.
type Retired struct {
	Name    string
	Instead string
}

// TaskSynopsis is the short form of the tasks of a project.
const TaskSynopsis = "TASK[:TARGET][:ENV] [ARG ...]"

// CommandSynopsis is the short form of every command of the long form.
const CommandSynopsis = "COMMAND[:TARGET][:ENV] [ARG ...]"

// Groups are the headings of the forms, in the order of the help.
var Groups = []string{
	"Containers",
	"Databases",
	"Environments and deployment",
	"Secrets",
	"Links and configuration",
}

// MaxWords is the largest number of words in the name of a form.
const MaxWords = 2

func containers(name, arguments string, runs ...Run) Form {
	return Form{
		Name:      name,
		Group:     "Containers",
		Target:    Container,
		Arguments: arguments,
		Runs:      runs,
	}
}

func database(name, command, arguments string) Form {
	return Form{
		Name: "db " + name, Group: "Databases", Target: Database, DefaultTarget: true,
		Arguments: arguments, Runs: []Run{{Command: "database " + command}},
	}
}

func environment(name string) Form {
	return Form{
		Name: "env " + name, Group: "Environments and deployment", NeedsEnvironment: true,
		Runs: []Run{{Command: "environment " + name}},
	}
}

func secret(name string, run Run) Form {
	return Form{Name: "secret " + name, Group: "Secrets", Arguments: "SECRET", Runs: []Run{run}}
}

func deploy(name string) Form {
	return Form{
		Name: name, Group: "Environments and deployment", Target: Workflow, DefaultTarget: true,
		NeedsEnvironment: true, Arguments: "[TAG]",
		Runs: []Run{{Command: "deploy", ArgumentOptions: []string{"--image-tag"}}},
	}
}

// Forms is the table of the short forms, in the order of the help. The
// commands of each form are tried in order, and the first that applies to
// the environment and the target is the expansion.
//
// To add a form, add a row. To map a form to a command that another change
// is still building, add the Run with Pending: it is listed as pending in
// the reference and takes effect when the command exists.
var Forms = []Form{
	containers("start", "", Run{On: Compose, Command: "compose start"}),
	// In a remote environment stop takes the deployment down, as it did in
	// Taito CLI (Bash), where it ran down.
	containers(
		"stop", "",
		Run{On: Compose, Command: "compose stop"},
		Run{On: Remote, Command: "environment down"},
	),
	{
		Name: "down", Group: "Containers",
		Runs: []Run{
			{On: Compose, Command: "compose down"},
			{On: Remote, Command: "environment down"},
		},
	},
	// clean:TARGET recreates one service, as in Taito CLI (Bash). Without a
	// target clean is no form: that clean removed every container, volume
	// and image, and here a project task of that name runs instead.
	{
		Name: "clean", Group: "Containers", Target: Container, NeedsTarget: true,
		Runs: []Run{{On: Compose, Command: "compose recreate"}},
	},
	containers(
		"restart", "[INDEX]",
		Run{On: Compose, Command: "compose restart"},
		Run{On: Kubernetes, Command: "kubernetes restart"},
		Run{On: CloudRun, Command: "cloud-run restart"},
	),
	containers(
		"status", "",
		Run{On: Compose, Command: "compose status"},
		Run{On: Kubernetes, Command: "kubernetes status"},
		Run{On: CloudRun, Command: "cloud-run status"},
	),
	containers(
		"logs", "[INDEX]",
		Run{On: Compose, Command: "compose logs"},
		Run{On: Kubernetes, Command: "kubernetes logs"},
		Run{On: CloudRun, Command: "cloud-run logs"},
	),
	containers(
		"shell", "[INDEX]",
		Run{On: Compose, Command: "compose shell"},
		Run{On: Kubernetes, Command: "kubernetes shell"},
		Run{On: CloudRun, Command: "cloud-run shell"},
	),
	containers(
		"exec", "[INDEX] COMMAND [ARG ...]",
		Run{On: Compose, Command: "compose exec"},
		Run{On: Kubernetes, Command: "kubernetes exec"},
	),
	containers("kill", "[INDEX]", Run{On: Kubernetes, Command: "kubernetes restart"}),
	containers(
		"copy to", "[INDEX] SOURCE DESTINATION",
		Run{On: Compose, Command: "compose copy-to"},
		Run{On: Kubernetes, Command: "kubernetes copy-to"},
	),
	containers(
		"copy from", "[INDEX] SOURCE DESTINATION",
		Run{On: Compose, Command: "compose copy-from"},
		Run{On: Kubernetes, Command: "kubernetes copy-from"},
	),
	containers(
		"forward",
		"[INDEX] LOCAL:REMOTE",
		Run{On: Kubernetes, Command: "kubernetes forward"},
	),
	containers("show", "", Run{On: Kubernetes, Command: "kubernetes show"}),
	containers("edit", "", Run{On: Kubernetes, Command: "kubernetes edit"}),
	containers("scale", "REPLICAS", Run{On: Kubernetes, Command: "kubernetes scale"}),

	database("connect", "connect", "[-- CLIENT OPTION ...]"),
	database("proxy", "proxy", "[PORT]"),
	database("status", "status", ""),
	database("kill", "kill", ""),
	database("dump", "dump", "FILE [-- DUMP OPTION ...]"),
	database("import", "import", "FILE"),
	database("restore", "restore", "FILE"),
	database("create", "create", ""),
	database("drop", "drop", ""),
	database("recreate", "recreate", ""),
	database("users", "users", ""),
	database("add", "migrate add", "NAME [SQITCH OPTION ...]"),
	database("deploy", "migrate deploy", "[SQITCH OPTION ...]"),
	database("revert", "migrate revert", "[SQITCH OPTION ...]"),
	database("rebase", "migrate rebase", "[SQITCH OPTION ...]"),
	database("log", "migrate log", "[SQITCH OPTION ...]"),

	{
		Name: "auth", Group: "Environments and deployment",
		Runs: []Run{{Command: "auth"}},
	},
	{
		Name: "promote", Group: "Environments and deployment", NeedsEnvironment: true,
		Runs: []Run{{Command: "promote"}},
	},
	environment("apply"),
	environment("destroy"),
	environment("init"),
	environment("output"),
	environment("info"),
	deploy("deploy"),
	deploy("deployment deploy"),

	secret("show", Run{Command: "secret read"}),
	secret("update", Run{Command: "secret generate", Options: []string{"--replace"}}),
	secret("rotate", Run{Command: "secret generate", Options: []string{"--replace"}}),
	{
		Name: "secret export", Group: "Secrets", Arguments: "[SECRET ...]",
		Runs: []Run{{Command: "secret export"}},
	},

	{
		Name: "open", Group: "Links and configuration", Target: Link, TrailingAddress: true,
		Runs: []Run{{Command: "open"}},
	},
	{
		Name: "config", Group: "Links and configuration", NeedsEnvironment: true,
		Runs: []Run{{Command: "config explain"}},
	},
}

// RetiredCommands are the commands of Taito CLI (Bash) that this version
// leaves out on purpose. A project task of the same name runs instead.
var RetiredCommands = []Retired{
	{
		"secret export",
		"read a secret into a file with " + cliname.Command + " secret read --env ENV NAME > FILE",
	},
	{
		"secret copy",
		"copy a secret with " + cliname.Command + " secret read --env SOURCE NAME | " +
			cliname.Command + " secret write --env TARGET NAME",
	},
	{
		"env merge",
		"promote the branch of one environment to the next with " + cliname.Command +
			" promote --env ENV, or merge with git",
	},
	{
		"readme",
		"open the README.md of the project",
	},
	{
		"trouble",
		"run " + cliname.Command + " doctor, which checks the tools, the configuration and the plugins",
	},
}

// Find returns the form with the key, such as db-connect.
func Find(key string) (Form, bool) {
	index := slices.IndexFunc(Forms, func(form Form) bool { return form.Key() == key })

	if index < 0 {
		return Form{}, false
	}

	return Forms[index], true
}

// FindRetired returns the retired command with the key.
func FindRetired(key string) (Retired, bool) {
	index := slices.IndexFunc(RetiredCommands, func(retired Retired) bool {
		return Key(strings.Fields(retired.Name)) == key
	})

	if index < 0 {
		return Retired{}, false
	}

	return RetiredCommands[index], true
}

// InGroup lists the forms of a group, in the order of the table.
func InGroup(group string) []Form {
	var forms []Form

	for _, form := range Forms {
		if form.Group == group {
			forms = append(forms, form)
		}
	}

	return forms
}

// Of lists the forms that have a Run with the command, in the order of the
// table.
func Of(command string) []Form {
	var forms []Form

	for _, form := range Forms {
		if slices.ContainsFunc(form.Runs, func(run Run) bool { return run.Command == command }) {
			forms = append(forms, form)
		}
	}

	return forms
}
