package cli

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// shortWorkloads are the short commands of containers, by name: whether the
// command runs only in the local Compose project, and whether it takes a
// target.
var shortWorkloads = map[string]struct{ local, target bool }{
	"start":   {local: true, target: true},
	"stop":    {local: true, target: true},
	"down":    {local: true},
	"restart": {target: true},
	"status":  {target: true},
	"logs":    {target: true},
	"shell":   {target: true},
	"exec":    {target: true},
}

// shortDatabase maps the short database commands, taito db NAME, to the
// words of the command after taito database.
var shortDatabase = map[string][]string{
	"connect": {"connect"}, "proxy": {"proxy"}, "status": {"status"}, "kill": {"kill"},
	"dump": {"dump"}, "import": {"import"}, "restore": {"restore"},
	"create": {"create"}, "drop": {"drop"}, "recreate": {"recreate"},
	"add": {"migrate", "add"}, "deploy": {"migrate", "deploy"}, "revert": {"migrate", "revert"},
	"rebase": {"migrate", "rebase"}, "log": {"migrate", "log"},
}

// shortEnvironments maps the short environment commands, taito env NAME,
// to their commands.
var shortEnvironments = map[string][]string{
	"apply": {"environment", "apply"}, "destroy": {"environment", "destroy"}, "init": {"environment", "init"},
	"output": {"environment", "output"}, "info": {"environment", "info"},
}

// shortSecrets maps the short secret commands, taito secret NAME, to their
// commands.
var shortSecrets = map[string][]string{
	"show":   {"secret", "read"},
	"update": {"secret", "write"},
	"rotate": {"secret", "generate", "--replace"},
}

// shortGroups are the short commands of two words, by the first.
var shortGroups = map[string]map[string][]string{"db": shortDatabase, "env": shortEnvironments, "secret": shortSecrets}

// shortTasks are the names of Taito CLI 1.x that ran the scripts of a
// project. As short commands they run the project task of the same name,
// and fail without one instead of doing nothing in the other route.
var shortTasks = []string{"init", "install", "lint", "unit", "test"}

// shortCommandHelp describes the short commands in the root help.
const shortCommandHelp = `Short commands, in a project without a legacy section or a taito-config.sh
  start[:TARGET], stop[:TARGET], down
      The local Compose project: taito compose start, stop and down
  restart, status, logs, shell and exec, as NAME[:TARGET][:ENV]
      taito compose NAME without ENV; with it, taito kubernetes NAME or
      taito cloud-run NAME, by where the environment has the target
  db NAME[:TARGET][:ENV]
      taito database NAME; add, deploy, revert, rebase and log are those of
      taito database migrate. TARGET may be left out with one database.
  env apply, destroy, init, output and info, as env NAME:ENV
      taito environment NAME
  secret show[:ENV] SECRET, secret update[:ENV] SECRET, secret rotate[:ENV] SECRET
      taito secret read, taito secret write and taito secret generate --replace
  open LINK[:ENV]
      taito open LINK
  TASK[:TARGET][:ENV]
      taito task run TASK, for a task of the project such as test or init.
      With a target, the task TASK-TARGET, or else TASK with TARGET as its
      first argument.
`

