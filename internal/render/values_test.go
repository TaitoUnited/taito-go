package render

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func valuesLookup(name string) (string, bool) {
	value, found := map[string]string{
		"DOMAIN": "dev.example.com", "REPLICAS": "3", "DEBUG": "true", "ZONES": "[a, b]",
		"TITLE": "Shop #2: dev", "EMPTY": "", "KEY": "team",
	}[name]

	return value, found
}

func writeValues(t *testing.T, files map[string]string) string {
	t.Helper()

	directory := t.TempDir()

	for name, content := range files {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	return directory
}

func TestValuesMergesAndExpands(t *testing.T) {
	directory := writeValues(t, map[string]string{
		"base.yaml": `settings:
  url: https://${DOMAIN}/
  replicas: ${REPLICAS}
  quoted: "${REPLICAS}"
  debug: ${DEBUG}
  zones: ${ZONES}
  title: ${TITLE}
  empty: "${EMPTY}"
  shell: $HOME and $${POD_NAME} and ${path.module} and $$ and ${}
  labels:
    ${KEY}: web
    tier: base
  list: [a, b]
`,
		"dev.yaml": "settings:\n  labels: {tier: dev}\n  list: [c]\nextra: 1\n",
	})
	sources := []string{
		filepath.Join(directory, "base.yaml"),
		filepath.Join(directory, "missing.yaml"),
		filepath.Join(directory, "dev.yaml"),
	}
	values, read, err := Values(valuesLookup, sources...)

	if err != nil {
		t.Fatal(err)
	}

	want := map[string]any{
		"settings": map[string]any{
			"url": "https://dev.example.com/", "replicas": 3, "quoted": "3", "debug": true,
			"zones": []any{"a", "b"}, "title": "Shop #2: dev", "empty": "",
			"shell":  "$HOME and ${POD_NAME} and ${path.module} and $$ and ${}",
			"labels": map[string]any{"team": "web", "tier": "dev"},
			"list":   []any{"c"},
		},
		"extra": 1,
	}

	if !reflect.DeepEqual(values, want) {
		t.Errorf("values %#v", values)
	}

	if !slices.Equal(read, []string{sources[0], sources[2]}) {
		t.Errorf("read %v", read)
	}

	encoded, err := JSON(values)

	if err != nil || !strings.Contains(string(encoded), `"url": "https://dev.example.com/"`) ||
		!strings.Contains(string(encoded), `"replicas": 3`) {
		t.Errorf("JSON %s, %v", encoded, err)
	}

	encoded, err = YAML(values)

	if err != nil || !strings.Contains(string(encoded), "  replicas: 3\n") ||
		!strings.Contains(string(encoded), "  quoted: \"3\"\n") {
		t.Errorf("YAML %s, %v", encoded, err)
	}
}

func TestValuesProblems(t *testing.T) {
	directory := writeValues(t, map[string]string{
		"unknown.yaml": "a: ${NOPE}\nb: ${DOMAIN} ${OTHER} ${NOPE}\n",
		"list.yaml":    "- a\n",
		"two.yaml":     "a: 1\n---\nb: 2\n",
		"broken.yaml":  "a: [\n",
	})

	for name, want := range map[string]string{
		"unknown.yaml": "unknown.yaml refers to NOPE, OTHER, which is neither under variables",
		"list.yaml":    "expected a YAML mapping",
		"two.yaml":     "expected a single YAML document",
		"broken.yaml":  "broken.yaml",
		"none.yaml":    "none of the values files exists",
	} {
		if _, _, err := Values(valuesLookup, filepath.Join(directory, name)); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("%s: error %v, want %s", name, err, want)
		}
	}
}

func TestExpandBraced(t *testing.T) {
	for input, want := range map[string]string{
		"plain":             "plain",
		"${DOMAIN}":         "dev.example.com",
		"a${REPLICAS}b":     "a3b",
		"$DOMAIN":           "$DOMAIN",
		"$${DOMAIN}":        "${DOMAIN}",
		"${DOMAIN":          "${DOMAIN",
		"${1X}":             "${1X}",
		"${DOMAIN:-x}":      "${DOMAIN:-x}",
		"${NOPE}/${DOMAIN}": "/dev.example.com",
	} {
		got, missing := ExpandBraced(input, valuesLookup)

		if got != want || (input == "${NOPE}/${DOMAIN}") != (len(missing) == 1) {
			t.Errorf("%q = %q, missing %v; want %q", input, got, missing, want)
		}
	}
}
