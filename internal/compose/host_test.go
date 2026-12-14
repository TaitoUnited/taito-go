package compose

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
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
		{value: "ssh://[2001:db8::1]:22", destination: "2001:db8::1", port: "22"},
		{value: "ssh://deploy@[2001:db8::1]", destination: "deploy@2001:db8::1"},
		// An alias of ~/.ssh/config may hold underscores.
		{value: "ssh://deploy@my_server", destination: "deploy@my_server"},
		{value: "ssh://_alias_:2222", destination: "_alias_", port: "2222"},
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
		{value: "ssh://app_1-", fails: "invalid host name"},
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
		// On a server the containers always run in the background, from
		// images that the server builds only with --build.
		{Request{Action: "start"}, []string{"up --no-build --detach"}},
		{Request{Action: "start", Build: true}, []string{"up --build --detach"}},
		{Request{Action: "restart"}, []string{"stop", "up --no-build --detach"}},
		{Request{Action: "start", Clean: true}, []string{"up --force-recreate --no-build --remove-orphans --renew-anon-volumes --detach"}},
		{Request{Action: "start", Clean: true, Build: true}, []string{"up --force-recreate --build --remove-orphans --renew-anon-volumes --detach"}},
		{Request{Action: "clean", Service: "web"}, []string{"stop web", "rm --force web", "up --force-recreate --no-build --no-start web", "start web"}},
		{Request{Action: "clean", Service: "web", Build: true}, []string{"stop web", "rm --force web", "up --force-recreate --build --no-start web", "start web"}},
		{Request{Action: "deploy"}, []string{"pull", "up --detach --remove-orphans --no-build"}},
		{Request{Action: "deploy", Services: []string{"web", "worker"}}, []string{"pull -- web worker", "up --detach --remove-orphans --no-build -- web worker"}},
	} {
		test.request.Project = project
		plan, err := test.request.Plan(false)

		if err != nil || len(plan) != len(test.want) {
			t.Fatalf("%+v: %v %v", test.request, plan, err)
		}

		for index, command := range plan {
			prefix := []string{
				"docker",
				"--host",
				"ssh://deploy@app1:2222",
				"compose",
				"--project-name",
				"acme",
				"-f",
				"/p/compose.yaml",
			}

			if !slices.Equal(command.Arguments[:len(prefix)], prefix) ||
				strings.Join(command.Arguments[len(prefix):], " ") != test.want[index] {
				t.Errorf("%s: %q", test.request.Action, command.Arguments)
			}

			// The engine and TLS settings of the shell do not reach it.
			if !slices.Equal(command.Unset, DockerEndpointVariables) {
				t.Errorf("%s: unset %q", test.request.Action, command.Unset)
			}
		}
	}

	if _, err := (Request{Project: project, Action: "deploy", Services: []string{"-x"}}).Plan(
		false,
	); err == nil {
		t.Error("an option as a service was accepted")
	}

	// Inherited settings, such as legacy.variables, cannot set them either.
	plan, err := Request{
		Project:   project,
		Action:    "status",
		Inherited: []string{"DOCKER_TLS_VERIFY=1", "taito_env=prod"},
	}.Plan(
		false,
	)

	if err != nil || !slices.Equal(plan[0].Inherited, []string{"taito_env=prod"}) {
		t.Errorf("inherited on a server: %q %v", plan[0].Inherited, err)
	}

	// Without a host nothing changes: local uses the engine of the shell.
	project.Host = nil

	plan, err = Request{
		Project:   project,
		Action:    "start",
		Inherited: []string{"DOCKER_HOST=unix:///x"},
	}.Plan(
		false,
	)

	if err != nil || slices.Contains(plan[0].Arguments, "--host") ||
		slices.Contains(plan[0].Arguments, "--detach") ||
		len(plan[0].Unset) != 0 ||
		len(plan[0].Inherited) != 1 {
		t.Errorf("local start: %q %v", plan, err)
	}
}

