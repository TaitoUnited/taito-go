package project

import "testing"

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
