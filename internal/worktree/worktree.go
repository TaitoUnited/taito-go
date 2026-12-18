// Package worktree finds the git worktree that a project directory is in,
// and numbers the linked worktrees of a repository, so that each runs a
// local stack of its own next to the others.
//
// It reads the files of git and runs no program: a linked worktree has a
// file .git that names its directory under worktrees/ of the main
// repository, which has a file commondir.
package worktree

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// MainName is the name of the main checkout, which has no instance of its
// own: it is instance 0.
const MainName = "main"

// maxName is the longest name of a worktree, which the Compose project
// name and other names carry as a suffix.
const maxName = 24

// Tree is a checkout of a repository.
type Tree struct {
	// Root is the directory of the checkout.
	Root string
	// Common is the directory of the repository that every worktree
	// shares: .git of the main checkout.
	Common string
	// Linked tells whether the checkout is a linked worktree, and not the
	// main checkout.
	Linked bool
}

// Detect returns the checkout that directory is in. found is false outside
// a git repository, and in one that this package cannot read, such as a
// submodule.
func Detect(directory string) (tree Tree, found bool) {
	directory, err := filepath.Abs(directory)

	if err != nil {
		return Tree{}, false
	}

	if resolved, err := filepath.EvalSymlinks(directory); err == nil {
		directory = resolved
	}

	for {
		marker := filepath.Join(directory, ".git")

		switch info, err := os.Lstat(marker); {
		case err != nil:
		case info.IsDir():
			return Tree{Root: directory, Common: marker}, true
		default:
			common, linked := commonDirectory(marker)

			return Tree{Root: directory, Common: common, Linked: true}, linked
		}

		parent := filepath.Dir(directory)

		if parent == directory {
			return Tree{}, false
		}

		directory = parent
	}
}

// commonDirectory returns the common directory of the linked worktree
// whose .git file is marker.
func commonDirectory(marker string) (string, bool) {
	private, found := readPath(marker, "gitdir:", filepath.Dir(marker))

	if !found {
		return "", false
	}

	// A submodule has a .git file too, and no commondir.
	common, found := readPath(filepath.Join(private, "commondir"), "", private)

	if !found {
		return "", false
	}

	if resolved, err := filepath.EvalSymlinks(common); err == nil {
		common = resolved
	}

	return common, true
}

// readPath reads the path that a one-line file of git holds after prefix,
// relative to base.
func readPath(file, prefix, base string) (string, bool) {
	data, err := os.ReadFile(file)

	if err != nil {
		return "", false
	}

	line, _, _ := strings.Cut(string(data), "\n")
	value, found := strings.CutPrefix(strings.TrimSpace(line), prefix)
	value = strings.TrimSpace(value)

	if !found || value == "" {
		return "", false
	}

	if !filepath.IsAbs(value) {
		value = filepath.Join(base, value)
	}

	return filepath.Clean(value), true
}

// Main returns the directory of the main checkout of the repository of
// tree, or "" for a bare repository.
func (tree Tree) Main() string {
	if !tree.Linked {
		return tree.Root
	}

	if filepath.Base(tree.Common) != ".git" {
		return ""
	}

	return filepath.Dir(tree.Common)
}

// Linked returns the directories of the linked worktrees that git knows
// of the repository with the common directory common, whether they still
// exist or not.
func Linked(common string) []string {
	entries, err := os.ReadDir(filepath.Join(common, "worktrees"))

	if err != nil {
		return nil
	}

	var roots []string

	for _, entry := range entries {
		private := filepath.Join(common, "worktrees", entry.Name())

		// gitdir holds the path of the .git file of the worktree.
		if marker, found := readPath(filepath.Join(private, "gitdir"), "", private); found {
			root := filepath.Dir(marker)

			if resolved, err := filepath.EvalSymlinks(root); err == nil {
				root = resolved
			}

			roots = append(roots, root)
		}
	}

	return roots
}

// Entry is a linked worktree that got an instance number.
type Entry struct {
	// Instance is the number of the worktree, from 1. The main checkout is
	// instance 0 and has no entry.
	Instance int `json:"instance"`
	// Name is the short name of the worktree: what Compose project names
	// carry as a suffix, and what --worktree takes.
	Name string `json:"name"`
	// Path is the directory of the worktree.
	Path string `json:"path"`
	// Projects are the Compose project names of the stacks that were
	// started in the worktree, for the cleanup after it is gone.
	Projects []string `json:"projects,omitempty"`
	// Databases are the databases that the worktree got on shared servers,
	// for the cleanup.
	Databases []Database `json:"databases,omitempty"`
	// Shared marks the entry of the stack that the worktrees share, which
	// has a number for its ports, the name SharedName and no directory.
	Shared bool `json:"shared,omitempty"`
}