// TestSecretScripts runs the script of CopySecrets with a local sh in place
// of ssh: the files get mode 0600 in a directory with mode 0700, and a copy
// removes only files that an earlier copy wrote.
func TestSecretScripts(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}

	directory := filepath.Join(t.TempDir(), "srv", "secrets")
	host := Host{Destination: "deploy@app1", Port: "2222"}
	copySecrets := func(values map[string]string) {
		t.Helper()

		names := slices.Sorted(maps.Keys(values))
		stream := make([][]byte, 0, len(names))

		for _, name := range names {
			stream = append(stream, []byte(values[name]))
		}

		command := host.CopySecrets(directory, names, SecretAccess{})

		for _, value := range values {
			if value != "" && strings.Contains(strings.Join(command.Arguments, " "), value) {
				t.Fatal("a value is in the arguments")
			}
		}

		runRemote(t, command.Arguments, string(SecretStream(stream)))
	}

	// One copy writes every secret, whatever its bytes.
	copySecrets(
		map[string]string{
			"api-key": "value-1",
			"old":     "old value\n",
			"empty":   "",
			"binary":  "\x00\xff line\nnext",
		},
	)

	if err := os.WriteFile(filepath.Join(directory, "mine"), []byte("kept"), 0o600); err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]string{"old": "old value\n", "empty": "", "binary": "\x00\xff line\nnext"} {
		if data, err := os.ReadFile(
			filepath.Join(directory, name),
		); err != nil ||
			string(data) != want {
			t.Errorf("%s: %q %v", name, data, err)
		}
	}

	// The next copy has no old: its file goes, and mine, which Taito did
	// not write, stays.
	copySecrets(map[string]string{"api-key": "value-2"})

	info, err := os.Stat(directory)

	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("directory: %v %v", info, err)
	}

	file, err := os.Stat(filepath.Join(directory, "api-key"))

	if err != nil || file.Mode().Perm() != 0o600 {
		t.Fatalf("file: %v %v", file, err)
	}

	if data, err := os.ReadFile(
		filepath.Join(directory, "api-key"),
	); err != nil ||
		string(data) != "value-2" {
		t.Errorf("value: %q %v", data, err)
	}

	for _, gone := range []string{"old", "empty", "binary"} {
		if _, err := os.Stat(filepath.Join(directory, gone)); !os.IsNotExist(err) {
			t.Errorf("old secret %s: %v", gone, err)
		}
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

	// A stream with fewer values than names fails before it prunes.
	command := host.CopySecrets(directory, []string{"api-key", "other"}, SecretAccess{})
	//nolint:forbidigo // runs the remote command of a plan
	cmd := exec.Command("sh", "-c", command.Arguments[len(command.Arguments)-1])
	cmd.Stdin = strings.NewReader(string(SecretStream([][]byte{[]byte("value-3")})))

	if output, err := cmd.CombinedOutput(); err == nil ||
		!strings.Contains(string(output), "the value of secret other did not arrive") {
		t.Errorf("a short stream: %v %s", err, output)
	}
}

// TestSecretGroup gives a group read access: the files get mode 0640 and
// the directory 0750, both of the group. The test uses the primary group
// of the user, the only one that it surely may give them.
func TestSecretGroup(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}

	group := strconv.Itoa(os.Getgid())
	directory := filepath.Join(t.TempDir(), "secrets")
	host := Host{Destination: "deploy@app1", Port: "2222"}

	runRemote(
		t,
		host.CopySecrets(directory, []string{"api-key"}, SecretAccess{Group: group}).Arguments,
		string(SecretStream([][]byte{[]byte("v")})),
	)

	for path, want := range map[string]os.FileMode{directory: 0o750, filepath.Join(directory, "api-key"): 0o640} {
		info, err := os.Stat(path)

		if err != nil || info.Mode().Perm() != want {
			t.Errorf("%s: %v %v", path, info, err)
			continue
		}

		if stat, ok := info.Sys().(*syscall.Stat_t); ok && strconv.Itoa(int(stat.Gid)) != group {
			t.Errorf("%s: group %d", path, stat.Gid)
		}
	}

	// A group that the user is not in fails with the reason of chgrp.
	command := host.CopySecrets(
		filepath.Join(t.TempDir(), "other"),
		nil,
		SecretAccess{Group: "taito-no-such-group"},
	)
	//nolint:forbidigo // runs the remote command of a plan
	cmd := exec.Command("sh", "-c", command.Arguments[len(command.Arguments)-1])

	if output, err := cmd.CombinedOutput(); err == nil ||
		!strings.Contains(string(output), "taito-no-such-group") {
		t.Errorf("unknown group: %v %s", err, output)
	}

	for _, invalid := range []string{"-x", "a b", "$(id)", "a;b"} {
		if err := (SecretAccess{Group: invalid}).Validate(); err == nil {
			t.Errorf("group %q accepted", invalid)
		}
	}
}