// shortCommand translates a short command, in the address form of Taito
// CLI 1.x, to the arguments of the Go command that does the same:
// restart:server:dev becomes kubernetes restart --env dev server, db
// recreate becomes database recreate with the only database, and test
// becomes task run test in a project with that task. translated
// is false for other arguments, and in a project that still has a legacy
// section or a taito-config.sh, where the compatibility runtime runs the
// command with the plugins of the project.
func (app *App) shortCommand(root *cobra.Command, args []string) (rewritten []string, translated bool, err error) {
	rest := withoutGlobals(root, args)
	globals := args[:len(args)-len(rest)]

	if len(rest) == 0 {
		return nil, false, nil
	}

	name, address, _ := strings.Cut(rest[0], ":")
	words, used := []string{name}, 1
	_, workload := shortWorkloads[name]

	group, grouped := shortGroups[name]
	kind := name

	if grouped && address == "" && len(rest) > 1 {
		var sub string

		sub, address, _ = strings.Cut(rest[1], ":")
		words, used = group[sub], 2
		name += " " + sub
	} else if !workload {
		words = nil
	}

	task := words == nil && !grouped && name != "" && !strings.HasPrefix(name, "-")

	if words == nil && !task {
		return nil, false, nil
	}

	file, err := app.load()

	if err != nil {
		return nil, false, nil //nolint:nilerr // the other route reports what is wrong with the project
	}

	base, err := file.Resolve("")

	if err != nil || base.Legacy != nil {
		return nil, false, nil //nolint:nilerr // as above
	}

	if _, err := os.Stat(filepath.Join(base.Directory, project.LegacyConfigName)); err == nil {
		return nil, false, nil
	}

	fail := func(format string, values ...any) ([]string, bool, error) {
		return nil, true, UsageError{Command: rootName + " " + name, Err: fmt.Errorf(format, values...)}
	}

	target, env, err := shortAddress(address, file.Environments())

	// A name that is no task of the project is a command of the other
	// route, whatever its address looks like.
	if _, defined := base.Tasks[name]; task && err != nil && !defined && name != "auth" && !slices.Contains(shortTasks, name) {
		return nil, false, nil
	}

	if err != nil {
		return fail("%w", err)
	}

	selected, global := globalEnvironment(root, globals)

	if env != "" && global {
		return fail("select the environment once: with --env or as :%s", env)
	}

	// The environment of --env chooses the platform as well, and stays
	// where it is.
	config, err := file.Resolve(env + selected)

	if err != nil {
		return nil, true, err
	}

	switch {
	case task:
		if words = shortTask(name, target, config); words == nil {
			switch {
			case name == "auth":
				err = fmt.Errorf("there is no auth in the Go commands, which do not sign in for you: sign in with "+
					"the tool of the provider, such as gcloud auth login, aws sso login, az login or docker login, "+
					"and check the tools with %s doctor", rootName)
			case slices.Contains(shortTasks, name):
				err = fmt.Errorf("%s has no task %s; define it under tasks, and see %s task list", config.Path, name, rootName)
			default:
				return nil, false, nil
			}
		}

		target = ""
	case workload:
		words, err = shortWorkload(name, target, env+selected, config)
	case kind != "db":
		err = shortGrouped(kind, name, target, env+selected, rest[used:], config)
		words = slices.Clone(words)
	default:
		words = slices.Concat([]string{"database"}, words)

		if target == "" {
			target, err = onlyDatabase(name, env+selected, config)
		}
	}

	if err != nil {
		return fail("%w", err)
	}

	if env != "" {
		words = shortEnvironment(words, env, task)
	}

	if target != "" {
		words = append(words, target)
	}

	return slices.Concat(globals, words, rest[used:]), true, nil
}

// shortGrouped checks a short environment or secret command, whose address
// is an environment alone: the secret commands need the name of a secret,
// which the commands of Taito CLI 1.x did not.
func shortGrouped(kind, name, target, env string, arguments []string, config project.Effective) error {
	if target != "" {
		return fmt.Errorf("%s takes an environment and no target: %s %s:ENV", name, rootName, name)
	}

	if kind != "secret" || len(arguments) > 0 {
		return nil
	}

	address := name

	if env != "" {
		address += ":" + env
	}

	names := slices.Sorted(maps.Keys(config.Secrets))

	if len(names) == 0 {
		return fmt.Errorf("%s has no secrets", config.Path)
	}

	return fmt.Errorf("name the secret, as in %s %s %s; the secrets are %s", rootName, address, names[0], strings.Join(names, ", "))
}

// shortOpen translates open LINK:ENV, the address of Taito CLI 1.x, to
// open --env ENV LINK. ENV is an environment of the project or local;
// anything else stays a link name, for the open command to report.
func (app *App) shortOpen(root *cobra.Command, args []string) []string {
	rest := withoutGlobals(root, args)
	globals := args[:len(args)-len(rest)]

	if len(rest) != 2 || rest[0] != "open" || app.legacyOpen(args) {
		return args
	}

	split := strings.LastIndex(rest[1], ":")

	if split <= 0 {
		return args
	}

	link, env := rest[1][:split], rest[1][split+1:]
	file, err := app.load()

	if err != nil {
		return args
	}

	switch _, global := globalEnvironment(root, globals); {
	case env == "local" && !global:
		return slices.Concat(globals, []string{"open", link})
	case slices.Contains(file.Environments(), env) && !global:
		return slices.Concat(globals, []string{"open", "--env", env, link})
	default:
		return args
	}
}

