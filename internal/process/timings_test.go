package process

import (
	"testing"
	"time"
)

// A name has the command words of a tool that Taito knows, and nothing
// else: an argument of another program may be a value.
func TestTimedNameHasNoOptionsOrValues(t *testing.T) {
	for _, test := range []struct {
		want      string
		arguments []string
	}{
		{"terraform init", []string{"terraform", "init", "-reconfigure", "-backend-config=bucket=b"}},
		{
			"gcloud run jobs executions",
			[]string{"gcloud", "run", "jobs", "executions", "describe", "migrate-abc"},
		},
		{"gcloud secrets delete", []string{"gcloud", "secrets", "delete", "mysecret"}},
		{"kubectl get", []string{"kubectl", "--context", "c", "--namespace", "n", "get", "pods"}},
		{"pulumi stack output", []string{"pulumi", "stack", "output", "--stack", "dev", "--json"}},
		{"pulumi up", []string{"pulumi", "up", "--stack", "dev", "--policy-pack", "/p", "--yes"}},
		{"kubectl exec", []string{"kubectl", "exec", "web", "sh"}},
		{
			"docker compose up",
			[]string{"docker", "compose", "--project-name", "shop", "up", "--detach", "web"},
		},
		{"/usr/bin/terraform apply", []string{"/usr/bin/terraform", "apply", "-auto-approve"}},
		{"psql", []string{"psql", "shop"}},
		{"sh", []string{"sh", "-c", "echo secret"}},
		{"./s.sh", []string{"./s.sh", "hunter2", "passwd"}},
		{"terraform init", []string{"docker", "run", "--rm", "image", "terraform", "init"}},
	} {
		command := New("", test.arguments...)

		// A wrapper names the command that it wraps.
		if test.arguments[0] == "docker" && test.want == "terraform init" {
			command.TimedAs = "terraform init"
		}

		if got := timedName(command); got != test.want {
			t.Errorf("%v: %q, want %q", test.arguments, got, test.want)
		}
	}
}

// Programs that ran at the same time are busy time once.
func TestTimingsBusy(t *testing.T) {
	start := time.Now().Add(-10 * time.Second)
	timings := &Timings{spans: [][2]time.Time{
		{start, start.Add(4 * time.Second)},
		{start.Add(2 * time.Second), start.Add(5 * time.Second)},
		{start.Add(7 * time.Second), start.Add(8 * time.Second)},
	}}

	if got := timings.Busy(); got != 6*time.Second {
		t.Errorf("busy %s, want 6s", got)
	}

	var none *Timings

	none.Record("x", start)
}
