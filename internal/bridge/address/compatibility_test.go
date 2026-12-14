package address

import (
	"slices"
	"testing"
)

func TestNormalizedCommandKeepsArgumentsSeparate(t *testing.T) {
	tests := []struct{ args, want []string }{
		{
			[]string{"db", "copy", "between:dev:test", "snapshot"},
			[]string{"db-copy-between:dev:test", "snapshot"},
		},
		{
			[]string{"exec:server", "/bin/sh", "-c", "one\ntwo", "", "*"},
			[]string{"exec:server", "/bin/sh", "-c", "one\ntwo", "", "*"},
		},
		{[]string{"secret", "show:dev", "file"}, []string{"secret-show:dev", "file"}},
		{[]string{"env", "merge:dev", "test"}, []string{"env-merge:dev", "test"}},
		{[]string{"db-connect:pr-30", "user name"}, []string{"db-connect:pr-30", "user name"}},
	}

	for _, test := range tests {
		if got := Normalize(test.args); !slices.Equal(got, test.want) {
			t.Errorf("Normalize(%q) = %q; want %q", test.args, got, test.want)
		}
	}
}

func TestResolveSelectsLegacyAddressOnce(t *testing.T) {
	tests := []struct {
		args   []string
		name   string
		env    string
		dest   string
		target string
		help   bool
	}{
		{[]string{"db", "proxy:dev:db", "5432"}, "db-proxy", "dev", "", "db", false},
		{[]string{"db", "proxy:db:pr-17", ""}, "db-proxy", "pr-17", "", "db", false},
		{[]string{"env", "merge:master:stag", "--help"}, "env-merge", "prod", "stag", "", true},
		{[]string{"exec:server", "curl", "--help"}, "exec", "local", "", "server", false},
		{[]string{"secret", "update:prod"}, "secret-rotate", "prod", "", "", false},
	}

	for _, test := range tests {
		got := Resolve(test.args)

		if got.Name != test.name || got.Environment != test.env || got.Destination != test.dest ||
			got.Target != test.target || got.Help != test.help {
			t.Errorf(
				"Resolve(%q) = %+v; want %q/%q/%q/%q help=%t",
				test.args,
				got,
				test.name,
				test.env,
				test.dest,
				test.target,
				test.help,
			)
		}
	}
}
