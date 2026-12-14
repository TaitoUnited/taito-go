package render

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExpand(t *testing.T) {
	lookup := func(key string) string {
		if key == "TAG" {
			return "test-build"
		}

		return ""
	}
	input := "$TAG ${TAG} $MISSING $$TAG $1 ${TAG:-latest} ${not-closed $TAG"

	for _, test := range []struct {
		name   string
		escape bool
		want   string
	}{
		{"terraform", false, "test-build test-build  $test-build $1 ${TAG:-latest} ${not-closed test-build"},
		{"helm", true, "test-build test-build  $TAG $1 ${TAG:-latest} ${not-closed test-build"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if actual := Expand(input, lookup, test.escape); actual != test.want {
				t.Fatalf("Expand() = %q; want %q", actual, test.want)
			}
		})
	}
}

func TestTerraformVariablesMergeNestedMappings(t *testing.T) {
	root := t.TempDir()
	base := filepath.Join(root, "base.yaml")
	override := filepath.Join(root, "override.yaml")
	output := filepath.Join(root, "variables.tmp")

	t.Setenv("TF_FIXTURE_VALUE", "from-env")

	if err := os.WriteFile(
		base,
		[]byte(
			"nested: {keep: yes, update: default}\nsequence: [one, two]\ntimestamp: 2020-01-01\n",
		),
		0600,
	); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(
		override,
		[]byte(
			"nested: {update: '${TF_FIXTURE_VALUE}'}\nsequence: [three]\nnumberKeys: {42: label}\n",
		),
		0600,
	); err != nil {
		t.Fatal(err)
	}

	if err := TerraformVariables(
		io.Discard,
		nil,
		output,
		base,
		filepath.Join(root, "missing.yaml"),
		override,
	); err != nil {
		t.Fatal(err)
	}

	actual, err := os.ReadFile(output)

	if err != nil {
		t.Fatal(err)
	}

	const want = `{
  "nested": {
    "keep": "yes",
    "update": "from-env"
  },
  "numberKeys": {
    "42": "label"
  },
  "sequence": [
    "three"
  ],
  "timestamp": "2020-01-01T00:00:00.000Z"
}
`

	if string(actual) != want {
		t.Fatalf("merged variables = %s; want %s", actual, want)
	}
}

func TestStrictTemplateRejectsUnsetVariables(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "backend.tfvars")

	if err := os.WriteFile(
		source,
		[]byte("bucket = \"${STATE_BUCKET}\"\nprefix = \"$STATE_PREFIX\"\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	t.Setenv("STATE_BUCKET", "bucket")

	destination := filepath.Join(root, "out")
	err := Template(source, destination, TemplateOptions{Strict: true})

	if err == nil || !strings.Contains(err.Error(), "unset variables: STATE_PREFIX") {
		t.Fatalf("err = %v", err)
	}

	if _, err := os.Stat(destination); !os.IsNotExist(err) {
		t.Fatal("strict template wrote output")
	}

	t.Setenv("STATE_PREFIX", "")

	if err := Template(source, destination, TemplateOptions{Strict: true}); err != nil {
		t.Fatalf("empty but set variable: %v", err)
	}
}

func TestTerraformVariablesExpandValuesAfterParsing(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "terraform.yaml")
	output := filepath.Join(root, "variables.json")
	values := map[string]string{
		"description": "Shop #2",
		"pair":        "a: b",
		"replicas":    "3",
		"zones":       "[a, b]",
		"quoted":      "7",
	}
	lookup := func(name string) (string, bool) { value, ok := values[name]; return value, ok }
	document := "description: ${description}\npair: ${pair}\nreplicas: ${replicas}\nzones: ${zones}\nquoted: '${quoted}'\nunset: ${unset} # comment ${ignored}\n"

	if err := os.WriteFile(source, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}

	var warnings strings.Builder

	if err := TerraformVariables(&warnings, lookup, output, source); err != nil {
		t.Fatal(err)
	}

	actual, err := os.ReadFile(output)

	if err != nil {
		t.Fatal(err)
	}

	const want = `{
  "description": "Shop #2",
  "pair": "a: b",
  "quoted": "7",
  "replicas": 3,
  "unset": null,
  "zones": [
    "a",
    "b"
  ]
}
`

	if string(actual) != want {
		t.Fatalf("variables = %s; want %s", actual, want)
	}

	if !strings.Contains(warnings.String(), "unset variables, which become empty: unset\n") {
		t.Fatalf("warnings = %q", warnings.String())
	}

	if err := os.WriteFile(source, []byte("a: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := TerraformVariables(
		nil, lookup, output, source,
	); err == nil || !strings.Contains(err.Error(), "line") {
		t.Fatalf("error = %v", err)
	}
}