func TestCheckCommand(t *testing.T) {
	host := Host{Destination: "deploy@app1", Port: "2222"}
	command := host.Check()

	if command.Stdin == nil || command.Label != "ssh check" {
		t.Errorf("check: %+v", command)
	}

	// The script fails with 127 when docker is not on the PATH, which has
	// only sh.
	bin := t.TempDir()

	if err := os.Symlink("/bin/sh", filepath.Join(bin, "sh")); err != nil {
		t.Fatal(err)
	}

	script := command.Arguments[len(command.Arguments)-1]
	//nolint:forbidigo // runs the remote command of a plan
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Env = []string{"PATH=" + bin}

	if output, err := cmd.CombinedOutput(); cmd.ProcessState == nil ||
		cmd.ProcessState.ExitCode() != 127 ||
		!strings.Contains(string(output), "docker is not on the PATH") {
		t.Errorf("without docker: %v %s", err, output)
	}
}

// runRemote runs the remote command of ssh arguments with a local sh, as
// the login shell of the server would: ssh -T OPTIONS -p 2222 --
// deploy@app1 COMMAND.
func runRemote(t *testing.T, arguments []string, stdin string) {
	t.Helper()

	want := []string{
		"ssh",
		"-T",
		"-o",
		"BatchMode=yes",
		"-o",
		"ConnectTimeout=15",
		"-p",
		"2222",
		"--",
		"deploy@app1",
	}

	if len(arguments) != len(want)+1 || !slices.Equal(arguments[:len(want)], want) {
		t.Fatalf("ssh arguments %q", arguments)
	}

	//nolint:forbidigo // runs the remote command of a plan
	cmd := exec.Command("sh", "-c", arguments[len(want)])
	cmd.Stdin = strings.NewReader(stdin)

	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, output)
	}
}

// TestSecretScriptsQuoteEverything runs the script with a directory and
// names that validation refuses, with quotes, spaces, $ and ;: each reaches
// the server as data, and runs nothing.
func TestSecretScriptsQuoteEverything(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}

	base := t.TempDir()
	directory := filepath.Join(base, `it's a "dir" $HOME;x`)
	host := Host{Destination: "deploy@app1", Port: "2222"}
	names := []string{"it's", "a b", "$HOME", "x;touch pwned", "`touch pwned`", `back\slash`}
	copySecrets := func(names []string) {
		t.Helper()

		values := make([][]byte, 0, len(names))

		for _, name := range names {
			values = append(values, []byte("value of "+name))
		}

		runRemote(
			t,
			host.CopySecrets(directory, names, SecretAccess{}).Arguments,
			string(SecretStream(values)),
		)
	}

	copySecrets(names)

	for _, name := range names {
		if data, err := os.ReadFile(
			filepath.Join(directory, name),
		); err != nil ||
			string(data) != "value of "+name {
			t.Errorf("%q: %q %v", name, data, err)
		}
	}

	if manifest, err := os.ReadFile(
		filepath.Join(directory, SecretManifest),
	); err != nil ||
		string(manifest) != strings.Join(names, "\n")+"\n" {
		t.Errorf("manifest: %q %v", manifest, err)
	}

	// The next copy keeps the names that stay, and removes the one that
	// goes, whatever its characters.
	copySecrets(names[1:])

	if _, err := os.Stat(filepath.Join(directory, "it's")); !os.IsNotExist(err) {
		t.Errorf("pruned secret: %v", err)
	}

	if _, err := os.Stat(filepath.Join(directory, "a b")); err != nil {
		t.Errorf("kept secret: %v", err)
	}

	// No name ran as a command, here or in the working directory of sh.
	for _, place := range []string{base, directory, "."} {
		if _, err := os.Stat(filepath.Join(place, "pwned")); !os.IsNotExist(err) {
			t.Errorf("a name ran as a command in %s", place)
		}
	}

	// A copy of no secrets empties the manifest.
	copySecrets(nil)

	if manifest, err := os.ReadFile(
		filepath.Join(directory, SecretManifest),
	); err != nil ||
		len(manifest) != 0 {
		t.Errorf("empty manifest: %q %v", manifest, err)
	}
}

func TestSingleQuoted(t *testing.T) {
	for word, want := range map[string]string{
		"":           "''",
		"plain":      "'plain'",
		"it's":       `'it'\''s'`,
		"$HOME; ls":  "'$HOME; ls'",
		`"double" \`: `'"double" \'`,
	} {
		if got := singleQuoted(word); got != want {
			t.Errorf("singleQuoted(%q) = %s, want %s", word, got, want)
		}

		// sh reads it back as the word.
		//nolint:forbidigo // checks the quoting with sh
		check := exec.Command("sh", "-c", "printf %s "+singleQuoted(word))

		if output, err := check.Output(); err != nil || string(output) != word {
			t.Errorf("sh read %q as %q: %v", word, output, err)
		}
	}
}
