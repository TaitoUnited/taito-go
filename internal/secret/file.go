package secret

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
)

// WriteFile atomically writes the local secret file name in directory,
// readable by the user only. The name must not contain a path.
func WriteFile(directory, name string, write func(io.Writer) error) error {
	if directory == "" {
		return fmt.Errorf("invalid local secret file name %q", name)
	}

	if err := checkFileName(name); err != nil {
		return err
	}

	return fsutil.WriteAtomic(filepath.Join(directory, name), 0o600, write)
}

// checkFileName fails for a name of a local secret file that is not a
// plain file name, such as one with a path in it.
func checkFileName(name string) error {
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name ||
		strings.ContainsRune(name, 0) {
		return fmt.Errorf("invalid local secret file name %q", name)
	}

	return nil
}
