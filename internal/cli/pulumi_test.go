package cli

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

const pulumiFixture = `version: 1
name: acme
deployments:
  pulumi:
    app: {directory: infra/app}
    base: {directory: infra/base}
  workflows:
    app:
      - pulumi: app
    outputs:
      - pulumi: app
        action: output
    teardown:
      - pulumi: app
        action: destroy
  lifecycle: {output: outputs, destroy: teardown}
environments:
  dev:
    deployments:
      pulumi:
        app: {backend: "gs://acme-dev-pulumi-state"}
        base: {backend: "gs://acme-dev-pulumi-state"}
  prod:
    deployments:
      pulumi:
        app: {backend: "gs://acme-prod-pulumi-state"}
  pr-*:
    extends: dev
    deployments:
      pulumi:
        app: {configFile: Pulumi.dev.yaml, createStack: true}
`

const pulumiKey = "gcpkms://projects/acme-dev/locations/europe-north1/keyRings/pulumi/cryptoKeys/state"

// pulumiProject writes a project with two Pulumi programs, whose policy
// pack is in the node_modules of the infra directory, as a package
// manager installs it.
func pulumiProject(t *testing.T) string {
	t.Helper()

	directory := t.TempDir()

	for name, content := range map[string]string{
		"taito.yaml":                pulumiFixture,
		"infra/app/Pulumi.yaml":     "name: acme-app\nruntime: nodejs\n",
		"infra/app/Pulumi.dev.yaml": "secretsprovider: " + pulumiKey + "\nencryptedkey: abc\n",
		"infra/base/Pulumi.yaml":    "name: acme-base\nruntime: nodejs\n",
		"infra/node_modules/@taito/infra-policies/PulumiPolicy.yaml": "runtime: nodejs\n",
	} {
		writeFile(t, filepath.Join(directory, name), content)
	}

	return directory
}

// invokePulumi runs a command in directory, with a terminal or without.
func invokePulumi(
	t *testing.T,
	directory string,
	terminal bool,
	prepare func(*processtest.Runner),
	args ...string,
) result {
	t.Helper()

	previous := stdinIsTerminal
	stdinIsTerminal = func(io.Reader) bool { return terminal }

	t.Cleanup(func() { stdinIsTerminal = previous })

	var stdout, stderr bytes.Buffer

	runner := &processtest.Runner{}

	if prepare != nil {
		prepare(runner)
	}

	app := &App{
		Stdin: strings.NewReader(""), Stdout: &stdout, Stderr: &stderr,
		Runner: runner, Dir: directory,
	}
	err := run(context.Background(), app, args)

	return result{stdout.String(), stderr.String(), err, runner}
}

// calls returns the recorded commands as lines, with the directory
// replaced by a dot.
func calls(directory string, runner *processtest.Runner) []string {
	lines := make([]string, len(runner.Calls))

	for index, command := range runner.Calls {
		lines[index] = strings.ReplaceAll(process.QuoteArgs(command.Arguments), directory, ".")
	}

	return lines
}

const (
	pulumiPack   = "./infra/node_modules/@taito/infra-policies"
	pulumiHidden = "PULUMI_OPTION_*"
)

