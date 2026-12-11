package compose

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseHost(t *testing.T) {
	for _, test := range []struct {
		value             string
		destination, port string
		fails             string
	}{
		{value: "ssh://app1.example.com", destination: "app1.example.com"},
		{value: "ssh://deploy@app1.example.com", destination: "deploy@app1.example.com"},
		{value: "ssh://deploy@app1.example.com:2222", destination: "deploy@app1.example.com", port: "2222"},
		{value: "ssh://deploy@10.0.0.5/", destination: "deploy@10.0.0.5"},
		{value: "ssh://[2001:db8::1]:22", destination: "[2001:db8::1]", port: "22"},
		{value: "tcp://app1:2375", fails: "not over tcp:// or unix://"},
		{value: "unix:///var/run/docker.sock", fails: "not over tcp:// or unix://"},
		{value: "app1.example.com", fails: "must be an SSH URL"},
		{value: "ssh:app1", fails: "must be an SSH URL"},
		{value: "ssh://deploy:secret@app1", fails: "must not hold a password"},
		{value: "ssh://app1/srv", fails: "without a path"},
		{value: "ssh://app1?x=1", fails: "without a path"},
		{value: "ssh://app1:0", fails: "invalid port"},
		{value: "ssh://app1:", fails: "empty port"},
		{value: "ssh://-oProxyCommand=touch", fails: "invalid host name"},
		{value: "ssh://-x@app1", fails: "invalid user name"},
		{value: "ssh://", fails: "invalid host name"},
	} {
		host, err := ParseHost(test.value)

		switch {
		case test.fails != "":
			if err == nil || !strings.Contains(err.Error(), test.fails) {
				t.Errorf("%s: %v", test.value, err)
			}
		case err != nil || host.Destination != test.destination || host.Port != test.port || host.URL != test.value:
			t.Errorf("%s: %+v, %v", test.value, host, err)
		}
	}
}

func TestRemoteProjectPlans(t *testing.T) {
	host, err := ParseHost("ssh://deploy@app1:2222")

	if err != nil {
		t.Fatal(err)
	}

	project := Project{Directory: "/p", Name: "acme", Files: []string{"compose.yaml"}, Host: &host}

	for _, test := range []struct {
		request Request
		want    []string
	}{
		// On a server the containers always run in the background.
		{Request{Action: "start"}, []string{"up --detach"}},
		{Request{Action: "restart"}, []string{"stop", "up --detach"}},
		{Request{Action: "start", Clean: true}, []string{"up --force-recreate --build --remove-orphans --renew-anon-volumes --detach"}},
		{Request{Action: "deploy"}, []string{"pull", "up --detach --remove-orphans --no-build"}},
		{Request{Action: "deploy", Services: []string{"web", "worker"}}, []string{"pull -- web worker", "up --detach --remove-orphans --no-build -- web worker"}},
	} {
		test.request.Project = project
		plan, err := test.request.Plan(false)

		if err != nil || len(plan) != len(test.want) {
			t.Fatalf("%+v: %v %v", test.request, plan, err)
		}

		for index, command := range plan {
			prefix := []string{"docker", "--host", "ssh://deploy@app1:2222", "compose", "--project-name", "acme", "-f", "/p/compose.yaml"}

			if !slices.Equal(command.Arguments[:len(prefix)], prefix) || strings.Join(command.Arguments[len(prefix):], " ") != test.want[index] {
				t.Errorf("%s: %q", test.request.Action, command.Arguments)
			}
		}
	}

	if _, err := (Request{Project: project, Action: "deploy", Services: []string{"-x"}}).Plan(false); err == nil {
		t.Error("an option as a service was accepted")
	}

	// Without a host nothing changes.
	project.Host = nil

	plan, err := Request{Project: project, Action: "start"}.Plan(false)

	if err != nil || slices.Contains(plan[0].Arguments, "--host") || slices.Contains(plan[0].Arguments, "--detach") {
		t.Errorf("local start: %q %v", plan, err)
	}
}

// TestSecretScripts runs the scripts of WriteSecret and PruneSecrets with
// a local sh in place of ssh: the files get mode 0600 in a directory with
// mode 0700, and pruning removes only files that an earlier copy wrote.
func TestSecretScripts(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}

	directory := filepath.Join(t.TempDir(), "srv", "secrets")
	host := Host{Destination: "deploy@app1", Port: "2222"}

	run := func(arguments []string, stdin string) {
		t.Helper()

		// ssh -T -p PORT -- DESTINATION 'sh -c SCRIPT'
		if !slices.Equal(arguments[:5], []string{"ssh", "-T", "-p", "2222", "--"}) || arguments[5] != "deploy@app1" {
			t.Fatalf("ssh arguments %q", arguments)
		}

		cmd := exec.Command("sh", "-c", arguments[6]) //nolint:forbidigo // runs the remote command of a plan
		cmd.Stdin = strings.NewReader(stdin)

		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, output)
		}
	}

	write := host.WriteSecret(directory, "api-key")

	if strings.Contains(strings.Join(write.Arguments, " "), "value-1") {
		t.Fatal("the value is in the arguments")
	}

	run(write.Arguments, "value-1")
	run(host.WriteSecret(directory, "old").Arguments, "old value")
	run(host.PruneSecrets(directory, []string{"api-key", "old"}).Arguments, "")

	if err := os.WriteFile(filepath.Join(directory, "mine"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The next copy has no old: its file goes, and mine, which Taito did
	// not write, stays.
	run(host.WriteSecret(directory, "api-key").Arguments, "value-2")
	run(host.PruneSecrets(directory, []string{"api-key"}).Arguments, "")

	info, err := os.Stat(directory)

	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory: %v %v", info, err)
	}

	file, err := os.Stat(filepath.Join(directory, "api-key"))

	if err != nil || file.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", file, err)
	}

	if data, err := os.ReadFile(filepath.Join(directory, "api-key")); err != nil || string(data) != "value-2" {
		t.Errorf("value: %q %v", data, err)
	}

	if _, err := os.Stat(filepath.Join(directory, "old")); !os.IsNotExist(err) {
		t.Errorf("old secret: %v", err)
	}

	if _, err := os.Stat(filepath.Join(directory, "mine")); err != nil {
		t.Errorf("a file that Taito did not write: %v", err)
	}

	entries, _ := os.ReadDir(directory)

	for _, entry := range entries {
		if strings.Contains(entry.Name(), "taito-new") {
			t.Errorf("leftover %s", entry.Name())
		}
	}
}
