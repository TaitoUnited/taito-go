package process

import "testing"

func TestDestructive(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		argv []string
		want bool
	}{
		{[]string{"terraform", "destroy", "-auto-approve"}, true},
		{[]string{"terraform", "apply", "-destroy"}, true},
		{[]string{"terraform", "apply"}, false},
		{[]string{"pulumi", "destroy", "--stack", "pr-12", "--yes"}, true},
		{[]string{"pulumi", "stack", "rm", "--stack", "pr-12", "--yes"}, true},
		{[]string{"pulumi", "up", "--stack", "dev"}, false},
		{[]string{"pulumi", "stack", "output", "--stack", "dev"}, false},
		{[]string{"/usr/local/bin/helm", "uninstall", "shop-dev"}, true},
		{[]string{"helm", "upgrade", "--install", "shop-dev", "chart"}, false},
		{[]string{"kubectl", "delete", "pods", "-l", "release=x"}, true},
		{[]string{"kubectl", "get", "pods"}, false},
		{[]string{"gcloud", "secrets", "delete", "x", "--quiet"}, true},
		{[]string{"upctl", "database", "delete", "x"}, true},
		{[]string{"upctl", "kubernetes", "config", "x"}, false},
		{[]string{"aws", "secretsmanager", "delete-secret", "--secret-id", "x"}, true},
		{[]string{"aws", "secretsmanager", "get-secret-value"}, false},
		{[]string{"docker", "compose", "down", "--volumes"}, true},
		{[]string{"docker", "--host", "ssh://web", "compose", "down"}, false},
		{[]string{"psql", "-c", "DROP DATABASE IF EXISTS \"app\""}, true},
		{[]string{"mysql", "--execute", "drop database app; create database app"}, true},
		{[]string{"psql", "-c", "select 1"}, false},
		{[]string{"sqitch", "revert", "--to", "@HEAD^"}, true},
		{[]string{"sqitch", "deploy"}, false},
		{nil, false},
	} {
		if got := Destructive(Command{Arguments: test.argv}); got != test.want {
			t.Errorf("Destructive(%q) = %t, want %t", test.argv, got, test.want)
		}
	}
}
