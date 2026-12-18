package cli

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// approvalLifetime is how long the approval of a command line waits for
// the command: the time that a person has to answer the question of the
// agent program.
const approvalLifetime = 10 * time.Minute

// approval records that a person was asked to approve a command line.
type approval struct {
	// Root is the directory of the project and Args the command line.
	Root    string    `json:"root"`
	Args    []string  `json:"args"`
	Created time.Time `json:"created"`
	Expires time.Time `json:"expires"`
}

// now is the clock, which the tests replace.
var now = time.Now

// approvalsDirectory is where the approvals wait: .taito/approvals in
// TAITO_HOME, or in the home directory. It is outside the project, so
// that nothing of it gets committed.
func approvalsDirectory() string {
	home := cmp.Or(os.Getenv("TAITO_HOME"), os.Getenv("HOME"))

	if home == "" {
		home, _ = os.UserHomeDir()
	}

	if home == "" {
		return ""
	}

	return filepath.Join(home, ".taito", "approvals")
}

// approvalKey names the approval of the command line args in the project
// directory root.
func approvalKey(root string, args []string) string {
	sum := sha256.Sum256([]byte(resolvedRoot(root) + "\x00" + strings.Join(args, "\x00")))

	return hex.EncodeToString(sum[:16])
}

// writeRecord writes an approval record so that a reader sees all of it
// or none of it.
func writeRecord(path string, record any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	data, err := json.Marshal(record)

	if err != nil {
		return err
	}

	temporary, err := os.CreateTemp(filepath.Dir(path), ".record-*")

	if err != nil {
		return err
	}

	defer func() { _ = os.Remove(temporary.Name()) }()

	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()

		return err
	}

	if err := temporary.Close(); err != nil {
		return err
	}

	return os.Rename(temporary.Name(), path)
}

// claimRecord takes the approval record at path for this process and
// returns its content: of the processes that claim a record at once, one
// gets it. A record that cannot be taken away is not an approval.
func claimRecord(path string) ([]byte, bool) {
	claimed := fmt.Sprintf("%s.%d.claimed", path, os.Getpid())

	if err := os.Rename(path, claimed); err != nil {
		return nil, false
	}

	data, err := os.ReadFile(claimed) //nolint:gosec // The path is built from a hash.

	if os.Remove(claimed) != nil || err != nil {
		return nil, false
	}

	return data, true
}

// resolvedRoot is the directory root without its symbolic links.
func resolvedRoot(root string) string {
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		return resolved
	}

	return root
}

// expectApproval records that a person is asked to approve the command
// line args in root. The command passes the policy once when it runs
// within approvalLifetime.
func expectApproval(root string, args []string) error {
	directory := approvalsDirectory()

	if directory == "" {
		return nil
	}

	created := now()

	return writeRecord(filepath.Join(directory, approvalKey(root, args)+".json"), approval{
		Root: resolvedRoot(root), Args: args, Created: created,
		Expires: created.Add(approvalLifetime),
	})
}

// forgetApproval removes the approval that waits for the command line
// args in root, if any.
func forgetApproval(root string, args []string) {
	if directory := approvalsDirectory(); directory != "" {
		_ = os.Remove(filepath.Join(directory, approvalKey(root, args)+".json"))
	}
}

// takeApproval tells whether the command line args in root waits with an
// approval, and removes it: an approval is for one run.
func takeApproval(root string, args []string) bool {
	directory := approvalsDirectory()

	if directory == "" {
		return false
	}

	data, claimed := claimRecord(filepath.Join(directory, approvalKey(root, args)+".json"))

	if !claimed {
		return false
	}

	var record approval

	if json.Unmarshal(data, &record) != nil {
		return false
	}

	// The record is the one that was written for this command line, and
	// its times are those that expectApproval gives.
	return record.Root == resolvedRoot(root) && slices.Equal(record.Args, args) &&
		!record.Created.After(now()) && now().Before(record.Expires) &&
		!record.Expires.After(record.Created.Add(approvalLifetime))
}