// A deployment names the stack, the backend and the policy pack in the
// command, gives the program the image tag, and hides the options and
// the selections of the shell from Pulumi.
func TestDeployRunsPulumiUp(t *testing.T) {
	directory := pulumiProject(t)

	t.Setenv("PULUMI_OPTION_TARGET", "urn:other")
	t.Setenv("PULUMI_BACKEND_URL", "gs://another-project")
	t.Setenv("TAITO_IMAGE_TAG", "left-in-the-shell")

	out := invokePulumi(t, directory, false, nil,
		"deploy", "--env", "dev", "--image-tag", "abc123", "--yes", "app")
	want := []string{
		"pulumi up --stack dev --policy-pack " + pulumiPack + " --yes --non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Fatalf(
			"error: %v\n%s\n%s",
			out.err,
			strings.Join(calls(directory, out.runner), "\n"),
			out.stderr,
		)
	}

	command := out.runner.Calls[0]

	if command.Directory != filepath.Join(directory, "infra", "app") ||
		!slices.Equal(command.Environment, []string{
			"PULUMI_BACKEND_URL=gs://acme-dev-pulumi-state", "TAITO_IMAGE_TAG=abc123",
		}) ||
		!slices.Equal(command.Unset, []string{
			pulumiHidden, "PULUMI_STACK", "PULUMI_BACKEND_URL",
			"PULUMI_SKIP_CONFIRMATIONS", "PULUMI_RUN_PROGRAM", "PULUMI_CONTINUE_ON_ERROR",
		}) {
		t.Errorf("directory %s\nenvironment %q\nunset %q",
			command.Directory, command.Environment, command.Unset)
	}

	// A dry run previews with the same pack.
	out = invokePulumi(t, directory, false, nil,
		"deploy", "--env", "dev", "--image-tag", "abc123", "--dry-run", "app")
	want = []string{
		"pulumi preview --stack dev --diff --policy-pack " + pulumiPack + " --non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf("dry run: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}

	// A plan runs nothing, and shows that the rules are checked.
	out = invokePulumi(t, directory, false, nil,
		"deploy", "--env", "dev", "--image-tag", "abc123", "--yes", "--plan", "app")

	if out.err != nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout, "--policy-pack "+filepath.Join(directory, pulumiPack)) ||
		!strings.Contains(out.stdout, "PULUMI_BACKEND_URL=gs://acme-dev-pulumi-state") ||
		!strings.Contains(out.stdout, "TAITO_IMAGE_TAG=abc123") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	// Without a tag the program gets none, also not that of the shell.
	out = invokePulumi(t, directory, false, nil, "deploy", "--env", "dev", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 1 ||
		!slices.Contains(out.runner.Calls[0].Unset, "TAITO_IMAGE_TAG") ||
		len(out.runner.Calls[0].Environment) != 1 {
		t.Errorf("no tag: %v, %q", out.err, out.runner.Calls)
	}
}

// Pulumi stops without a terminal unless it has --yes, so Taito fails
// before any step runs. A person at a terminal gets the question of
// Pulumi.
func TestPulumiNeedsYesWithoutATerminal(t *testing.T) {
	directory := pulumiProject(t)

	for _, args := range [][]string{
		{"deploy", "--env", "dev", "--image-tag", "abc123", "app"},
		{"pulumi", "stack", "up", "--env", "dev", "app"},
		{"pulumi", "stack", "destroy", "--env", "dev", "app"},
	} {
		out := invokePulumi(t, directory, false, nil, args...)

		if out.err == nil || len(out.runner.Calls) != 0 ||
			!strings.Contains(out.err.Error(), "pass --yes") {
			t.Errorf("%v: %v, %d calls", args, out.err, len(out.runner.Calls))
		}
	}

	out := invokePulumi(t, directory, true, nil,
		"deploy", "--env", "dev", "--image-tag", "abc123", "app")
	want := []string{"pulumi up --stack dev --policy-pack " + pulumiPack}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf("terminal: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}
}

// Nothing runs without the policy pack or the backend.
func TestPulumiFailsWithoutThePolicyPackOrTheBackend(t *testing.T) {
	directory := pulumiProject(t)

	// base has no backend in prod.
	out := invokePulumi(
		t,
		directory,
		false,
		nil,
		"pulumi",
		"stack",
		"preview",
		"--env",
		"prod",
		"base",
	)

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.err.Error(), "has no backend for prod") ||
		!strings.Contains(out.err.Error(), "environments.prod.deployments.pulumi.base.backend") {
		t.Errorf("no backend: %v", out.err)
	}

	pack := filepath.Join(directory, "infra", "node_modules", "@taito", "infra-policies")

	if err := os.Remove(filepath.Join(pack, "PulumiPolicy.yaml")); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(pack); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"deploy", "--env", "dev", "--image-tag", "abc123", "--yes", "app"},
		{"deploy", "--env", "dev", "--image-tag", "abc123", "--dry-run", "app"},
		{"deploy", "--env", "dev", "--image-tag", "abc123", "--plan", "app"},
		{"pulumi", "stack", "up", "--env", "dev", "--yes", "base"},
		{"pulumi", "stack", "preview", "--env", "dev", "base"},
	} {
		out := invokePulumi(t, directory, false, nil, args...)

		if out.err == nil || len(out.runner.Calls) != 0 ||
			!strings.Contains(out.err.Error(), "@taito/infra-policies is not installed") {
			t.Errorf("%v: %v, %d calls", args, out.err, len(out.runner.Calls))
		}
	}

	// A workspace keeps the packages in the root of the repository.
	writeFile(t, filepath.Join(directory, "node_modules/@taito/infra-policies/PulumiPolicy.yaml"),
		"runtime: nodejs\n")

	out = invokePulumi(
		t,
		directory,
		false,
		nil,
		"pulumi",
		"stack",
		"preview",
		"--env",
		"dev",
		"base",
	)
	want := []string{
		"pulumi preview --stack dev --diff --policy-pack ./node_modules/@taito/infra-policies " +
			"--non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf(
			"pack of the root: %v\n%s",
			out.err,
			strings.Join(calls(directory, out.runner), "\n"),
		)
	}
}

