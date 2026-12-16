package project

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A script without shell syntax becomes the command of a task, and
// anything else stays a script.
func TestDirectTask(t *testing.T) {
	directory := t.TempDir()

	for _, name := range []string{"client", "playwright"} {
		if err := os.Mkdir(filepath.Join(directory, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	m := &migrator{directory: directory}
	m.scripts = packageScripts{body: map[string]string{
		"taito-host-playwright:client": "cd playwright && npm-run-all playwright:test",
		"taito-host-lint:client":       "cd client && npm-run-all lint typecheck",
		"taito-host-db-deploy":         "if [ ${taito_env} = 'local' ]; then npm run a; fi",
		"build":                        "tsc -p .",
	}}

	m.taskScripts = map[string]string{
		"lint-client":       "taito-host-lint:client",
		"playwright-client": "taito-host-playwright:client",
	}

	tests := []struct {
		body      string
		directory string
		command   string
		steps     string
	}{
		{"cd client && npm run uikit:preview", "client", "npm run uikit:preview --", ""},
		{"node ./scripts/release/index.ts", "", "node ./scripts/release/index.ts", ""},
		{
			"npm-run-all taito-host-playwright:client",
			"playwright",
			"npm run playwright:test --",
			"",
		},
		{"cd client && npm-run-all 'test:unit {@}' --", "client", "npm run test:unit --", ""},
		{
			"cd client && npm-run-all lint typecheck",
			"client",
			"npm run lint && npm run typecheck",
			"",
		},
		{"npm run build", "", "tsc -p .", ""},
		{"npm run other", "", "npm run other --", ""},
		{"echo Linting && eslint .", "", "echo Linting && eslint .", ""},
		// Scripts at the same time are a step with parallel, where a script
		// that is a task runs as the task.
		{
			"echo Linting && npm-run-all -p -c taito-host-lint:client build", "", "",
			"[echo Linting map[parallel:[map[task:lint-client] npm run build]]]",
		},
		{
			"cd client && run-p lint typecheck", "client", "",
			"[map[failFast:true parallel:[npm run lint npm run typecheck]]]",
		},
		// Not a task: shell syntax, the Bash version, a script that goes,
		// and a directory that is not there or outside.
		{"if [ ${taito_env} = 'local' ]; then npm run a; fi", "", "", ""},
		{"npm-run-all -p taito-host-lint:server build", "", "", ""},
		{"npm-run-all taito-host-lint:client build", "", "", ""},
		{"taito db deploy", "", "", ""},
		{"npm run taito-host-db-deploy", "", "", ""},
		{"cd missing && npm run test", "", "", ""},
		{"cd ../other && npm run test", "", "", ""},
		{"NODE_ENV=test jest", "", "", ""},
		{"jest | tee out.log", "", "", ""},
		{`echo "a b"`, "", "", ""},
		{"cd client && npm-run-all 'lint {@}' typecheck --", "", "", ""},
	}

	for _, test := range tests {
		task, direct := m.directTask(test.body, 0)
		steps := ""

		if len(task.steps) > 0 {
			steps = fmt.Sprint(task.steps)
		}

		if direct != (test.command != "" || test.steps != "") || task.directory != test.directory ||
			task.command != test.command || steps != test.steps {
			t.Errorf("%q: %v %+v", test.body, direct, task)
		}
	}
}
