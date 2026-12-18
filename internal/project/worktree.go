package project

// Worktree is the linked git worktree whose local stack a configuration
// describes: the names and ports of the configuration are those of the
// worktree, not of the main checkout.
type Worktree struct {
	// Instance is the number of the worktree, from 1.
	Instance int
	// Name is the short name of the worktree, which the Compose project
	// name ends with.
	Name string
	// Root is the directory of the worktree, and Common the directory of
	// the repository that every worktree shares.
	Root, Common string
	// MainProject is the Compose project name that taito.yaml sets, which
	// is that of the main checkout. It is empty when taito.yaml sets none.
	MainProject string
	// Shared is the stack of the services that every worktree shares, or
	// nil when the worktree runs every service itself.
	Shared *SharedStack `json:"-" yaml:"-"`
	// Stack tells that the configuration is that of the shared stack
	// itself, and not of a worktree.
	Stack bool
	// Base is the configuration before it was changed for the worktree:
	// that of the main checkout, with the taito.yaml of the worktree.
	Base *Effective `json:"-" yaml:"-"`
	// Offset is what was added to each port of the main checkout.
	Offset int
	// Ports are the ports of this computer that the services of the
	// Compose files publish in the worktree, by service: for each the
	// first port that it publishes.
	Ports map[string]int
}

// SharedStack is the Compose project of the services that every worktree
// of a repository shares (compose.worktrees.shared).
type SharedStack struct {
	// Project is its Compose project name, and Network the name of its
	// network, which the services of each worktree join.
	Project, Network string
	// Instance is the number of the stack, which its ports are moved by
	// like those of a worktree, and Offset what is added to each port.
	Instance, Offset int
	// Services are the Compose services that it runs.
	Services []string
	// Databases are the databases of the worktree on its servers.
	Databases []SharedDatabase
}

// SharedDatabase is the database of a worktree on a shared server.
type SharedDatabase struct {
	// Alias is the name of the database under databases, Service the
	// Compose service of its server, Name the name of the database of the
	// worktree, and User the user of database connections.
	Alias, Service, Name, User string
}
