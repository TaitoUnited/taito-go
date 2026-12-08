package bridge

import (
	"slices"
	"testing"
)

func TestCloudPluginsAddTheirSteps(t *testing.T) {
	names := func(command, plugin string) []string {
		var names []string

		for _, step := range builtinSteps.Steps(command, plugin) {
			names = append(names, step.Name)
		}

		return names
	}

	for _, test := range []struct {
		command, plugin string
		want            []string
	}{
		{"zone-apply", "gcp-zone", []string{"zone.auth", "zone.cluster", "build-pool", "uptime.channels", "uptime.alerts"}},
		{"zone-apply", "aws-zone", []string{"cloud.prepare", "zone.cluster"}},
		{"auth", "upcloud", []string{"cloud.prepare"}},
		{"auth", "upcloud-zone", []string{"zone.auth", "cloud.auth"}},
		{"env-apply", "aws", []string{"cloud.prepare", "ci.credentials", "functions.restart-tip"}},
		{"env-apply", "gcp", []string{"cloud.prepare", "db.proxy.start", "projects.check"}},
		{"auth", "gcp", []string{"cloud.prepare", "db.proxy.start", "cloud.auth"}},
	} {
		if got := names(test.command, test.plugin); !slices.Equal(got, test.want) {
			t.Errorf("%s %s = %q, want %q", test.command, test.plugin, got, test.want)
		}
	}

	zone := map[string]string{"taito_command": "zone-apply"}
	project := map[string]string{"taito_command": "env-apply"}
	step, _, _ := testStep(t, zone)
	auth, _ := builtinSteps.Lookup("zone-apply", "go:/gcp-zone/zone.auth")

	if !auth.Applies(step) {
		t.Fatal("zone authentication skipped for a zone command")
	}

	step, _, _ = testStep(t, project)

	if auth.Applies(step) {
		t.Fatal("zone authentication applies to project commands")
	}
}
