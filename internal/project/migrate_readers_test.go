package project

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// TestScanProjectSkipsCopies leaves out nested repositories and worktrees,
// such as those of a coding agent, and the files that Git ignores, and
// names the file that refers to a setting.
func TestScanProjectSkipsCopies(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"docker-compose.yaml":                     "PASSWORD: ${taito_default_password}\n",
		"scripts/deploy.sh":                       "echo ${st_${bucket}_name}\n",
		".claude/worktrees/feature/.git":          "gitdir: ../../../.git/worktrees/feature\n",
		".claude/worktrees/feature/helm.yaml":     "email: ${default_alert_email}\n",
		"nested/.git/HEAD":                        "ref: refs/heads/main\n",
		"nested/values.yaml":                      "name: ${default_nested_name}\n",
		"ignored/values.yaml":                     "name: ${default_ignored_name}\n",
		"node_modules/package/values.yaml":        "name: ${default_module_name}\n",
		"scripts/taito/config/main.sh":            "default_sourced_name=x\n",
		".gitignore":                              "/ignored/\n/.claude/worktrees/\n",
		".claude/worktrees/feature/scripts/x.yml": "zone: ${default_worktree_zone}\n",
		// Comments name settings without reading them.
		"docs/example.sh":       "#!/bin/sh\n# echo ${default_commented_name}\n  # ${default_indented_name}\necho ${default_example_name}\n",
		"notes.yaml":            "# default_noted_name is the zone\nzone: x\n",
		"scripts/run":           "#!/bin/bash\necho \"${st_${run}_class}\"\n",
		"client/vite.config.ts": "// default_ts_name\nexport default { name: process.env.default_read_name }\n",
	}

	for name, content := range files {
		file := filepath.Join(root, filepath.FromSlash(name))

		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	skip := map[string]bool{filepath.Join(root, "scripts", "taito", "config", "main.sh"): true}
	check := func(t *testing.T, references projectReferences, ignored bool) {
		t.Helper()

		if file := references.file("taito_default_password"); file != "docker-compose.yaml" {
			t.Errorf("taito_default_password: %q", file)
		}

		if file := references.file("st_bucket_name"); file != "scripts/deploy.sh" {
			t.Errorf("st_bucket_name: %q", file)
		}

		for _, name := range []string{"default_example_name", "default_read_name"} {
			if !references.has(name) {
				t.Errorf("%s is not referenced", name)
			}
		}

		if !references.has("st_x_class") {
			t.Errorf("the pattern of scripts/run is not referenced")
		}

		for _, name := range []string{"default_alert_email", "default_worktree_zone", "default_nested_name", "default_module_name", "default_sourced_name",
			"default_commented_name", "default_indented_name", "default_noted_name", "default_ts_name"} {
			if references.has(name) {
				t.Errorf("%s is referenced by %s", name, references.file(name))
			}
		}

		if references.has("default_ignored_name") == ignored {
			t.Errorf("default_ignored_name: %q", references.file("default_ignored_name"))
		}
	}

	// Without Git, the walk skips the directories with a .git of their own.
	t.Run("walk", func(t *testing.T) {
		runner := &processtest.Runner{}
		runner.On("git").Fails(128, "fatal: not a git repository")
		check(t, scanProject(t.Context(), runner, root, skip), false)
	})

	// In a Git repository, the files that Git ignores are left out too.
	t.Run("git", func(t *testing.T) {
		if _, err := exec.LookPath("git"); err != nil {
			t.Skip("git is not installed")
		}

		for _, directory := range []string{root, filepath.Join(root, "nested")} {
			command := process.New("", "git", "init", "--quiet", directory)
			command.Environment = []string{"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1"}

			if _, err := process.Default().Output(t.Context(), command, nil); err != nil {
				t.Fatalf("git init: %v", err)
			}
		}

		check(t, scanProject(t.Context(), nil, root, skip), true)
	})
}

