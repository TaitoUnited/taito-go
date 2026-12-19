package project

import (
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/render"
)

// envsubstReference is what envsubst replaced: $NAME and ${NAME}.
var envsubstReference = regexp.MustCompile(
	`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))`,
)

// bashRender renders a line as the plugins of the Bash version did: the
// helm plugin with sed 's/\$\$/%%-_-%%/g' | envsubst | sed 's/%%-_-%%/$/g',
// the terraform plugin with envsubst alone. An unset name is empty.
func bashRender(line, kind string, env map[string]string) string {
	const placeholder = "%%-_-%%"

	if kind == renderedHelm {
		line = strings.ReplaceAll(line, "$$", placeholder)
	}

	line = envsubstReference.ReplaceAllStringFunc(line, func(match string) string {
		groups := envsubstReference.FindStringSubmatch(match)

		return env[groups[1]+groups[2]]
	})

	return strings.ReplaceAll(line, placeholder, "$")
}

func TestGoRendered(t *testing.T) {
	// The settings of taito-config.sh, and the names that the Go version
	// gives them: taito_project is renamed, TAITO_ENV is provided.
	bashEnv := map[string]string{
		"domain":        "example.com",
		"taito_project": "shop",
		"TAITO_ENV":     "dev",
	}
	goNames := map[string]string{
		"domain":        "domain",
		"taito_project": "project",
		"TAITO_ENV":     "TAITO_ENV",
	}
	goValues := map[string]string{"domain": "example.com", "project": "shop", "TAITO_ENV": "dev"}
	known := func(name string) (string, bool) {
		renamed, found := goNames[name]
		return renamed, found
	}

	for _, test := range []struct {
		line, kind, written string
		bare                []string
		unsafe              bool
	}{
		// A known name, bare and braced, and a renamed one.
		{line: "url: https://$domain/", kind: renderedHelm, written: "url: https://${domain}/"},
		{line: "url: ${domain}", kind: renderedHelm, written: "url: ${domain}"},
		{line: "name: $taito_project-$TAITO_ENV", kind: renderedHelm, written: "name: ${project}-${TAITO_ENV}"},
		{line: "name: $taito_project", kind: renderedTerraform, written: "name: ${project}"},
		// An unknown name and a name in capitals stay as text.
		{line: "a: $unknown_name", kind: renderedHelm, written: "a: $unknown_name", bare: []string{"unknown_name"}},
		{line: "a: $BUILD_ID", kind: renderedTerraform, written: "a: $BUILD_ID", bare: []string{"BUILD_ID"}},
		// $1 and $ before punctuation are no references.
		{line: "a: $1 costs $5.", kind: renderedHelm, written: "a: $1 costs $5."},
		// $$ of a Helm file is a literal $; of a Terraform file, two.
		{line: "price: $$5", kind: renderedHelm, written: "price: $5"},
		{line: "price: $$5", kind: renderedTerraform, written: "price: $$5"},
		// $${X} gave the text ${X} in a Helm file, as in the Go version.
		{line: "text: $${domain}", kind: renderedHelm, written: "text: $${domain}"},
		// $$name of a Helm file cannot be written safely.
		{line: "text: $$domain", kind: renderedHelm, written: "text: $domain", unsafe: true},
		// A Terraform $$name is a $ before a reference.
		{line: "text: $$domain", kind: renderedTerraform, written: "text: $$domain", unsafe: true},
		// A hash: $2y and $10 are no references, $abc is one.
		{
			line: "hash: $2y$10$abcdef", kind: renderedHelm, written: "hash: $2y$10$abcdef",
			bare: []string{"abcdef"},
		},
		// Text that envsubst left alone.
		{line: "a: ${domain:-x} ${a.b}", kind: renderedHelm, written: "a: ${domain:-x} ${a.b}"},
	} {
		written, bare, unsafe := goRendered(test.line, test.kind, known)

		if written != test.written || !reflect.DeepEqual(bare, test.bare) || unsafe != test.unsafe {
			t.Errorf("%s %q: %q %v %v, want %q %v %v", test.kind, test.line, written, bare, unsafe,
				test.written, test.bare, test.unsafe)
		}

		// What both versions render is the same, where the line is safe
		// and has no unknown reference, which the Bash version emptied.
		if unsafe || len(bare) > 0 {
			continue
		}

		rendered, missing := render.ExpandBraced(written, func(name string) (string, bool) {
			value, found := goValues[name]
			return value, found
		})

		if want := bashRender(test.line, test.kind, bashEnv); rendered != want || len(missing) > 0 {
			t.Errorf("%s %q renders %q (missing %v), the Bash version %q", test.kind, test.line,
				rendered, missing, want)
		}
	}
}

func TestEscapeLiteral(t *testing.T) {
	for _, text := range []string{"${X}", "$${", "$${X}", "a $ b", "${a.b}", "$$"} {
		rendered, _ := render.ExpandBraced(escapeLiteral(text), func(string) (string, bool) {
			return "VALUE", true
		})

		if rendered != text {
			t.Errorf("%q escapes to %q, which renders %q", text, escapeLiteral(text), rendered)
		}
	}
}

func TestRenderedEdits(t *testing.T) {
	lines := []string{
		"a: $domain\n",
		"# b: $domain\n",
		"c: $unknown_name\n",
		"d: $$domain\n",
		"e: ${taito_project}\n",
		"f: plain\n",
	}
	m := newTestMigrator()
	m.raw = map[string]bool{"domain": true, "taito_project": true}
	m.fileNames = map[string]string{"taito_project": "project"}
	m.rendered = map[string]bool{"scripts/helm.yaml": true}
	m.renderedKinds = map[string]string{"scripts/helm.yaml": renderedHelm}
	m.usage = &projectUsage{files: map[string]*scannedFile{
		"scripts/helm.yaml": {
			kind:    kindValues,
			lines:   lines,
			comment: []bool{false, true, false, false, false, false},
		},
	}}
	// planEdits renamed the reference of line 5.
	m.edits = []FileEdit{
		{File: "scripts/helm.yaml", Line: 5, Old: "e: ${taito_project}", New: "e: ${project}"},
		{File: "z.yaml", Line: 1, Old: "x", New: "y"},
	}

	m.renderedEdits()

	want := []FileEdit{
		{File: "scripts/helm.yaml", Line: 1, Old: "a: $domain", New: "a: ${domain}"},
		{File: "scripts/helm.yaml", Line: 5, Old: "e: ${taito_project}", New: "e: ${project}"},
		{File: "z.yaml", Line: 1, Old: "x", New: "y"},
	}

	if !reflect.DeepEqual(m.edits, want) {
		t.Errorf("edits %+v", m.edits)
	}

	item, found := m.checklist.items[BareReferencesItem]

	if !found || len(item.Uses) != 2 || item.Uses[0].Line != 3 || item.Uses[1].Line != 4 {
		t.Errorf("item %+v", item)
	}

	if len(m.notes) != 1 {
		t.Errorf("notes %v", m.notes)
	}
}
