package project

import (
	"strings"
	"testing"
)

func TestVersionMatches(t *testing.T) {
	for _, test := range []struct {
		required, version string
		want              bool
	}{
		{"1.15", "1.15.8", true}, {"1.15", "1.15", true}, {"1.15", "1.16.0", false}, {"1.1", "1.15.0", false},
		{"4", "4.3.2", true}, {"4", "14.0", false}, {"1.15.8", "1.15", false}, {"4", "", false},
	} {
		if got := VersionMatches(test.required, test.version); got != test.want {
			t.Errorf("VersionMatches(%q, %q) = %v", test.required, test.version, got)
		}
	}
}

// TestToolsValidation locates the problems of the tools section.
func TestToolsValidation(t *testing.T) {
	err := check("version: 1\ntools:\n  image: 'a b'\n  versions: {helm: x, nope: '1'}\n")

	for _, want := range []string{
		"taito.yaml:3:3: tools.image must be an image reference",
		"taito.yaml:4:14: tools.versions.helm must be a version",
		`taito.yaml:4:23: tools.versions has an unknown tool "nope"`,
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("error %v, want %q", err, want)
		}
	}
}
