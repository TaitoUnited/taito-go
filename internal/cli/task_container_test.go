package cli

import (
	"encoding/csv"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
)

func TestContainerTaskArguments(t *testing.T) {
	root := "/work/project, demo"
	plan := taskPlan{
		image:     "registry.example/build-tools:1",
		config:    project.Effective{Directory: root},
		directory: filepath.Join(root, "subdirectory with spaces"),
		command:   []string{"./tool", "literal text", "*"},
	}
	args, err := plan.invocation(true)

	if err != nil {
		t.Fatal(err)
	}

	mountIndex := slices.Index(args, "--mount")

	if mountIndex == -1 || mountIndex+1 >= len(args) {
		t.Fatalf("no project mount in %q", args)
	}

	record, err := csv.NewReader(strings.NewReader(args[mountIndex+1])).Read()

	if err != nil ||
		!slices.Equal(record, []string{"type=bind", "source=" + root, "target=/project"}) {
		t.Fatalf("unexpected mount %q, %v", record, err)
	}

	if !slices.Contains(args, "--tty") || !slices.Contains(args, "HOME=/tmp") ||
		!slices.Contains(args, "TAITO_ENV=") {
		t.Fatalf("arguments = %q", args)
	}

	wantSuffix := []string{
		"--workdir", "/project/subdirectory with spaces",
		"--entrypoint", "./tool", plan.image, "literal text", "*",
	}

	if len(args) < len(wantSuffix) || !slices.Equal(args[len(args)-len(wantSuffix):], wantSuffix) {
		t.Fatalf("arguments = %q; want ending %q", args, wantSuffix)
	}
}
