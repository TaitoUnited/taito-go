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

func TestImageRepositoryIsARepositoryWithoutATag(t *testing.T) {
	for config, want := range map[string]string{
		"version: 1\nimages: {web: {repository: registry.example.com/shop/web}}":                             "",
		"version: 1\nimages: {web: {repository: localhost:5000/shop/web}}":                                   "",
		"version: 1\nimages: {web: {repository: registry.example.com/shop/web:1.4.2}}":                       "without a tag",
		"version: 1\nimages: {web: {repository: registry.example.com/web@sha256:ab}}":                        "without a tag",
		"version: 1\nimages: {tag: {repository: registry.example.com/shop/tag}}":                             "rename the image",
		"version: 1\nimages: {web: {promote: {from: '${image.repository}:a', to: '${image.repository}:b'}}}": "sets no repository",
		"version: 1\nimages: {web: {}}": "a repository",
		"version: 1\nimages: {api-server: {repository: a.example.com/one}, api_server: {repository: a.example.com/two}}": "both get the value TAITO_IMAGE_API_SERVER",
	} {
		err := check(config)

		if want == "" && err != nil ||
			want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: error = %v; want %q", config, err, want)
		}
	}
}

func TestProjectValuesHaveTheImageReferences(t *testing.T) {
	config := Effective{Images: map[string]Image{
		"api-server": {Repository: "registry.example.com/shop/api"},
		"fixed":      {BakeFile: "docker-bake.hcl"},
	}}

	if values := config.ProjectValues(""); values["TAITO_IMAGE_API_SERVER"] != "" {
		t.Fatalf("without a tag: %v", values)
	}

	values := config.ProjectValues("1.4.2")

	if values["TAITO_IMAGE_API_SERVER"] != "registry.example.com/shop/api:1.4.2" ||
		values["TAITO_IMAGE_FIXED"] != "" {
		t.Fatalf("values: %v", values)
	}
}
