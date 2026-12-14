package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// TestDockerTestPassesTheTestVariablesInAFile gives docker the test
// variables in a file that only the user can read, in the format of docker
// run and exec or of docker compose run, and keeps in the arguments only
// the values that the format cannot hold.
func TestDockerTestPassesTheTestVariablesInAFile(t *testing.T) {
	for _, test := range []struct {
		name, option, content string
		env                   map[string]string
		kept                  []string
	}{
		{
			"docker exec", "--env-file", "API_URL=http://server:8080\nDOLLAR=$HOME x\nQUOTE=it's\nTOKEN=a b\n",
			map[string]string{"taito_env": "local", "taito_target_env": "local"}, []string{"-e 'LINES=a\nb'"},
		},
		{
			"docker compose run", "--env-from-file", "API_URL='http://server:8080'\nDOLLAR='$HOME x'\nTOKEN='a b'\n",
			map[string]string{"taito_env": "prod", "taito_target_env": "prod"}, []string{"-e 'LINES=a\nb'", `-e 'QUOTE=it'\''s'`},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			step, _, runner := testProject(t, test.env, "api")
			step.environment = append(
				step.environment,
				"test_all_DOLLAR=$HOME x",
				"test_all_QUOTE=it's",
				"test_all_LINES=a\nb",
			)

			if test.option == "--env-from-file" {
				writeFile(
					t,
					"docker-compose-test.yaml",
					"services:\n  acme-chat-server-test:\n",
					0o644,
				)
			}

			var content string
			var mode os.FileMode

			runner.On("/bin/bash", "-c", `taito::execute_on_host_fg "$1"`).Respond = func(call process.Command) string {
				if files, _ := filepath.Glob(
					".taito-test-*.env",
				); len(files) == 1 &&
					strings.Contains(call.Arguments[4], "./"+files[0]) {
					data, _ := os.ReadFile(files[0])
					info, _ := os.Stat(files[0])
					content, mode = string(data), info.Mode().Perm()
				}

				return ""
			}

			if err := runDockerStep(step, "util-test"); err != nil {
				t.Fatal(err)
			}

			if content != test.content || mode != 0o600 {
				t.Fatalf(
					"file %q with mode %v, want %q with mode 0600",
					content,
					mode,
					test.content,
				)
			}

			scripts := testScripts(runner)

			if len(scripts) == 0 || !strings.HasPrefix(scripts[0], testTrap) ||
				!strings.Contains(scripts[0], test.option+" "+testFile) {
				t.Fatalf("ran %q", scripts)
			}

			for _, kept := range test.kept {
				if !strings.Contains(scripts[0], kept) {
					t.Errorf("script without %s: %s", kept, scripts[0])
				}
			}

			if strings.Contains(scripts[0], "a b") || strings.Contains(scripts[0], "server:8080") {
				t.Errorf("a test variable that the file holds is in the arguments: %s", scripts[0])
			}
		})
	}
}
