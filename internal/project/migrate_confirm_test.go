package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// confirmMigrator is a migrator of a project with the environments dev,
// prod and local and the pattern pr-*, with a workflow, a shell script
// that sets taito_mode=ci, and package.json.
func confirmMigrator() *migrator {
	m := &migrator{listed: []string{"local", "dev", "prod"}}
	m.full = map[string]map[string]string{"local": {}, "dev": {}, "prod": {}}
	m.logic.samples = []environmentSample{{pattern: "pr-*"}}
	m.usage = &projectUsage{files: map[string]*scannedFile{
		".github/workflows/cleanup.yaml": {kind: kindWorkflow},
		"scripts/cleanup.sh": {
			kind:  kindShell,
			lines: []string{"#!/bin/sh\n", "export taito_mode=ci\n"},
		},
		"scripts/other.sh": {kind: kindShell, lines: []string{"#!/bin/sh\n"}},
		"package.json":     {kind: kindPackage},
	}}

	return m
}

// TestRewriteAddsConfirmations checks the options that a rewritten command
// gets: --volumes for a down of local, which removed the volumes in the
// Bash version, and --yes, right after the command words, for a command
// that asks for confirmation where the line runs in CI/CD.
func TestRewriteAddsConfirmations(t *testing.T) {
	cases := []struct {
		file, line, want string
	}{
		{"package.json", `"reset": "taito down && taito start"`,
			`"reset": "taito-go down --volumes && taito-go start"`},
		{"package.json", `"reset": "taito down:local"`, `"reset": "taito-go down:local --volumes"`},
		{"package.json", `"reset": "taito down --volumes"`, `"reset": "taito-go down --volumes"`},
		{".github/workflows/cleanup.yaml", "run: taito down:pr-${{ github.event.number }}",
			"run: taito-go down:pr-${{ github.event.number }} --yes"},
		{".github/workflows/cleanup.yaml", `run: taito "db-recreate:${DEPLOY_ENV}"`,
			`run: taito-go "db-recreate:${DEPLOY_ENV}" --yes`},
		{".github/workflows/cleanup.yaml", `run: taito deployment deploy:dev "${TAG}"`,
			`run: taito-go deployment deploy:dev --yes "${TAG}"`},
		{".github/workflows/cleanup.yaml", "run: taito db drop:prod --yes",
			"run: taito-go db drop:prod --yes"},
		// secret update is secret rotate, in both versions.
		{".github/workflows/cleanup.yaml", "run: taito secret update:dev api-key",
			"run: taito-go secret update:dev --yes api-key"},
		{"package.json", `"token": "taito secret update:dev api-key"`,
			`"token": "taito-go secret update:dev api-key"`},
		// A container of local is a target, not an environment.
		{".github/workflows/cleanup.yaml", "run: taito stop:server", "run: taito-go stop:server"},
		{".github/workflows/cleanup.yaml", "run: taito db import:local data.sql",
			"run: taito-go db import:local data.sql"},
		{"scripts/cleanup.sh", "taito db drop:pr-1", "taito-go db drop:pr-1 --yes"},
		{"scripts/other.sh", "env taito_mode=ci taito env destroy:dev",
			"env taito_mode=ci taito-go env destroy:dev --yes"},
		// Outside CI/CD the command stays as it is, with a checklist item.
		{"scripts/other.sh", "taito db drop:pr-1", "taito-go db drop:pr-1"},
		{"package.json", `"deploy": "taito deploy:dev"`, `"deploy": "taito-go deploy:dev"`},
		// The labels after the tag are values files of the Helm release.
		{"scripts/other.sh", `taito deployment deploy:"$env" "$tag" debug big`,
			`taito-go deployment deploy:"$env" "$tag" --render scripts/helm-debug.yaml ` +
				`--render scripts/helm-big.yaml`},
		{"package.json", `"deploy": "taito deploy:dev 1.0 debug && echo ok"`,
			`"deploy": "taito-go deploy:dev 1.0 --render scripts/helm-debug.yaml && echo ok"`},
		// A label that the migration cannot read leaves the line alone.
		{"scripts/other.sh", `taito deploy:dev "$tag" "$label"`,
			`taito deploy:dev "$tag" "$label"`},
	}

	for _, test := range cases {
		m := confirmMigrator()

		if got := m.rewriteCalls(test.file, 1, test.line); got != test.want {
			t.Errorf("%s: %q\n got %q\nwant %q", test.file, test.line, got, test.want)
		}
	}
}

