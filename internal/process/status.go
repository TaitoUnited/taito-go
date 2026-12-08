package process

import (
	"errors"
	"fmt"
)

// ExitStatus is returned when a command ends with a status whose message,
// if any, has already been written.
type ExitStatus int

func (status ExitStatus) Error() string { return fmt.Sprintf("exit status %d", int(status)) }

// ExitCode returns the process exit status.
func (status ExitStatus) ExitCode() int { return int(status) }

// StatusOf converts the failure of a child process, or of anything else
// that reports an exit code, to its ExitStatus, whose message has already
// been written. An interrupt stays an Interrupted, so that it is not
// mistaken for a child that exited with status 130, such as a declined
// confirmation. Other errors are returned as they are.
func StatusOf(err error) error {
	var interrupted Interrupted

	if errors.As(err, &interrupted) {
		return interrupted
	}

	var coded interface{ ExitCode() int }

	if err == nil || !errors.As(err, &coded) {
		return err
	}

	return ExitStatus(coded.ExitCode())
}
