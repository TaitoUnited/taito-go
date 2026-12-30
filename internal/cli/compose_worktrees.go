package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
	"github.com/TaitoUnited/taito-go/internal/worktree"
)

// worktreeStack is the local stack of one checkout of the repository, as
// compose list shows it.
type worktreeStack struct {
	// Name is main for the main checkout, and what --worktree takes.
	Name     string   `json:"name"`
	Instance int      `json:"instance"`
	Path     string   `json:"path"`
	Projects []string `json:"composeProjects"`
	// PortOffset is what the checkout adds to each port of the main
	// checkout.
	PortOffset int `json:"portOffset"`
	// Exists is false for a worktree whose directory is gone.
	Exists bool `json:"exists"`
	// Status is what Docker Compose reports for the stack, such as
	// running(2), or empty when it has no containers or Docker did not
	// answer.
	Status  string `json:"status,omitempty"`
	Current bool   `json:"current"`
	// Shared marks the stack of compose.worktrees.shared, which every
	// worktree uses and which has no directory.
	Shared bool `json:"shared,omitempty"`
	// Databases are the databases of the worktree on shared servers.
	Databases []string `json:"databases,omitempty"`

	databases []worktree.Database
}

// worktreeStacks returns the stacks of the repository that the project of
// config is in: the main checkout, and each linked worktree that has an
// instance number.
func (app *App) worktreeStacks(
	cmd *cobra.Command,
	config project.Effective,
) (worktree.Tree, []worktreeStack, error) {
	tree, found := worktree.Detect(config.Directory)

	if !found {
		return tree, nil, fmt.Errorf(
			"%s is not in a git repository, so it has no worktrees", config.Directory,
		)
	}

	entries, err := worktree.Entries(tree.Common)

	if err != nil {
		return tree, nil, err
	}

	// The name of the main checkout is known when taito.yaml sets it:
	// otherwise Docker Compose names it after its directory.
	main := config.Compose.ProjectName

	if config.Worktree != nil {
		main = config.Worktree.MainProject
	}

	stacks := []worktreeStack{
		{
			Name:    worktree.MainName,
			Path:    tree.Main(),
			Exists:  tree.Main() != "",
			Current: !tree.Linked,
		},
	}

	if main != "" {
		stacks[0].Projects = []string{main}
	}

	step := config.Compose.PortStep()

	for _, entry := range entries {
		stack := worktreeStack{
			Name: entry.Name, Instance: entry.Instance, Path: entry.Path, Projects: entry.Projects,
			PortOffset: entry.Instance * step, Exists: entry.Exists(),
			Current: tree.Linked && entry.Path == tree.Root && !entry.Shared,
			Shared:  entry.Shared, databases: entry.Databases,
		}

		for _, database := range entry.Databases {
			stack.Databases = append(stack.Databases, database.Name)
		}

		stacks = append(stacks, stack)
	}

	// One call tells what runs; without Docker the list still shows.
	list := process.New(config.Directory, "docker", "compose", "ls", "--all", "--format", "json")

	if output, err := app.Runner.Output(cmd.Context(), list, io.Discard); err == nil {
		var running []struct{ Name, Status string }

		if json.Unmarshal(output, &running) == nil {
			for index, stack := range stacks {
				for _, found := range running {
					if slices.Contains(stack.Projects, found.Name) {
						stacks[index].Status = found.Status
					}
				}
			}
		}
	}

	return tree, stacks, nil
}

