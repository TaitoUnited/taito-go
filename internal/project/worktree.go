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
	// Offset is what was added to each port of the main checkout.
	Offset int
	// Ports are the ports of this computer that the services of the
	// Compose files publish in the worktree, by service: for each the
	// first port that it publishes.
	Ports map[string]int
}
