package secret

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/TaitoUnited/taito-cli/internal/fsutil"
)

// WriteFile atomically writes the local secret file name in directory,
// readable by the user only. The name must not contain a path.
func WriteFile(directory, name string, write func(io.Writer) error) error {
	if directory == "" || name == "" || name == "." || name == ".." ||
		filepath.Base(name) != name || strings.ContainsRune(name, 0) {
		return fmt.Errorf("invalid local secret file name %q", name)
	}

	return fsutil.WriteAtomic(filepath.Join(directory, name), 0o600, write)
}
