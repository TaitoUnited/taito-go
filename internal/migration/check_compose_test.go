package migration

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// TestComposeReadsEmptyAsUnset checks that an empty variable of taito.yaml
// matches a setting that taito-config.sh left unset where Compose reads
// both alike, and differs where the reference tells them apart.
func TestComposeReadsEmptyAsUnset(t *testing.T) {
	root := t.TempDir()
	compose := "services:\n  app:\n    environment:\n" +
		"      A: ${plain}\n      B: $bare\n      C: ${colon:-x}\n      D: ${dash-x}\n" +
		"      E: ${question?x}\n"

	if err := os.WriteFile(
		filepath.Join(root, "compose.yaml"),
		[]byte(compose),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	config := project.Effective{
		Directory:   root,
		Environment: "dev",
		Compose:     &project.Compose{Files: []string{"compose.yaml"}},
		Variables: map[string]string{
			"plain": "", "bare": "", "colon": "", "dash": "", "question": "",
		},
	}
	result := Result{}
	comparison{result: &result, environment: "dev"}.compose(config, map[string]string{})

	var names []string

	for _, difference := range result.Differences {
		names = append(names, difference.Name)
	}

	if len(names) != 2 || names[0] != "dash" || names[1] != "question" {
		t.Errorf("differences %v, want dash and question", names)
	}
}
