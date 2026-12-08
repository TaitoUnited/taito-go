package bridge

import "github.com/TaitoUnited/taito-cli/internal/process"

// ExitStatus is the exit status of a compatibility command whose message,
// if any, has already been written.
type ExitStatus = process.ExitStatus

// statusOf is process.StatusOf, which the steps use for every command.
func statusOf(err error) error { return process.StatusOf(err) }