// TestReaderFiles leaves out the files that cannot read settings: taito.yaml
// and its copies, prose, and Taito configurations under other names.
func TestReaderFiles(t *testing.T) {
	for file, want := range map[string]bool{
		"taito.yaml": false, "taito.yaml.previous": false, "taito.yaml.draft": false, "sub/taito.yaml.bak": false,
		"README.md": false, "plans/ci-migration.md": false, "docs/page.mdx": false, "notes.txt": false, "guide.rst": false,
		"manual.adoc": false, "README": false, "CHANGELOG": false,
		"scripts/deploy.sh": true, "docker-compose.yaml": true, "Dockerfile": true, ".github/workflows/ci.yml": true,
		"main.tf": true, "scripts/helm.yaml": true, "package.json": true, ".env.example": true, "scripts/run": true,
		"docs/astro.config.mjs": true, "taito-config.sh": true,
	} {
		if got := readerName(file); got != want {
			t.Errorf("readerName(%s) = %v, want %v", file, got, want)
		}
	}

	for name, test := range map[string]struct {
		file, content string
		want          bool
	}{
		"migration output": {"old-draft.yaml", "version: 1\nlegacy:\n  variables:\n    a_b: x\nenvironments:\n  dev: {}\n", false},
		"legacy variables": {"copy.yml", "legacy:\n  variables:\n    a_b: x\n", false},
		"configuration":    {"other.yaml", "version: 1\nlinks: {}\nenvironments:\n  dev: {}\n", false},
		"compose":          {"compose.yaml", "version: '3'\nservices:\n  a: {image: \"${a_b}\"}\n", true},
		"helm values":      {"values.yaml", "version: 1\nimages: {a: x}\n", true},
		"variables only":   {"values.yaml", "variables:\n  a_b: x\n", true},
		"not yaml":         {"script.sh", "version: 1\nlegacy:\n  variables: {}\n", true},
		"invalid yaml":     {"broken.yaml", "a: [\n", true},
	} {
		if got := readerContent(test.file, []byte(test.content)); got != test.want {
			t.Errorf("%s: readerContent = %v, want %v", name, got, test.want)
		}
	}
}

// TestScanProjectNamesUntrackedFiles keeps the settings that an untracked
// script reads, tells that Git does not track it, and names a tracked file
// first. Copies of the configuration and notes, tracked or not, read
// nothing.
func TestScanProjectNamesUntrackedFiles(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}

	root := t.TempDir()
	environment := []string{
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=t",
		"GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@example.invalid",
	}
	git := func(arguments ...string) {
		command := process.New(root, append([]string{"git"}, arguments...)...)
		command.Environment = environment

		if _, err := process.Default().Output(t.Context(), command, nil); err != nil {
			t.Fatalf("git %v: %v", arguments, err)
		}
	}
	write := func(files map[string]string) {
		for name, content := range files {
			file := filepath.Join(root, filepath.FromSlash(name))

			if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
				t.Fatal(err)
			}

			if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}

	git("init", "--quiet")
	write(
		map[string]string{
			"scripts/z-tracked.sh": "echo ${default_shared_name}\n",
			"README.md":            "Set default_readme_name.\n",
		},
	)
	git("add", "-A")
	git("commit", "--quiet", "-m", "init")
	write(map[string]string{
		"scripts/a-new.sh":        "echo ${default_new_name} ${default_shared_name}\n",
		"taito.yaml.previous":     "version: 1\nlegacy:\n  variables:\n    default_previous_name: x\n",
		"old-draft.yaml":          "version: 1\nlegacy:\n  variables:\n    default_draft_name: x\nenvironments: {}\n",
		"taito-go-test-report.md": "link_urls was kept because of default_report_name.\n",
	})

	references := scanProject(t.Context(), nil, root, nil)

	for name, want := range map[string]string{
		"default_new_name":    "scripts/a-new.sh, which Git does not track",
		"default_shared_name": "scripts/z-tracked.sh",
	} {
		if got := references.describe(references.file(name)); got != want {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}

	for _, name := range []string{"default_readme_name", "default_previous_name", "default_draft_name", "default_report_name", "link_urls"} {
		if references.has(name) {
			t.Errorf("%s is referenced by %s", name, references.file(name))
		}
	}
}