// shortTask returns the command of a short task command, or nil when the
// project has no task for it: the task NAME-TARGET, or the task NAME, which
// gets the target as its first argument. A task that a plugin disables in
// the environment counts, so that task run says why it does not run.
func shortTask(name, target string, config project.Effective) []string {
	defined := func(task string) bool {
		_, enabled := config.Tasks[task]
		_, disabled := config.DisabledTasks[task]

		return enabled || disabled
	}

	switch {
	case target != "" && defined(name+"-"+target):
		return []string{"task", "run", name + "-" + target}
	case !defined(name):
		return nil
	case target != "":
		return []string{"task", "run", name, target}
	default:
		return []string{"task", "run", name}
	}
}

// shortEnvironment adds --env to the words of a command. In task run it
// goes before the name of the task, since what follows the name is passed
// on to the task.
func shortEnvironment(words []string, env string, task bool) []string {
	if task {
		return slices.Insert(words, 2, "--env", env)
	}

	return append(words, "--env", env)
}

// shortAddress splits the address of a short command, [TARGET][:ENV], by
// what its parts name: an environment of the project, or a target. The
// environment local is that of the commands without one.
func shortAddress(address string, environments []string) (target, env string, err error) {
	if address == "" {
		return "", "", nil
	}

	local := false

	for _, part := range strings.Split(address, ":") {
		switch {
		case part == "":
			return "", "", errors.New("the address has an empty part; use NAME[:TARGET][:ENV]")
		case part == "local" || slices.Contains(environments, part):
			if env != "" || local {
				return "", "", fmt.Errorf("the address names two environments; use NAME[:TARGET][:ENV]")
			}

			if local = part == "local"; !local {
				env = part
			}
		case target != "":
			return "", "", fmt.Errorf("%q is not an environment of the project (%s); use NAME[:TARGET][:ENV]",
				part, strings.Join(slices.Concat([]string{"local"}, environments), ", "))
		default:
			target = part
		}
	}

	return target, env, nil
}

// shortWorkload returns the command of a short container command: that of
// Compose without an environment, and otherwise that of the platform that
// has the target in the environment.
func shortWorkload(name, target, env string, config project.Effective) ([]string, error) {
	command := shortWorkloads[name]

	if target != "" && !command.target {
		return nil, fmt.Errorf("%s takes no target", name)
	}

	if env == "" {
		return []string{"compose", name}, nil
	}

	if command.local {
		return nil, fmt.Errorf("%s runs the local Compose project and takes no environment", name)
	}

	kubernetes := config.Kubernetes != nil
	cloudRun := config.CloudRun != nil

	if target != "" {
		if kubernetes {
			_, kubernetes = config.Kubernetes.Targets[target]
		}

		if cloudRun {
			_, cloudRun = config.CloudRun.Targets[target]
		}
	}

	switch {
	case kubernetes && name == "status" && target != "":
		return nil, fmt.Errorf("the status of Kubernetes is that of the environment; use %s status:%s", rootName, env)
	case kubernetes:
		return []string{"kubernetes", name}, nil
	case cloudRun && name == "exec":
		return nil, fmt.Errorf("there is no exec for Cloud Run; open a shell with %s shell:%s:%s", rootName, target, env)
	case cloudRun:
		return []string{"cloud-run", name}, nil
	case target != "":
		return nil, fmt.Errorf("%q is not a target of kubernetes or cloudRun in the environment %s of %s", target, env, config.Path)
	default:
		return nil, fmt.Errorf("the environment %s of %s has no kubernetes or cloudRun section", env, config.Path)
	}
}

// onlyDatabase returns the database of a short command without a target:
// the only one of the project.
func onlyDatabase(name, env string, config project.Effective) (string, error) {
	names := slices.Sorted(maps.Keys(config.Databases))

	switch len(names) {
	case 0:
		return "", fmt.Errorf("%s has no databases", config.Path)
	case 1:
		return names[0], nil
	}

	address := names[0]

	if env != "" {
		address += ":" + env
	}

	return "", fmt.Errorf("the project has the databases %s; name one, as in %s %s:%s", strings.Join(names, ", "), rootName, name, address)
}

// globalEnvironment returns the environment that the global options
// select, and whether one of them is --env.
func globalEnvironment(root *cobra.Command, globals []string) (env string, given bool) {
	flags := pflag.NewFlagSet(rootName, pflag.ContinueOnError)
	flags.AddFlagSet(root.PersistentFlags())
	flags.SetOutput(io.Discard)

	// The options are parsed again when the command runs, so the values
	// that this leaves in them do not matter.
	if flags.Parse(slices.Clone(globals)) != nil {
		return "", false
	}

	flag := flags.Lookup("env")

	return flag.Value.String(), flag.Changed
}
