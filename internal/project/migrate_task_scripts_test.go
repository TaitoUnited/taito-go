package project

import (
	"os"
	"path/filepath"
	"slices"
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

	tests := []struct {
		body      string
		directory string
		command   []string
	}{
		{
			"cd client && npm run uikit:preview",
			"client",
			[]string{"npm", "run", "uikit:preview", "--"},
		},
		{"node ./scripts/release/index.ts", "", []string{"node", "./scripts/release/index.ts"}},
		{
			"npm-run-all taito-host-playwright:client",
			"playwright",
			[]string{"npm", "run", "playwright:test", "--"},
		},
		{
			"cd client && npm-run-all 'test:unit {@}' --",
			"client",
			[]string{"npm", "run", "test:unit", "--"},
		},
		{
			"cd client && npm-run-all lint typecheck",
			"client",
			[]string{"sh", "-c", "npm run lint && npm run typecheck"},
		},
		{"npm run build", "", []string{"tsc", "-p", "."}},
		{"npm run other", "", []string{"npm", "run", "other", "--"}},
		{
			"echo Linting && eslint .",
			"",
			[]string{"sh", "-c", `echo Linting && eslint . "$@"`, "task"},
		},
		// Not a task: shell syntax, parallel scripts, the Bash version, a
		// script that goes, and a directory that is not there or outside.
		{"if [ ${taito_env} = 'local' ]; then npm run a; fi", "", nil},
		{"npm-run-all -p -c taito-host-lint:client taito-host-lint:server", "", nil},
		{"npm-run-all taito-host-lint:client build", "", nil},
		{"taito db deploy", "", nil},
		{"npm run taito-host-db-deploy", "", nil},
		{"cd missing && npm run test", "", nil},
		{"cd ../other && npm run test", "", nil},
		{"NODE_ENV=test jest", "", nil},
		{"jest | tee out.log", "", nil},
		{`echo "a b"`, "", nil},
		{"cd client && npm-run-all 'lint {@}' typecheck --", "", nil},
	}

	for _, test := range tests {
		task, direct := m.directTask(test.body, 0)

		if direct != (test.command != nil) || task.directory != test.directory ||
			!slices.Equal(task.command, test.command) {
			t.Errorf("%q: %v %+v", test.body, direct, task)
		}
	}
}
