package project

import (
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// TestImageTagValue reads imageTagValue as one value path or a list, and
// refuses a list with an invalid or a repeated path.
func TestImageTagValue(t *testing.T) {
	release := func(value string) string {
		return `version: 1
name: shop
kubernetes: {context: ctx, namespace: shop}
deployments:
  helm:
    app:
      name: shop
      chart: chart
      imageTagValue: ` + value + "\n"
	}

	for value, want := range map[string][]string{
		"image.tag": {"image.tag"},
		"[build.imageTag, global.build.imageTag]": {"build.imageTag", "global.build.imageTag"},
	} {
		file, err := parseConfig([]byte(release(value)))

		if err != nil {
			t.Fatalf("%s: %v", value, err)
		}

		config, err := file.Resolve("")

		if err != nil {
			t.Fatal(err)
		}

		if got := config.Deployments.Helm["app"].ImageTagValue; !slices.Equal(got, want) {
			t.Errorf("%s: %v", value, got)
		}
	}

	for value, problem := range map[string]string{
		"[image.tag, image.tag]": `lists imageTagValue "image.tag" twice`,
		"[image.tag, 'a..b']":    "needs a dot-separated imageTagValue",
	} {
		if _, err := parseConfig([]byte(release(value))); err == nil ||
			!strings.Contains(err.Error(), problem) {
			t.Errorf("%s: %v", value, err)
		}
	}

	// One path is written as a string, as config show prints it.
	for paths, want := range map[string]ValuePaths{
		"imageTagValue: image.tag\n":             {"image.tag"},
		"imageTagValue:\n    - a.b\n    - c.d\n": {"a.b", "c.d"},
	} {
		data, err := yaml.Marshal(map[string]ValuePaths{"imageTagValue": want})

		if err != nil || string(data) != paths {
			t.Errorf("%v: %q %v", want, data, err)
		}
	}
}
