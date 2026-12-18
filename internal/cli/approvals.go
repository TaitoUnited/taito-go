package cli

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// approvalLifetime is how long the approval of a command line waits for
// the command: the time that a person has to answer the question of the
// agent program.
const approvalLifetime = time.Hour

// approval records that a person was asked to approve a command line.
type approval struct {
	Command string    `json:"command"`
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
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}

	sum := sha256.Sum256([]byte(root + "\x00" + strings.Join(args, "\x00")))

	return hex.EncodeToString(sum[:16])
}

// expectApproval records that a person is asked to approve the command
// line args in root. The command passes the policy once when it runs
// within approvalLifetime.
func expectApproval(root string, args []string) error {
	directory := approvalsDirectory()

	if directory == "" {
		return nil
	}

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}

	data, err := json.Marshal(approval{
		Command: strings.Join(args, " "), Expires: now().Add(approvalLifetime),
	})

	if err != nil {
		return err
	}

	return os.WriteFile(filepath.Join(directory, approvalKey(root, args)+".json"), data, 0o600)
}

// takeApproval tells whether the command line args in root waits with an
// approval, and removes it: an approval is for one run.
func takeApproval(root string, args []string) bool {
	directory := approvalsDirectory()

	if directory == "" {
		return false
	}

	path := filepath.Join(directory, approvalKey(root, args)+".json")
	data, err := os.ReadFile(path) //nolint:gosec // The path is built from a hash.

	if err != nil {
		return false
	}

	_ = os.Remove(path)

	var record approval

	return json.Unmarshal(data, &record) == nil && now().Before(record.Expires)
}
