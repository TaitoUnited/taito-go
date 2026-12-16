package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// invokeFiles runs a command in a project with the given files, by path.
func invokeFiles(t *testing.T, files map[string]string, args ...string) result {
	t.Helper()

	return invokeFilesWith(t, files, nil, args...)
}

// invokeFilesWith is invokeFiles with responses of the runner.
func invokeFilesWith(
	t *testing.T,
	files map[string]string,
	responses []*processtest.Response,
	args ...string,
) result {
	t.Helper()

	directory := t.TempDir()

	for name, content := range files {
		path := filepath.Join(directory, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer

	// Git ignores none of the files, unless the test says otherwise.
	runner := &processtest.Runner{}
	runner.Responses = append(runner.Responses, responses...)
	runner.On("git", "check-ignore").Fails(1, "")

	app := &App{
		Stdin: strings.NewReader(
			"",
		),
		Stdout: &stdout,
		Stderr: &stderr,
		Runner: runner,
		Dir:    directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

var partsProject = map[string]string{
	"taito.yaml":                    "version: 1\nname: shop\n\n# What the files read.\nvariables:\n  DOMAIN: example.com\n",
	".taito/links.yaml":             "# yaml-language-server: $schema=https://example.com/part.json\n# Where to look.\nlinks:\n  app:\n    url: http://localhost:8080\n",
	".taito/environments/prod.yaml": "links:\n  app:\n    url: https://${var.DOMAIN}\n",
}

// Commands read a configuration that is split into parts as one.
func TestCommandsReadTheParts(t *testing.T) {
	out := invokeFiles(t, partsProject, "links", "--env", "prod")

	if out.err != nil || !strings.Contains(out.stdout, "https://example.com") {
		t.Errorf("links: error %v, output %q", out.err, out.stdout)
	}

	out = invokeFiles(t, partsProject, "config", "validate")

	for _, want := range []string{
		"Valid configuration", "with part: .taito/environments/prod.yaml", "with part: .taito/links.yaml",
	} {
		if out.err != nil || !strings.Contains(out.stdout, want) {
			t.Errorf("validate: error %v, output lacks %q:\n%s", out.err, want, out.stdout)
		}
	}

	out = invokeFiles(t, partsProject, "config", "validate", "--output", "json")

	if want := `"parts":[".taito/environments/prod.yaml",".taito/links.yaml"]`; !strings.Contains(
		out.stdout, want,
	) {
		t.Errorf("validate --output json lacks %s:\n%s", want, out.stdout)
	}

	out = invokeFiles(t, partsProject, "config", "explain", "--env", "prod")

	if want := ".taito/environments/prod.yaml, .taito/links.yaml"; !strings.Contains(
		out.stdout,
		want,
	) {
		t.Errorf("explain lacks %q:\n%s", want, out.stdout)
	}
}

// config print writes the parts and taito.yaml as one file, as they are
// written: with comments, and with variables not replaced.
func TestConfigPrint(t *testing.T) {
	out := invokeFiles(t, partsProject, "config", "print")

	want := `version: 1
name: shop
# What the files read.
variables:
  DOMAIN: example.com
# Where to look.
links:
  app:
    url: http://localhost:8080
environments:
  prod:
    links:
      app:
        url: https://${var.DOMAIN}
`

	if out.err != nil || out.stdout != want {
		t.Fatalf("error %v, output:\n%s\nwant:\n%s", out.err, out.stdout, want)
	}

	// The output is the same configuration as one file.
	single := invokeFiles(t, map[string]string{"taito.yaml": out.stdout}, "links", "--env", "prod")

	if single.err != nil || !strings.Contains(single.stdout, "https://example.com") {
		t.Errorf("links of the printed file: error %v, output %q", single.err, single.stdout)
	}

	// A project without parts prints its taito.yaml.
	out = invokeFiles(
		t,
		map[string]string{"taito.yaml": "version: 1\nname: shop\n"},
		"config",
		"print",
	)

	if out.err != nil || out.stdout != "version: 1\nname: shop\n" {
		t.Errorf("error %v, output %q", out.err, out.stdout)
	}
}

// A problem in a part names the part.
func TestPartProblemNamesTheFile(t *testing.T) {
	out := invokeFiles(t, map[string]string{
		"taito.yaml":        "version: 1\n",
		".taito/links.yaml": "links:\n  app:\n    colour: red\n",
	}, "config", "validate")

	if out.err == nil || !strings.Contains(
		filepath.ToSlash(
			out.err.Error(),
		),
		".taito/links.yaml:3:5: field colour is not allowed here",
	) {
		t.Errorf("error %v", out.err)
	}
}

// A rule that ignores all of .taito, as the first previews wrote it, is
// reported: a part added there would not be committed.
func TestOldIgnoreRuleIsReported(t *testing.T) {
	files := map[string]string{
		"taito.yaml": "version: 1\n",
		".gitignore": "node_modules\n/.taito/\n",
	}
	want := ".gitignore:2 ignores all of .taito, where the parts of the configuration are kept; " +
		"ignore only /.taito/tmp/ in .gitignore"

	if out := invokeFiles(t, files, "config", "validate"); out.err != nil ||
		!strings.Contains(out.stderr, want) {
		t.Errorf("validate: error %v, stderr %q", out.err, out.stderr)
	}

	if out := invokeFiles(t, files, "doctor"); !strings.Contains(out.stdout, want) {
		t.Errorf("doctor lacks the warning:\n%s", out.stdout)
	}

	files[".gitignore"] = "/.taito/tmp/\n"

	if out := invokeFiles(t, files, "config", "validate"); out.err != nil ||
		strings.Contains(out.stderr, "ignores") {
		t.Errorf("validate: error %v, stderr %q", out.err, out.stderr)
	}
}

// A part that Git ignores would be missing from the repository: the
// configuration is not valid.
func TestIgnoredPartIsAProblem(t *testing.T) {
	ignored := &processtest.Runner{}
	ignored.On("git", "check-ignore").Returns("")

	out := invokeFilesWith(t, partsProject, ignored.Responses, "config", "validate")

	if out.err == nil || !strings.Contains(
		filepath.ToSlash(out.err.Error()),
		".taito/links.yaml: Git ignores this part of the configuration",
	) || !strings.Contains(out.err.Error(), "ignore only /.taito/tmp/ in .gitignore") {
		t.Errorf("error %v", out.err)
	}
}
