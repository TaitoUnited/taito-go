package bridge

import (
	"fmt"
	"io"
)

// WriteProjectDirectory implements ProjectDirectoryCommand.
func WriteProjectDirectory(out io.Writer) error {
	directory, err := projectDirectory()

	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(out, directory)

	return err
}