// The environment of a pull request has its own stack, and the backend,
// the key and the settings file of the environment that it extends.
func TestPulumiPullRequestEnvironment(t *testing.T) {
	directory := pulumiProject(t)
	program := filepath.Join(directory, "infra", "app")

	out := invokePulumi(t, directory, false, nil,
		"deploy", "--env", "pr-12", "--image-tag", "abc123", "--yes", "app")
	want := []string{
		"pulumi stack select --stack pr-12 --create --secrets-provider " + pulumiKey +
			" --non-interactive",
		"pulumi up --stack pr-12 --policy-pack " + pulumiPack +
			" --config-file Pulumi.dev.yaml --yes --non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Fatalf("deploy: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}

	for _, command := range out.runner.Calls {
		if command.Environment[0] != "PULUMI_BACKEND_URL=gs://acme-dev-pulumi-state" {
			t.Errorf("backend of %v: %q", command.Arguments[:3], command.Environment)
		}
	}

	// The stack is created with a copy of the settings file of dev, which
	// is there only while the command runs.
	files := out.runner.Calls[0].Files

	if len(files) != 1 || files[0].Path != filepath.Join(program, "Pulumi.pr-12.yaml") ||
		!strings.Contains(string(files[0].Data), pulumiKey) || !files[0].Exclusive {
		t.Errorf("files of the create command: %+v", files)
	}

	if _, err := os.Stat(filepath.Join(program, "Pulumi.pr-12.yaml")); err == nil {
		t.Error("the settings file of the new stack was left behind")
	}

	// A destroy removes the stack that Taito created, and keeps settings
	// files. It runs no program, so it has no tag and no policy pack.
	out = invokePulumi(
		t,
		directory,
		false,
		nil,
		"environment",
		"destroy",
		"--env",
		"pr-12",
		"--yes",
	)
	want = []string{
		want[0],
		"pulumi destroy --stack pr-12 --config-file Pulumi.dev.yaml --yes --non-interactive",
		"pulumi stack rm --stack pr-12 --yes --preserve-config --non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf("destroy: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}

	// The stack of dev is neither created nor removed.
	out = invokePulumi(
		t,
		directory,
		false,
		nil,
		"pulumi",
		"stack",
		"destroy",
		"--env",
		"dev",
		"--yes",
		"app",
	)
	want = []string{"pulumi destroy --stack dev --yes --non-interactive"}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf("destroy dev: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}
}

// The commands of one program take options of Pulumi for one run, except
// those that Taito sets itself.
func TestPulumiStackCommands(t *testing.T) {
	directory := pulumiProject(t)

	out := invokePulumi(
		t,
		directory,
		false,
		nil,
		"pulumi",
		"stack",
		"up",
		"--env",
		"dev",
		"--yes",
		"base",
		"--",
		"--exclude",
		"**LoadBalancer**",
	)
	want := []string{
		"pulumi up --stack dev --policy-pack " + pulumiPack +
			" --yes --exclude '**LoadBalancer**' --non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf("up: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}

	for _, option := range []string{
		"--stack=prod", "-s", "--policy-pack", "--show-secrets", "--config-file", "--yes", "-y",
		"--cwd", "--remove", "-yf", "-c", "--config=x=1", "--config-path", "-dc",
	} {
		out := invokePulumi(t, directory, false, nil,
			"pulumi", "stack", "up", "--env", "dev", "--yes", "base", "--", option)

		if out.err == nil || len(out.runner.Calls) != 0 ||
			!strings.Contains(out.err.Error(), "managed by Taito") {
			t.Errorf("%s: %v", option, out.err)
		}
	}

	out = invokePulumi(t, directory, false, nil, "pulumi", "stack", "output", "--env", "dev", "app")
	want = []string{"pulumi stack output --stack dev --non-interactive"}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) {
		t.Errorf("output: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}

	out = invokePulumi(
		t,
		directory,
		false,
		nil,
		"pulumi",
		"stack",
		"up",
		"--env",
		"dev",
		"app",
		"base",
	)

	if out.err == nil || !strings.Contains(out.err.Error(), "takes one program") {
		t.Errorf("two programs: %v", out.err)
	}
}

// The JSON form of the outputs leaves out the secret ones.
func TestEnvironmentOutputOfPulumiAsJSON(t *testing.T) {
	directory := pulumiProject(t)

	out := invokePulumi(t, directory, false, func(runner *processtest.Runner) {
		runner.On("pulumi", "stack", "output").
			Returns(`{"url": "https://acme.example", "password": "[secret]", "count": 2}`)
	}, "environment", "output", "--env", "dev", "--output", "json")
	want := []string{"pulumi stack output --stack dev --non-interactive --json"}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) ||
		!strings.Contains(out.stdout, `"pulumi":"app"`) ||
		!strings.Contains(out.stdout, "https://acme.example") ||
		strings.Contains(out.stdout, "password") {
		t.Errorf(
			"error: %v\n%s\n%s",
			out.err,
			strings.Join(calls(directory, out.runner), "\n"),
			out.stdout,
		)
	}
}

func TestPulumiSettingsAreValidated(t *testing.T) {
	for setting, problem := range map[string]string{
		"policyPacks: []":                  "empty policyPacks",
		"upOptions: [--skip-preview]":      "managed by Taito",
		"previewOptions: [--show-secrets]": "managed by Taito",
		"destroyOptions: [--remove]":       "managed by Taito",
		"policyPacks: [../outside]":        "invalid policy pack",
		"backend: acme-dev-pulumi-state":   "backend that is a URL",
		"stack: dev/app":                   "invalid stack name",
		"configFile: ../Pulumi.dev.yaml":   "configFile relative to the directory",
	} {
		config := "version: 1\nname: acme\ndeployments:\n  pulumi:\n    app:\n      directory: infra/app\n      " +
			setting + "\n"
		out := invoke(t, config, "config", "validate")

		if out.err == nil || !strings.Contains(out.err.Error(), problem) {
			t.Errorf("%s: %v", setting, out.err)
		}
	}

	out := invoke(
		t,
		"version: 1\nname: acme\ndeployments:\n  workflows:\n    app:\n      - pulumi: app\n",
		"config",
		"validate",
	)

	if out.err == nil || !strings.Contains(out.err.Error(), "unknown Pulumi program") {
		t.Errorf("unknown program: %v", out.err)
	}
}

// environment list finds the environments of a pattern by the stacks of
// a program, and destroy --state removes a stack without resources.
func TestPulumiStacksOfPullRequests(t *testing.T) {
	directory := pulumiProject(t)
	stacks := `[
  {
    "name": "dev",
    "current": true,
    "resourceCount": 12
  },
  {
    "name": "pr-12",
    "current": false,
    "resourceCount": 7
  },
  {
    "name": "pr-31",
    "current": false,
    "resourceCount": 0
  }
]`
	listed := func(runner *processtest.Runner) {
		runner.On("pulumi", "stack", "ls").Returns(stacks)
	}

	out := invokePulumi(t, directory, false, listed, "environment", "list", "--output", "json")
	// Only app has a stack for a pull request: base, whose state the
	// pipeline may not read, is not asked.
	want := []string{"pulumi stack ls --output json --non-interactive"}

	if out.runner.Calls[0].Directory != filepath.Join(directory, "infra", "app") {
		t.Errorf("listed in %s", out.runner.Calls[0].Directory)
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) ||
		!strings.Contains(
			out.stdout,
			`"name":"pr-12","pattern":"pr-*","sources":["Pulumi stack of app"]`,
		) ||
		!strings.Contains(out.stdout, `"name":"pr-31"`) ||
		strings.Count(out.stdout, `"name":"dev"`) != 1 {
		t.Fatalf(
			"list: %v\n%s\n%s",
			out.err,
			strings.Join(calls(directory, out.runner), "\n"),
			out.stdout,
		)
	}

	// The backend is that of dev, which the pattern extends.
	if env := out.runner.Calls[0].Environment; len(env) != 1 ||
		env[0] != "PULUMI_BACKEND_URL=gs://acme-dev-pulumi-state" {
		t.Errorf("environment of the listing: %q", env)
	}

	// prod has no createStack: its empty stack goes with --state only.
	prod := strings.Replace(stacks, `"pr-31"`, `"prod"`, 1)

	out = invokePulumi(t, directory, false, func(runner *processtest.Runner) {
		runner.On("pulumi", "stack", "ls").Returns(prod)
	}, "environment", "destroy", "--env", "prod", "--state", "--yes")
	want = []string{
		"pulumi destroy --stack prod --yes --non-interactive",
		"pulumi stack ls --output json --non-interactive",
		"pulumi stack rm --stack prod --yes --preserve-config --non-interactive",
	}

	if out.err != nil || !slices.Equal(calls(directory, out.runner), want) ||
		!strings.Contains(out.stderr, "removed the Pulumi stack prod of app") {
		t.Errorf("destroy --state: %v\n%s\n%s", out.err,
			strings.Join(calls(directory, out.runner), "\n"), out.stderr)
	}

	// A stack that still has resources stays, with a note.
	kept := strings.Replace(stacks, `"pr-12"`, `"prod"`, 1)

	out = invokePulumi(t, directory, false, func(runner *processtest.Runner) {
		runner.On("pulumi", "stack", "ls").Returns(kept)
	}, "environment", "destroy", "--env", "prod", "--state", "--yes")

	if out.err != nil || len(out.runner.Calls) != 2 ||
		!strings.Contains(out.stderr, "kept the Pulumi stack prod of app") {
		t.Errorf("kept: %v\n%s\n%s", out.err,
			strings.Join(calls(directory, out.runner), "\n"), out.stderr)
	}
}

// A settings file without its encryption key is not copied for a new
// stack: Pulumi would write a key to the copy and to the file.
func TestPulumiCreateNeedsTheKeyOfTheSettingsFile(t *testing.T) {
	directory := pulumiProject(t)

	writeFile(
		t,
		filepath.Join(directory, "infra/app/Pulumi.dev.yaml"),
		"secretsprovider: "+pulumiKey+"\n",
	)

	out := invokePulumi(t, directory, false, nil,
		"deploy", "--env", "pr-12", "--image-tag", "abc123", "--yes", "app")

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.err.Error(), "has no encryptedkey") ||
		!strings.Contains(out.err.Error(), "pulumi stack init") {
		t.Errorf("error: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}
}

// A dry run of a pull request tells that a preview creates no stack.
func TestPulumiPreviewTellsThatItCreatesNoStack(t *testing.T) {
	directory := pulumiProject(t)

	out := invokePulumi(t, directory, false, nil,
		"deploy", "--env", "pr-12", "--image-tag", "abc123", "--dry-run", "app")

	if out.err != nil || len(out.runner.Calls) != 1 ||
		!strings.Contains(out.stderr, "A preview creates no stack") ||
		!strings.Contains(out.stderr, "pr-12") {
		t.Errorf("dry run: %v\n%s\n%s", out.err,
			strings.Join(calls(directory, out.runner), "\n"), out.stderr)
	}

	out = invokePulumi(t, directory, false, nil,
		"deploy", "--env", "dev", "--image-tag", "abc123", "--dry-run", "app")

	if out.err != nil || strings.Contains(out.stderr, "creates no stack") {
		t.Errorf("dev: %v\n%s", out.err, out.stderr)
	}
}

// Short options with a value are not taken for the ones that Taito sets.
func TestPulumiShortOptionsWithValues(t *testing.T) {
	for option, refused := range map[string]bool{
		"-mfix": false, "-tsomething": false, "-p4": false, "-dm": false, "--message=yes": false,
		"-xurn:pulumi:dev::acme::s": false,
		"-dy":                       true, "-rf": true, "-c": true, "-cx=1": true, "--config": true,
	} {
		if err := project.PulumiOption(option); (err != nil) != refused {
			t.Errorf("%s: %v", option, err)
		}
	}
}

// A policyPacks without the default pack gets a warning.
func TestPulumiWarnsOfAMissingDefaultPack(t *testing.T) {
	directory := pulumiProject(t)
	path := filepath.Join(directory, "taito.yaml")
	data, err := os.ReadFile(path)

	if err != nil {
		t.Fatal(err)
	}

	if out := invokePulumi(t, directory, false, nil, "config", "validate"); out.err != nil ||
		strings.Contains(out.stdout+out.stderr, "policyPacks") {
		t.Errorf("default: %v\n%s%s", out.err, out.stdout, out.stderr)
	}

	changed := strings.Replace(
		string(data), "base: {directory: infra/base}",
		"base: {directory: infra/base, policyPacks: [./infra/own]}", 1,
	)

	if changed == string(data) {
		t.Fatal("the fixture has no base program to change")
	}

	writeFile(t, path, changed)

	out := invokePulumi(t, directory, false, nil, "config", "validate")

	if out.err != nil ||
		!strings.Contains(
			out.stdout+out.stderr,
			"base.policyPacks does not have @taito/infra-policies",
		) {
		t.Errorf("own pack: %v\n%s%s", out.err, out.stdout, out.stderr)
	}
}

// A destroy of a part of a stack leaves resources, so the stack stays,
// and one that only previews creates no stack either.
func TestPulumiPartialDestroyKeepsTheStack(t *testing.T) {
	directory := pulumiProject(t)
	destroy := "pulumi destroy --stack pr-12 --config-file Pulumi.dev.yaml --yes "

	for option, want := range map[string][]string{
		"--target=urn:a": {
			"pulumi stack select --stack pr-12 --create --secrets-provider " + pulumiKey +
				" --non-interactive",
			destroy + "--target=urn:a --non-interactive",
		},
		"-xurn:a":        {"", destroy + "-xurn:a --non-interactive"},
		"--preview-only": {destroy + "--preview-only --non-interactive"},
	} {
		out := invokePulumi(t, directory, false, nil,
			"pulumi", "stack", "destroy", "--env", "pr-12", "--yes", "app", "--", option)
		got := calls(directory, out.runner)

		if want[0] == "" {
			got, want = got[1:], want[1:]
		}

		if out.err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v\n%s", option, out.err, strings.Join(got, "\n"))
		}
	}
}

// A word that is no option would be the template of pulumi up, which
// then deploys another program: only the value of an option passes.
func TestPulumiTakesNoWordThatIsNoValue(t *testing.T) {
	for _, test := range []struct {
		action  string
		options []string
		refused bool
	}{
		{"up", []string{"--exclude", "a"}, false},
		{"up", []string{"-m", "fix", "--diff"}, false},
		{"up", []string{"-dm", "fix"}, false},
		{"preview", []string{"--exclude=a", "--target", "b"}, false},
		{"output", []string{"url"}, false},
		{"up", []string{"--exclude", "a", "b"}, true},
		{"up", []string{"https://example.com/template"}, true},
		{"up", []string{"--diff", "template"}, true},
		{"up", []string{"-mfix", "template"}, true},
		{"up", []string{"--exclude=a", "b"}, true},
		{"destroy", []string{"--"}, true},
		{"up", []string{"--exclude", "a", "--yes"}, true},
	} {
		if err := project.PulumiOptions(test.action, test.options); (err != nil) != test.refused {
			t.Errorf("%s %q: %v", test.action, test.options, err)
		}
	}

	directory := pulumiProject(t)
	out := invokePulumi(t, directory, false, nil,
		"pulumi", "stack", "up", "--env", "dev", "--yes", "base", "--", "--exclude", "a", "b")

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.err.Error(), "--option=value") {
		t.Errorf("error: %v", out.err)
	}
}

