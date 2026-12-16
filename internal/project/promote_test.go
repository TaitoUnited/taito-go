package project

import (
	"strings"
	"testing"
)

func TestPromotePathPatterns(t *testing.T) {
	for _, test := range []struct {
		pattern, file string
		want          bool
	}{
		{"taito.yaml", "taito.yaml", true},
		{"taito.yaml", "server/taito.yaml", false},
		{"server/db/", "server/db/001.sql", true},
		{"server/db/", "server/db/deploy/001.sql", true},
		{"server/db/", "server/database.go", false},
		{"terraform/**", "terraform/main.tf", true},
		{"terraform/**", "terraform/modules/db/main.tf", true},
		{"**/seed*.ts", "server/src/seed-users.ts", true},
		{"**/seed*.ts", "seed.ts", true},
		{".github/workflows/*", ".github/workflows/pipeline.yaml", true},
		{".github/workflows/*", ".github/workflows/lib/a.yaml", false},
		{"*.md", "README.md", true},
		{"*.md", "docs/README.md", false},
	} {
		if got := (PromoteCheck{Paths: []string{test.pattern}}).Matches(
			test.file,
		); got != test.want {
			t.Errorf("%q matches %q: %v, want %v", test.pattern, test.file, got, test.want)
		}
	}
}

func TestPromoteSettingsAreValidated(t *testing.T) {
	for name, test := range map[string]struct{ config, want string }{
		"from is unknown": {
			"environments:\n  prod:\n    branch: main\n    promote:\n      from: dev\n",
			"dev is not an environment of this file",
		},
		"from is itself": {
			"environments:\n  prod:\n    branch: main\n    promote:\n      from: prod\n",
			"name another environment than this one",
		},
		"no branch": {
			"environments:\n  dev:\n    branch: dev\n  prod:\n    promote:\n      from: dev\n",
			"set branch, the branch of the environment, next to promote",
		},
		"a branch that git would read as an option": {
			"environments:\n  prod:\n    branch: --force\n",
			"use the name of a Git branch",
		},
		"a link that is not defined": {
			"environments:\n  dev:\n    branch: dev\n  prod:\n    branch: main\n    promote:\n      from: dev\n      link: app\n",
			"app is not a link of links",
		},
		"another method": {
			"environments:\n  dev:\n    branch: dev\n  prod:\n    branch: main\n    promote:\n      from: dev\n      method: merge\n",
			"set method to fast-forward",
		},
		"a path outside the repository": {
			"environments:\n  dev:\n    branch: dev\n  prod:\n    branch: main\n    promote:\n      from: dev\n" +
				"      checks:\n        - name: Up\n          paths: [../other]\n",
			"is not a path pattern",
		},
		"watch without a workflow": {
			"environments:\n  dev:\n    branch: dev\n  prod:\n    branch: main\n    promote:\n      from: dev\n      watch: true\n",
			"watch needs requires.githubActions",
		},
		"a workflow that is a path": {
			"environments:\n  dev:\n    branch: dev\n  prod:\n    branch: main\n    promote:\n      from: dev\n" +
				"      requires:\n        githubActions:\n          workflow: a/b.yaml\n",
			"name the workflow file",
		},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := parse("taito.yaml", []byte("version: 1\n"+test.config), LoadOptions{})

			if err == nil {
				err = file.Validate()
			}

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Errorf("error %v, want %q", err, test.want)
			}
		})
	}
}