func (app *App) composeListCommand() *cobra.Command {
	return app.command(spec{
		use:      "list",
		short:    "List the local stacks of the git worktrees of the repository",
		anyStack: true,
		args:     cobra.NoArgs,
		json:     true,
		long: "List shows the local stack of each checkout of the repository: the main checkout, and every\n" +
			"linked git worktree in which a " + rootName + " command has run. For each it gives the name that\n" +
			"--worktree takes, the number of the worktree, what the worktree adds to each port of the main\n" +
			"checkout, the Compose project name, what Docker Compose reports for the stack, and the\n" +
			"directory. A worktree whose directory is gone is marked: '" + rootName + " compose prune'\n" +
			"removes what it left.",
		example: examples(
			rootName+" compose list",
			rootName+" compose list --output json",
		),
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			if config.Compose == nil || config.Environment != project.LocalEnvironment {
				return usageErrorf(
					cmd,
					"compose list shows the stacks of local: it needs a compose "+
						"section, and no --env of another environment",
				)
			}

			_, stacks, err := app.worktreeStacks(cmd, config)

			if err != nil {
				return err
			}

			list := worktreeList{SchemaVersion: 1, Worktrees: stacks}

			return app.writeValue(list, func(out io.Writer) error {
				table := ui.Table{
					Border: true,
					Header: []string{
						"Worktree",
						"Instance",
						"Ports",
						"Compose project",
						"Status",
						"Directory",
					},
				}
				gone, databases := 0, false

				for _, stack := range stacks {
					databases = databases || len(stack.Databases) > 0
				}

				if databases {
					table.Header = slices.Insert(table.Header, 4, "Databases")
				}

				for _, stack := range stacks {
					name, status := stack.Name, stack.Status

					if stack.Current {
						name += " (here)"
					}

					if stack.Shared {
						name += " (by every worktree)"
					}

					if !stack.Exists {
						status = strings.TrimSpace("gone " + status)
						gone++
					}

					row := []string{
						name, strconv.Itoa(stack.Instance), "+" + strconv.Itoa(stack.PortOffset),
						strings.Join(stack.Projects, ", "), status, stack.Path,
					}

					if databases {
						row = slices.Insert(row, 4, strings.Join(stack.Databases, ", "))
					}

					table.Row(row...)
				}

				blocks := []ui.Block{&table}

				if gone > 0 {
					blocks = append(blocks, ui.Paragraph{Text: fmt.Sprintf(
						"%d of the worktrees %s gone. Run '%s compose prune' to remove the containers, "+
							"volumes and images that %s left.",
						gone,
						oneOrMany(gone, "is", "are"),
						rootName,
						oneOrMany(gone, "it", "they"),
					)})
				}

				return ui.Write(out, blocks...)
			})
		},
	})
}

func oneOrMany(count int, one, many string) string {
	if count == 1 {
		return one
	}

	return many
}

func (app *App) composePruneCommand() *cobra.Command {
	yes := false

	return app.command(spec{
		use:      "prune",
		anyStack: true,
		short:    "Remove the local stacks of git worktrees that are gone",
		args:     cobra.NoArgs,
		plan:     true,
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&yes, "yes", false, "remove without asking")
		},
		long: "Prune removes what the local stacks of removed git worktrees left on this computer: their\n" +
			"containers, networks, volumes, with the data of their databases, and the images that Docker\n" +
			"Compose built for them. It runs docker compose down --volumes --remove-orphans --rmi local for\n" +
			"each Compose project name that was started in a worktree whose directory no longer exists, and\n" +
			"frees the number of the worktree.\n\n" +
			"It never touches the main checkout, and leaves every worktree that still exists alone. To\n" +
			"remove the stack of a worktree that exists, name it: '" + rootName + " --worktree NAME compose prune'.\n" +
			"It lists what it removes and asks once, unless --yes is given.",
		example: examples(
			rootName+" compose prune",
			"# See what it would remove",
			rootName+" compose prune --plan",
			"# Remove the stack of a worktree before git worktree remove",
			rootName+" --worktree fix-login compose prune --yes",
		),
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			if config.Compose == nil || config.Environment != project.LocalEnvironment {
				return usageErrorf(
					cmd,
					"compose prune removes stacks of local: it needs a compose "+
						"section, and no --env of another environment",
				)
			}

			tree, stacks, err := app.worktreeStacks(cmd, config)

			if err != nil {
				return err
			}

			// A worktree that exists is removed only when it is named.
			selected := cmp.Or(app.worktree, os.Getenv(worktreeVariable))
			named := selected != "" && tree.Linked

			// The shared stack goes with the last worktree.
			shared := slices.DeleteFunc(slices.Clone(stacks), func(stack worktreeStack) bool {
				return !stack.Shared
			})
			worktrees := 0

			for _, stack := range stacks {
				if stack.Instance > 0 && !stack.Shared {
					worktrees++
				}
			}

			removed := func(stack worktreeStack) bool {
				switch {
				case stack.Instance == 0 || stack.Shared:
					return false
				case named:
					return stack.Current
				}

				return !stack.Exists
			}
			// What the stacks that stay use is not removed with another
			// stack that has recorded the same name.
			kept := keptResources(stacks, removed)
			stacks = slices.DeleteFunc(stacks, func(stack worktreeStack) bool {
				return !removed(stack)
			})

			if selected != "" && !tree.Linked {
				return usageErrorf(
					cmd,
					"compose prune never removes the stack of the main checkout: "+
						"use '%s compose down --volumes' there",
					rootName,
				)
			}

			var (
				commands []process.Command
				names    []string
			)

			down := func(name string) process.Command {
				return process.New(
					config.Directory, "docker", "compose", "--project-name", name,
					"down", "--volumes", "--remove-orphans", "--rmi", "local",
				)
			}
			last := len(stacks) > 0 && len(stacks) == worktrees

			// The shared stack goes with the last worktree, and its name
			// is then free to remove.
			if last {
				kept = keptNames{projects: mainProjects(config)}
			}

			var skipped []string

			// started are the shared projects whose containers run.
			var started []string

			for _, stack := range stacks {
				names = append(names, stack.Name)

				for _, name := range stack.Projects {
					if slices.Contains(kept.projects, name) {
						skipped = append(skipped, "the Compose project "+name)

						continue
					}

					commands = append(commands, down(name))
				}

				// The shared servers go with their databases.
				for _, database := range stack.databases {
					if last {
						continue
					}

					if slices.Contains(kept.databases, database) {
						skipped = append(skipped, "the database "+database.Name)

						continue
					}

					if !slices.Contains(started, database.Project) {
						started = append(started, database.Project)
						commands = append(
							commands,
							ops.SharedStartCommand(config.Directory, database.Project),
						)
					}

					commands = append(commands, ops.SharedDropCommand(
						config.Directory, database.Project, database.Service, database.Name,
					))
				}
			}

			if !last {
				shared = nil
			}

			for _, stack := range shared {
				for _, name := range stack.Projects {
					commands = append(commands, down(name))
				}
			}

			if len(skipped) > 0 {
				writeNote(
					app.Stderr,
					ui.Warn,
					"Left %s, which another stack uses too: remove it by hand when it is not needed.",
					strings.Join(skipped, ", "),
				)
			}

			if app.plan {
				return app.writePlan(newProcessPlan(config, app.planToolsImage(commands), commands))
			}

			if len(stacks) == 0 {
				return ui.Write(app.Stdout, ui.Status{
					Tone: ui.Good,
					Text: "Nothing to remove: every worktree with a stack still exists.",
				})
			}

			if !yes {
				if err := app.confirmChange(cmd, fmt.Sprintf(
					"Remove the containers, volumes (with database data) and built images of the %s %s",
					oneOrMany(len(names), "worktree", "worktrees"),
					strings.Join(names, ", "),
				)); err != nil {
					return err
				}
			}

			// A worktree that was created, or came back, while the question
			// waited may use what this would remove.
			if _, current, err := app.worktreeStacks(cmd, config); err != nil {
				return err
			} else if changed := worktreesChanged(current, stacks, worktrees); changed != "" {
				return fmt.Errorf(
					"the git worktrees changed while the cleanup waited (%s): run the command again",
					changed,
				)
			}

			if err := app.execute(cmd.Context(), config, commands); err != nil {
				return err
			}

			for _, stack := range stacks {
				if err := worktree.Forget(tree.Common, stack.Path); err != nil {
					return err
				}
			}

			if len(shared) > 0 {
				if err := worktree.ForgetShared(tree.Common); err != nil {
					return err
				}
			}

			return ui.Write(app.Stdout, ui.Status{Tone: ui.Good, Text: fmt.Sprintf(
				"Removed the %s of %s.",
				oneOrMany(len(names), "stack", "stacks"),
				strings.Join(names, ", "),
			)})
		},
	})
}