// replaceInFixture writes the taito.yaml of the project with old replaced.
func replaceInFixture(t *testing.T, directory, old, replacement string) {
	t.Helper()

	if !strings.Contains(pulumiFixture, old) {
		t.Fatalf("the fixture has no %q", old)
	}

	writeFile(
		t,
		filepath.Join(directory, "taito.yaml"),
		strings.Replace(pulumiFixture, old, replacement, 1),
	)
}

// A stack is created only with a settings file that has its key, and
// with the secrets provider of that file: a key that Pulumi makes is in
// a file that the next checkout does not have.
func TestPulumiCreateNeedsASettingsFile(t *testing.T) {
	const setting = "app: {configFile: Pulumi.dev.yaml, createStack: true}"

	for replacement, message := range map[string]string{
		"app: {createStack: true, secretsProvider: passphrase}": "Pulumi.pr-12.yaml is not there",
		"app: {configFile: Pulumi.dev.yaml, createStack: true, secretsProvider: passphrase}": "" +
			"is not the secretsprovider",
	} {
		directory := pulumiProject(t)

		replaceInFixture(t, directory, setting, replacement)

		out := invokePulumi(t, directory, false, nil,
			"deploy", "--env", "pr-12", "--image-tag", "abc123", "--yes", "app")

		if out.err == nil || len(out.runner.Calls) != 0 ||
			!strings.Contains(out.err.Error(), message) {
			t.Errorf("%s: %v", replacement, out.err)
		}
	}

	// A stack with a settings file of its own is created without a copy.
	directory := pulumiProject(t)

	replaceInFixture(t, directory, setting, "app: {createStack: true}")
	writeFile(
		t,
		filepath.Join(directory, "infra/app/Pulumi.pr-12.yaml"),
		"secretsprovider: "+pulumiKey+"\nencryptedkey: abc\n",
	)

	out := invokePulumi(t, directory, false, nil,
		"deploy", "--env", "pr-12", "--image-tag", "abc123", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 2 || len(out.runner.Calls[0].Files) != 0 {
		t.Errorf("own file: %v\n%s", out.err, strings.Join(calls(directory, out.runner), "\n"))
	}
}

// The copy of the settings file is where Pulumi looks for the file of
// the stack, which a program can move with stackConfigDir.
func TestPulumiCreateFollowsStackConfigDir(t *testing.T) {
	directory := pulumiProject(t)
	program := filepath.Join(directory, "infra", "app")

	writeFile(
		t,
		filepath.Join(program, "Pulumi.yaml"),
		"name: acme-app\nruntime: nodejs\nstackConfigDir: config\n",
	)
	writeFile(
		t,
		filepath.Join(program, "config", "Pulumi.dev.yaml"),
		"secretsprovider: "+pulumiKey+"\nencryptedkey: abc\n",
	)
	replaceInFixture(
		t,
		directory,
		"configFile: Pulumi.dev.yaml",
		"configFile: config/Pulumi.dev.yaml",
	)

	out := invokePulumi(t, directory, false, nil,
		"deploy", "--env", "pr-12", "--image-tag", "abc123", "--yes", "app")

	if out.err != nil || len(out.runner.Calls) != 2 || len(out.runner.Calls[0].Files) != 1 ||
		out.runner.Calls[0].Files[0].Path != filepath.Join(
			program,
			"config",
			"Pulumi.pr-12.yaml",
		) ||
		!out.runner.Calls[0].Files[0].Discard {
		t.Errorf("files: %v\n%+v", out.err, out.runner.Calls)
	}
}

// An AI agent does not answer Pulumi in a terminal either: the run needs
// --yes, and its plan says so.
func TestPulumiAsksNoAgent(t *testing.T) {
	t.Setenv("TAITO_AGENT", "1")

	directory := pulumiProject(t)
	out := invokePulumi(t, directory, true, nil, "pulumi", "stack", "up", "--env", "dev", "base")

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.err.Error(), "pass --yes") {
		t.Errorf("run: %v", out.err)
	}

	out = invokePulumi(t, directory, true, nil,
		"pulumi", "stack", "up", "--env", "dev", "--plan", "base")

	if out.err != nil || !strings.Contains(out.stderr, "An AI agent does not answer") {
		t.Errorf("plan: %v\n%s", out.err, out.stderr)
	}
}

