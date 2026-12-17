package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/selfupdate"
)

// installRelease writes an extracted release of version into root, and
// returns its binary.
func installRelease(t *testing.T, root, version string) string {
	t.Helper()

	bundle := filepath.Join(root, selfupdate.BundleName(version))

	if err := os.MkdirAll(filepath.Join(bundle, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	for name, content := range map[string]string{
		"VERSION": version + "\n", "activate": "#!/bin/sh\n", "bin/taito-go": "binary",
	} {
		if err := os.WriteFile(filepath.Join(bundle, name), []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	return filepath.Join(bundle, "bin", "taito-go")
}

// upgradeIn runs the upgrade command as the release 1.0.0 that is linked
// into a directory of PATH, with 0.9.0 installed before it. The releases
// are those of a server that answers nothing: a test names its version.
func upgradeIn(t *testing.T, args ...string) (result, string, string) {
	t.Helper()

	directory, err := filepath.EvalSymlinks(t.TempDir())

	if err != nil {
		t.Fatal(err)
	}

	root, bin := filepath.Join(directory, "share"), filepath.Join(directory, "bin")
	installRelease(t, root, "0.9.0")
	binary := installRelease(t, root, "1.0.0")
	link := filepath.Join(bin, "taito-go")

	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(binary, link); err != nil {
		t.Fatal(err)
	}

	previousExecutable, previousLook, previousClient := executablePath, lookPath, releaseClient
	executablePath = func() (string, error) { return binary, nil }
	lookPath = func(string) (string, error) { return link, nil }
	releaseClient = func() (selfupdate.Client, error) {
		return selfupdate.Client{BaseURL: "http://127.0.0.1:1"}, nil
	}

	t.Cleanup(func() {
		executablePath, lookPath, releaseClient = previousExecutable, previousLook, previousClient
	})

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin: strings.NewReader(
			"",
		),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err = run(context.Background(), app, append([]string{"upgrade"}, args...))

	return result{stdout.String(), stderr.String(), err, runner}, root, bin
}

// A release that was installed before is activated again, and nothing is
// downloaded.
func TestUpgradeGoesBackToAnInstalledRelease(t *testing.T) {
	out, root, bin := upgradeIn(t, "v0.9.0")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	bundle := filepath.Join(root, selfupdate.BundleName("0.9.0"))

	if want := filepath.Join(
		bundle,
		"activate",
	) + " " + bundle + " " + bin; out.runner.Text() != want {
		t.Errorf("ran %q, want %q", out.runner.Text(), want)
	}

	if !strings.Contains(
		out.stdout,
		"Taito Go 0.9.0 is now the taito-go in "+bin+". It was 1.0.0.",
	) ||
		!strings.Contains(out.stdout, "taito-go upgrade 1.0.0") {
		t.Errorf("output %q", out.stdout)
	}
}

func TestUpgradeToTheInstalledVersionDoesNothing(t *testing.T) {
	out, _, _ := upgradeIn(t, "1.0.0")

	if out.err != nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout, "Taito Go 1.0.0 is installed already.") {
		t.Errorf("output %q, ran %q: %v", out.stdout, out.runner.Text(), out.err)
	}
}

func TestUpgradeFailsBeforeItChangesAnything(t *testing.T) {
	// The release cannot be downloaded.
	out, root, _ := upgradeIn(t, "2.0.0")

	if out.err == nil ||
		!strings.Contains(out.err.Error(), "check that the release 2.0.0 exists") ||
		len(out.runner.Calls) != 0 {
		t.Errorf("error %v, ran %q", out.err, out.runner.Text())
	}

	if left, _ := os.ReadDir(root); len(left) != 2 {
		t.Errorf("the directory of the releases has %v", left)
	}

	if out, _, _ := upgradeIn(t, "--check", "1.0.0"); out.err == nil ||
		!strings.Contains(out.err.Error(), "--check takes no VERSION") {
		t.Errorf("--check with a version: %v", out.err)
	}

	if out, _, _ := upgradeIn(t, "../../x"); out.err == nil ||
		!strings.Contains(out.err.Error(), "invalid version") {
		t.Errorf("a path as the version: %v", out.err)
	}
}

// The link on PATH belongs to something else: there is no link to move.
func TestUpgradeNeedsTheLinkOfTheRelease(t *testing.T) {
	previous := lookPath

	t.Cleanup(func() { lookPath = previous })

	previousExecutable := executablePath

	t.Cleanup(func() { executablePath = previousExecutable })

	other := filepath.Join(t.TempDir(), "taito-go")

	if err := os.WriteFile(other, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}

	directory := t.TempDir()
	binary := installRelease(t, directory, "1.0.0")
	installRelease(t, directory, "0.9.0")

	executablePath = func() (string, error) { return binary, nil }
	lookPath = func(string) (string, error) { return other, nil }

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}
	app := &App{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}

	if err := run(context.Background(), app, []string{"upgrade", "0.9.0"}); err == nil ||
		!strings.Contains(err.Error(), "is not a link to the release that runs") ||
		len(runner.Calls) != 0 {
		t.Errorf("error %v, ran %q", err, runner.Text())
	}
}
