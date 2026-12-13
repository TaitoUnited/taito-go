package image

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// BakeDeclares reports whether the Bake file at path declares the
// variable name, so that docker buildx bake sets it from the environment
// variable of that name: a variable block of an HCL file, an entry of the
// variable object of a JSON file, or for a Compose file an interpolation
// of the variable, which Compose takes from the environment itself.
func BakeDeclares(path, name string) (bool, error) {
	data, err := os.ReadFile(path)

	if err != nil {
		return false, fmt.Errorf("read the Bake file: %w", err)
	}

	quoted := regexp.QuoteMeta(name)

	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		var file struct {
			Variable map[string]json.RawMessage `json:"variable"`
		}

		if err := json.Unmarshal(data, &file); err != nil {
			return false, fmt.Errorf("read %s: %w", path, err)
		}

		_, found := file.Variable[name]

		return found, nil
	case ".yml", ".yaml":
		return regexp.MustCompile(`\$\{` + quoted + `\b|\$` + quoted + `\b`).Match(data), nil
	}

	block := regexp.MustCompile(`^\s*variable\s+("` + quoted + `"|` + quoted + `)\s*\{`)

	for line := range strings.SplitSeq(string(data), "\n") {
		if block.MatchString(line) {
			return true, nil
		}
	}

	return false, nil
}