// A program whose stacks cannot be listed is told, and a listing does
// not need the settings file of the program.
func TestPulumiListTellsOfAProgramItCannotRead(t *testing.T) {
	directory := pulumiProject(t)

	if err := os.Remove(filepath.Join(directory, "infra/app/Pulumi.dev.yaml")); err != nil {
		t.Fatal(err)
	}

	out := invokePulumi(t, directory, false, func(runner *processtest.Runner) {
		runner.On("pulumi", "stack", "ls").Returns("[]")
	}, "environment", "list")

	if out.err != nil || len(out.runner.Calls) != 1 {
		t.Errorf("without the settings file: %v\n%s", out.err, out.stdout+out.stderr)
	}

	if err := os.Remove(filepath.Join(directory, "infra/app/Pulumi.yaml")); err != nil {
		t.Fatal(err)
	}

	out = invokePulumi(t, directory, false, nil, "environment", "list")

	if out.err == nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout+out.stderr+out.err.Error(), "no Pulumi.yaml") {
		t.Errorf("without the program: %v\n%s", out.err, out.stdout+out.stderr)
	}
}

// A stack whose resources Pulumi does not count is kept, and not said to
// hold resources.
func TestPulumiKeepsAStackItCannotCount(t *testing.T) {
	directory := pulumiProject(t)
	out := invokePulumi(t, directory, false, func(runner *processtest.Runner) {
		runner.On("pulumi", "stack", "ls").Returns(`[{"name": "prod", "current": false}]`)
	}, "environment", "destroy", "--env", "prod", "--state", "--yes")

	if out.err != nil || len(out.runner.Calls) != 2 ||
		!strings.Contains(out.stderr, "does not count") {
		t.Errorf(
			"%v\n%s\n%s",
			out.err,
			strings.Join(calls(directory, out.runner), "\n"),
			out.stderr,
		)
	}
}

// A backend with a password would be printed with every command.
func TestPulumiBackendHoldsNoPassword(t *testing.T) {
	directory := pulumiProject(t)

	replaceInFixture(
		t, directory,
		`base: {backend: "gs://acme-dev-pulumi-state"}`,
		`base: {backend: "postgres://acme:hidden@db.example.com/state"}`,
	)

	out := invokePulumi(t, directory, false, nil, "config", "validate")

	if out.err == nil || !strings.Contains(out.err.Error(), "password") ||
		strings.Contains(out.err.Error()+out.stdout+out.stderr, "hidden") {
		t.Errorf("validate: %v\n%s", out.err, out.stdout+out.stderr)
	}
}