// TestConfirmationsOutsideCI lists the commands that ask for confirmation
// and run outside CI/CD, as the migration leaves them, so that the item
// stays after --write rewrote the line.
func TestConfirmationsOutsideCI(t *testing.T) {
	cases := []struct {
		file, line string
		listed     bool
	}{
		{"scripts/other.sh", "taito-go db drop:pr-1", true},
		{"scripts/other.sh", "taito-go down:prod && echo done", true},
		{"scripts/other.sh", "taito-go db drop:pr-1 --yes", false},
		{"scripts/other.sh", "taito-go db recreate", true},
		{"scripts/other.sh", "taito-go secret update:dev api-key", true},
		{"scripts/other.sh", "taito-go secret rotate:dev api-key", true},
		{"scripts/other.sh", "taito-go secret show:dev api-key", false},
		{"scripts/other.sh", "taito-go down", false},
		{"scripts/other.sh", "taito-go db import:local data.sql", false},
		{"scripts/other.sh", "taito-go db import:dev data.sql", true},
		// Terraform asks before it applies, which is the point outside CI/CD.
		{"scripts/other.sh", "taito-go deploy:dev", false},
		{".github/workflows/cleanup.yaml", "run: taito-go deploy:dev", true},
	}

	for _, test := range cases {
		m := confirmMigrator()
		m.checkConfirmations(test.file, 3, test.line)

		if listed := len(m.checklist.items) > 0; listed != test.listed {
			t.Errorf("%s: %q listed %v, want %v", test.file, test.line, listed, test.listed)
		}

		if item, found := m.checklist.items["confirm:"+test.file]; found &&
			(item.Kind != ItemDecide || item.Uses[0].Line != 3 || item.Guide != guideConfirm) {
			t.Errorf("%q: item %+v", test.line, item)
		}
	}
}

// TestBuildReleaseHasNoReplacement puts the build release of the Bash
// version, the semantic-release plugin, on the checklist with the
// versioning guide.
func TestBuildReleaseHasNoReplacement(t *testing.T) {
	m := confirmMigrator()
	line := "run: taito build release:${DEPLOY_ENV}"

	if got := m.rewriteCalls(".github/workflows/cleanup.yaml", 4, line); got != line {
		t.Errorf("rewrote %q", got)
	}

	item, found := m.checklist.items["call:.github/workflows/cleanup.yaml:build-release"]

	if !found || !strings.Contains(item.Why, guideVersioning) ||
		!strings.Contains(item.Why, "release-post:ENV") {
		t.Errorf("item %+v", item)
	}
}

// TestRunsTaito finds the source lines that run the taito command or show
// it, and leaves prose alone.
func TestRunsTaito(t *testing.T) {
	m := confirmMigrator()
	cases := map[string]bool{
		`execSync("env taito_mode=ci taito deployment deploy:prod")`: true,
		`const usage = "or run taito release:prod";`:                 true,
		`console.log("start it with taito start")`:                   true,
		`console.log("taito is not needed here")`:                    false,
		`run("taito-go db deploy:dev")`:                              false,
		`import config from "@taito/config";`:                        false,
		`const file = "taito.yaml";`:                                 false,
	}

	for line, want := range cases {
		if got := m.runsTaito(line); got != want {
			t.Errorf("%q: %v, want %v", line, got, want)
		}
	}
}

// TestChecklistShowsIDs shows the ID of each item, which stays the same
// between runs, and reads the marks of the new and the old format.
func TestChecklistShowsIDs(t *testing.T) {
	items := []ChecklistItem{
		{ID: "remote-containers", Kind: ItemDecide, Title: "Add the section", Done: true},
		{ID: "call:package.json:init", Kind: ItemEdit, Title: "Replace the command"},
	}
	text := string(ChecklistMarkdown(items))

	for _, want := range []string{
		"- [x] `remote-containers` Add the section <!-- remote-containers -->\n",
		"- [ ] `call:package.json:init` Replace the command <!-- call:package.json:init -->\n",
		"Refer to an item by its ID",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("checklist without %q:\n%s", want, text)
		}
	}

	done := DoneItems([]byte(text + "- [x] 3. Old item <!-- docs -->\n"))

	if !done["remote-containers"] || !done["docs"] || done["call:package.json:init"] {
		t.Errorf("done %v", done)
	}
}

func TestBashBranch(t *testing.T) {
	for env, want := range map[string]string{
		"prod": "master", "local": "", "dev": "dev", "stag": "stag",
	} {
		if got := BashBranch(env); got != want {
			t.Errorf("%s: %q, want %q", env, got, want)
		}
	}
}

// TestSettledRemoteContainers takes the item about the containers of the
// remote environments off the list when each has a section that runs them.
func TestSettledRemoteContainers(t *testing.T) {
	item := ChecklistItem{ID: "remote-containers", Kind: ItemDecide}
	load := func(text string) File {
		t.Helper()

		path := filepath.Join(t.TempDir(), ConfigName)

		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}

		file, err := LoadFile(path)

		if err != nil {
			t.Fatal(err)
		}

		return file
	}
	base := "version: 1\nname: billing\n"
	cloudRun := "cloudRun:\n  project: billing\n  region: europe-north1\n" +
		"  targets:\n    server: billing-${env.name}-server\n"

	if Settled(load(base+"environments:\n  dev: {}\n  pr-*: {}\n"), item) {
		t.Error("settled without a section")
	}

	if !Settled(load(base+cloudRun+"environments:\n  dev: {}\n  pr-*: {}\n"), item) {
		t.Error("not settled with cloudRun")
	}

	if Settled(load(base+"environments:\n  dev:\n"+indent(cloudRun)+"  prod: {}\n"), item) {
		t.Error("settled with prod without a section")
	}

	if Settled(load(base+cloudRun+"environments:\n  dev: {}\n"), ChecklistItem{ID: "docs"}) {
		t.Error("settled another item")
	}
}

func indent(text string) string {
	lines := strings.SplitAfter(text, "\n")

	return strings.Join(slices.Collect(func(yield func(string) bool) {
		for _, line := range lines {
			if line != "" && !yield("    "+line) {
				return
			}
		}
	}), "")
}
