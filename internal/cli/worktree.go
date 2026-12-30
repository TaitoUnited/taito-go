package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
	"github.com/TaitoUnited/taito-go/internal/worktree"
)

const (
	// worktreeVariable does what --worktree does, for a terminal that is
	// kept for one worktree.
	worktreeVariable = "TAITO_WORKTREE"
	// instanceVariable sets the number of the checkout, for two clones of
	// a repository, which git does not know as worktrees of each other. 0
	// runs a linked worktree as the main checkout.
	instanceVariable = project.TaitoInstance
)

// worktreeDirectory returns the directory of the git worktree name that
// corresponds to directory, a directory of another checkout of the same
// repository: the same path below the root of the worktree when it exists
// there, and its root otherwise.
func worktreeDirectory(directory, name string) (string, error) {
	tree, found := worktree.Detect(directory)

	if !found {
		return "", fmt.Errorf(
			"--worktree needs a git repository, and %s is not in one", directory,
		)
	}

	root := ""

	if name == worktree.MainName {
		if root = tree.Main(); root == "" {
			return "", fmt.Errorf(
				"the repository at %s is bare: it has no main checkout",
				tree.Common,
			)
		}
	}

	entries, err := worktree.Entries(tree.Common)

	if err != nil {
		return "", err
	}

	for _, entry := range entries {
		if root == "" && entry.Name == name {
			root = entry.Path
		}
	}

	// A worktree that has run no command yet has no entry.
	for _, linked := range worktree.Linked(tree.Common) {
		if root == "" && filepath.Base(linked) == name {
			root = linked
		}
	}

	if root == "" {
		return "", fmt.Errorf(
			"the repository has no git worktree named %q: its worktrees are %s",
			name, strings.Join(ops.WorktreeNames(tree), ", "),
		)
	}

	if _, err := os.Stat(root); err != nil {
		return "", fmt.Errorf(
			"the git worktree %s is gone: %s does not exist; %s compose prune removes what it left",
			name, root, rootName,
		)
	}

	resolved, err := filepath.EvalSymlinks(directory)

	if err != nil {
		resolved = directory
	}

	// The project may be in a directory of the repository.
	if below, err := filepath.Rel(tree.Root, resolved); err == nil && filepath.IsLocal(below) {
		if _, err := os.Stat(filepath.Join(root, below)); err == nil {
			return filepath.Join(root, below), nil
		}
	}

	return root, nil
}

// inWorktree returns config as the linked git worktree of its project
// runs it, with names and ports of its own, and tells once which worktree
// the command runs in. The main checkout, and an environment that is not
// local, get config as it is.
func (app *App) inWorktree(config project.Effective) (project.Effective, error) {
	if !ops.WorktreeApplies(config) {
		return config, nil
	}

	tree, found := worktree.Detect(config.Directory)
	override, numbered := os.LookupEnv(instanceVariable)

	if numbered {
		number, err := strconv.Atoi(override)

		if err != nil || number < 0 {
			return config, fmt.Errorf(
				"%s must be a number from 0, not %q",
				instanceVariable,
				override,
			)
		}

		if number == 0 {
			return config, nil
		}

		// A clone is numbered by hand, and named after its directory.
		if !found || !tree.Linked {
			tree = worktree.Tree{Root: config.Directory, Common: tree.Common, Linked: true}
			name := worktree.NameWithout(
				config.Directory, ops.WorktreeBase(config, tree)+"-",
				func(name string) bool { return name == worktree.SharedName },
			)

			return app.applyWorktree(config, tree, worktree.Entry{
				Instance: number, Name: name, Path: config.Directory,
			})
		}
	}

	if !found || !tree.Linked {
		return config, nil
	}

	// A worktree directory is often named after the project.
	entry, err := worktree.Register(tree, ops.WorktreeBase(config, tree)+"-")

	if err != nil {
		return config, fmt.Errorf("number the git worktree %s: %w", tree.Root, err)
	}

	if numbered {
		entry.Instance, _ = strconv.Atoi(override)
	}

	return app.applyWorktree(config, tree, entry)
}

func (app *App) applyWorktree(
	config project.Effective,
	tree worktree.Tree,
	entry worktree.Entry,
) (project.Effective, error) {
	var (
		shared worktree.Entry
		err    error
	)

	// The stack of compose.worktrees.shared has a number of its own, in
	// the registry of the repository.
	if len(config.Compose.SharedServices()) > 0 && tree.Common != "" && entry.Path == tree.Root {
		if shared, err = worktree.RegisterShared(tree.Common); err != nil {
			return config, fmt.Errorf("number the stack that the git worktrees share: %w", err)
		}
	}

	config, err = ops.ApplyWorktree(config, tree, entry, shared)

	// The names of the stack are known also when its ports are not: a
	// command that lists or removes it needs no more.
	if err != nil && app.anyStack && config.Worktree != nil {
		err, app.unmoved = nil, true
	}

	if err != nil || config.Worktree == nil {
		return config, err
	}

	// The cleanup removes what is recorded here. A command that only
	// reads or plans creates nothing, and records nothing.
	records := app.records && tree.Common != ""

	// The cleanup drops the databases of the worktree on the shared
	// servers, and removes the shared stack with the last worktree.
	if stack := config.Worktree.Shared; stack != nil && records {
		if !slices.Contains(shared.Projects, stack.Project) {
			if err := worktree.SetShared(tree.Common, stack.Project); err != nil {
				return config, err
			}
		}

		databases := make([]worktree.Database, 0, len(stack.Databases))

		for _, database := range stack.Databases {
			databases = append(databases, worktree.Database{
				Project: stack.Project, Service: database.Service, Name: database.Name,
			})
		}

		if err := worktree.AddDatabases(tree.Common, tree.Root, databases); err != nil {
			return config, err
		}
	}

	// The cleanup finds the stack by its name after the worktree is gone.
	if records && !slices.Contains(entry.Projects, config.Compose.ProjectName) {
		if err := worktree.AddProject(
			tree.Common,
			tree.Root,
			config.Compose.ProjectName,
		); err != nil {
			return config, err
		}
	}

	app.worktreeNote.Do(func() {
		// On stderr, so that JSON and piped output stay as they are.
		_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Muted, Text: fmt.Sprintf(
			"Worktree %s (instance %d)", entry.Name, entry.Instance,
		)})

		// A reminder costs one read of the registry, and no Docker call.
		entries, _ := worktree.Entries(tree.Common)

		if gone := len(slices.DeleteFunc(entries, worktree.Entry.Exists)); gone > 0 {
			_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Muted, Text: fmt.Sprintf(
				"%d removed %s may have left containers and volumes: see '%s compose list'",
				gone, oneOrMany(gone, "worktree", "worktrees"), rootName,
			)})
		}
	})

	return config, nil
}
