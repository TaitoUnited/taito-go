package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorDoesNotSourceProjectConfig(t *testing.T) {
	project := t.TempDir()
	nested := filepath.Join(project, "nested")

	if err := os.Mkdir(nested, 0755); err != nil {
		t.Fatal(err)
	}

	t.Chdir(nested)
	marker := filepath.Join(nested, "config-executed")
	config := filepath.Join(project, "taito-config.sh")

	if err := os.WriteFile(config, []byte("touch '"+marker+"'\n"), 0644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer

	app := &App{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &bytes.Buffer{}}

	if err := run(context.Background(), app, []string{"doctor", "--output=json"}); err != nil {
		t.Fatal(err)
	}

	var report doctorReport

	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatal(err)
	}

	reportedConfig, err := filepath.EvalSymlinks(report.ProjectConfig)

	if err != nil {
		t.Fatal(err)
	}

	expectedConfig, err := filepath.EvalSymlinks(config)

	if err != nil {
		t.Fatal(err)
	}

	if report.SchemaVersion != 1 || reportedConfig != expectedConfig {
		t.Fatalf("unexpected report: %+v", report)
	}

	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("configuration should not have executed: %v", err)
	}
}