// Database is a database of a worktree on a shared server: the Compose
// project and service of the server, and the name of the database.
type Database struct {
	Project string `json:"project"`
	Service string `json:"service"`
	Name    string `json:"name"`
}

// SharedName is the name of the stack that the worktrees share. No
// worktree gets it.
const SharedName = "shared"

// Exists tells whether the worktree of the entry is still there.
func (entry Entry) Exists() bool {
	if entry.Shared {
		return true
	}

	// Only a worktree that is known to be gone counts as gone: one that
	// cannot be read, for its permissions or its file system, may be
	// there, and its stack is not for the cleanup to remove.
	_, err := os.Lstat(filepath.Join(entry.Path, ".git"))

	return !errors.Is(err, fs.ErrNotExist)
}

// registry is the file of the common directory that numbers the linked
// worktrees. Every worktree sees it, and it goes away with the repository.
type registry struct {
	Entries []Entry `json:"worktrees"`
}

func registryPath(common string) string {
	return filepath.Join(common, "taito", "instances.json")
}

// Entries returns the linked worktrees of the repository that have an
// instance number, by number.
func Entries(common string) ([]Entry, error) {
	data, err := read(common)

	return data.Entries, err
}

func read(common string) (registry, error) {
	var data registry

	content, err := os.ReadFile(registryPath(common))

	if errors.Is(err, fs.ErrNotExist) {
		return data, nil
	}

	if err != nil {
		return data, err
	}

	if err := json.Unmarshal(content, &data); err != nil {
		return data, fmt.Errorf("read %s: %w", registryPath(common), err)
	}

	slices.SortFunc(
		data.Entries,
		func(a, b Entry) int { return cmp.Compare(a.Instance, b.Instance) },
	)

	return data, nil
}

// update changes the registry under a lock, so that two commands that
// start at the same time in two worktrees get two numbers.
func update(common string, change func(*registry) error) error {
	directory := filepath.Dir(registryPath(common))

	if err := os.MkdirAll(directory, 0o755); err != nil { //nolint:gosec // inside .git
		return err
	}

	lock, err := os.OpenFile(
		filepath.Join(directory, "instances.lock"),
		os.O_CREATE|os.O_RDWR,
		0o600,
	)

	if err != nil {
		return err
	}

	// Closing the file releases the lock.
	defer lock.Close()

	descriptor := int(lock.Fd()) //nolint:gosec // a file descriptor fits an int

	if err := syscall.Flock(descriptor, syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", lock.Name(), err)
	}

	data, err := read(common)

	if err != nil {
		return err
	}

	before, _ := json.Marshal(data)

	if err := change(&data); err != nil {
		return err
	}

	content, err := json.MarshalIndent(data, "", "  ")

	if err != nil || string(before) == string(mustCompact(content)) {
		return err
	}

	temporary := registryPath(common) + ".tmp"

	if err := os.WriteFile(
		temporary,
		append(content, '\n'),
		0o644,
	); err != nil { //nolint:gosec // no secrets
		return err
	}

	return os.Rename(temporary, registryPath(common))
}

func mustCompact(content []byte) []byte {
	var data registry

	_ = json.Unmarshal(content, &data)
	compact, _ := json.Marshal(data)

	return compact
}

// Register returns the entry of the linked worktree tree, and gives it the
// lowest free instance number and a name when it has none. A worktree that
// is gone keeps its number until Forget, because its stack may still run.
//
// prefix is left out of the name: the name of the project and a dash, for
// a worktree directory that is named after the project. The names of the
// repository stay unique, so that the names made from them are.
func Register(tree Tree, prefix string) (Entry, error) {
	if !tree.Linked {
		return Entry{}, errors.New("the main checkout has no instance of its own")
	}

	// Most commands find the entry, and take no lock.
	if data, err := read(tree.Common); err == nil {
		if index := data.find(tree.Root); index >= 0 {
			return data.Entries[index], nil
		}
	}

	var entry Entry

	err := update(tree.Common, func(data *registry) error {
		if index := data.find(tree.Root); index >= 0 {
			entry = data.Entries[index]

			return nil
		}

		entry = Entry{Instance: 1, Path: tree.Root}

		for slices.ContainsFunc(data.Entries, func(other Entry) bool {
			return other.Instance == entry.Instance
		}) {
			entry.Instance++
		}

		entry.Name = NameWithout(tree.Root, prefix, func(name string) bool {
			return name == MainName || name == SharedName ||
				slices.ContainsFunc(data.Entries, func(other Entry) bool {
					return other.Name == name
				})
		})
		data.Entries = append(data.Entries, entry)

		return nil
	})

	return entry, err
}