// worktreeList is the JSON form of compose list.
type worktreeList struct {
	SchemaVersion int             `json:"schemaVersion"`
	Worktrees     []worktreeStack `json:"worktrees"`
}

// keptNames are the Compose projects and the databases that the stacks
// which a cleanup leaves have recorded.
type keptNames struct {
	projects  []string
	databases []worktree.Database
}

// keptResources returns what the stacks that removed does not name have
// recorded: the main checkout, the shared stack and the other worktrees.
func keptResources(stacks []worktreeStack, removed func(worktreeStack) bool) keptNames {
	var kept keptNames

	for _, stack := range stacks {
		if !removed(stack) {
			kept.projects = append(kept.projects, stack.Projects...)
			kept.databases = append(kept.databases, stack.databases...)
		}
	}

	return kept
}

// mainProjects are the Compose project names of the main checkout.
func mainProjects(config project.Effective) []string {
	name := config.Compose.ProjectName

	if config.Worktree != nil {
		name = config.Worktree.MainProject
	}

	if name == "" {
		return nil
	}

	return []string{name}
}

// worktreesChanged tells what changed between the stacks that a cleanup
// decided to remove and the stacks now: a worktree that is new, or one of
// removed that exists again. count is the number of worktrees before.
func worktreesChanged(current, removed []worktreeStack, count int) string {
	worktrees := 0

	for _, stack := range current {
		if stack.Instance > 0 && !stack.Shared {
			worktrees++
		}

		for _, old := range removed {
			if stack.Path == old.Path && stack.Exists && !old.Exists {
				return "the worktree " + stack.Name + " exists again"
			}
		}
	}

	if worktrees != count {
		return "a worktree got a stack"
	}

	return ""
}
