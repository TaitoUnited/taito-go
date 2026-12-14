package project

import (
	"strings"
	"testing"
)

func TestImageTagVariableNeedsABakeFileAndAVariableName(t *testing.T) {
	for config, want := range map[string]string{
		"version: 1\nimages: {web: {bakeFile: docker-bake.hcl, bakeTarget: web, imageTagVariable: 1TAG}}":             "imageTagVariable",
		"version: 1\nimages: {web: {promote: {from: a/web:1, to: b/web:1}, imageTagVariable: TAG}}":                   "needs a bakeFile",
		"version: 1\nimages: {web: {bakeFile: docker-bake.hcl, bakeTarget: web, imageTagVariable: TAG}}":              "",
		"version: 1\nimages: {web: {bakeFile: docker-bake.hcl, bakeTarget: web, imageTagVariable: TAG, builder: ci}}": "",
	} {
		err := check(config)

		if want == "" && err != nil ||
			want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: error = %v; want %q", config, err, want)
		}
	}
}