// RegisterShared returns the entry of the stack that the worktrees share,
// and gives it the lowest free instance number when it has none.
func RegisterShared(common string) (Entry, error) {
	shared := func(entry Entry) bool { return entry.Shared }

	if data, err := read(common); err == nil {
		if index := slices.IndexFunc(data.Entries, shared); index >= 0 {
			return data.Entries[index], nil
		}
	}

	var entry Entry

	err := update(common, func(data *registry) error {
		if index := slices.IndexFunc(data.Entries, shared); index >= 0 {
			entry = data.Entries[index]

			return nil
		}

		entry = Entry{Instance: 1, Name: SharedName, Shared: true}

		for slices.ContainsFunc(data.Entries, func(other Entry) bool {
			return other.Instance == entry.Instance
		}) {
			entry.Instance++
		}

		data.Entries = append(data.Entries, entry)

		return nil
	})

	return entry, err
}

// SetShared records the Compose project name of the shared stack.
func SetShared(common, name string) error {
	return update(common, func(data *registry) error {
		for index, entry := range data.Entries {
			if entry.Shared && !slices.Contains(entry.Projects, name) {
				data.Entries[index].Projects = append(data.Entries[index].Projects, name)
			}
		}

		return nil
	})
}

// ForgetShared removes the entry of the shared stack.
func ForgetShared(common string) error {
	return update(common, func(data *registry) error {
		data.Entries = slices.DeleteFunc(
			data.Entries,
			func(entry Entry) bool { return entry.Shared },
		)

		return nil
	})
}

// AddDatabases records databases that the worktree at root got on shared
// servers.
func AddDatabases(common, root string, databases []Database) error {
	missing := func(data registry) []Database {
		index := data.find(root)

		if index < 0 {
			return nil
		}

		return slices.DeleteFunc(slices.Clone(databases), func(database Database) bool {
			return slices.Contains(data.Entries[index].Databases, database)
		})
	}

	if data, err := read(common); err == nil && len(missing(data)) == 0 {
		return nil
	}

	return update(common, func(data *registry) error {
		if added := missing(*data); len(added) > 0 {
			index := data.find(root)
			data.Entries[index].Databases = append(data.Entries[index].Databases, added...)
		}

		return nil
	})
}

func (data registry) find(root string) int {
	if root == "" {
		return -1
	}

	return slices.IndexFunc(data.Entries, func(entry Entry) bool { return entry.Path == root })
}

// AddProject records that the Compose project name was started in the
// worktree at root.
func AddProject(common, root, name string) error {
	if data, err := read(common); err == nil {
		if index := data.find(
			root,
		); index < 0 ||
			slices.Contains(data.Entries[index].Projects, name) {
			return nil
		}
	}

	return update(common, func(data *registry) error {
		if index := data.find(
			root,
		); index >= 0 &&
			!slices.Contains(data.Entries[index].Projects, name) {
			data.Entries[index].Projects = append(data.Entries[index].Projects, name)
			slices.Sort(data.Entries[index].Projects)
		}

		return nil
	})
}

// Forget removes the entry of the worktree at root, which frees its
// instance number.
func Forget(common, root string) error {
	return update(common, func(data *registry) error {
		data.Entries = slices.DeleteFunc(data.Entries, func(entry Entry) bool {
			return entry.Path == root
		})

		return nil
	})
}

// Name returns the short name of the worktree at root: the name of its
// directory in lower case, with what a Compose project name does not take
// replaced by "-". A name that is long, or that taken reports as used, gets
// a suffix from the path.
func Name(root string, taken func(string) bool) string {
	return NameWithout(root, "", taken)
}

// NameWithout is Name without prefix at the start of the name, when
// something follows it.
func NameWithout(root, prefix string, taken func(string) bool) string {
	name := strings.Trim(strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r - 'A' + 'a'
		}

		return '-'
	}, filepath.Base(root)), "-")

	for strings.Contains(name, "--") {
		name = strings.ReplaceAll(name, "--", "-")
	}

	if short, found := strings.CutPrefix(name, prefix); found && prefix != "" && short != "" {
		name = short
	}

	name = cmp.Or(name, "worktree")

	if len(name) <= maxName && !taken(name) {
		return name
	}

	sum := sha256.Sum256([]byte(root))
	suffix := "-" + hex.EncodeToString(sum[:])[:6]

	if len(name) > maxName-len(suffix) {
		name = strings.TrimRight(name[:maxName-len(suffix)], "-")
	}

	return name + suffix
}
