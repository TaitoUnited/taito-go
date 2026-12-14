package bridge

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNativeHandlersAreFoundOnlyInTheBuiltInPluginDirectory(t *testing.T) {
	builtin, extension := filepath.Join(t.TempDir(), "plugins"), t.TempDir()

	if err := os.MkdirAll(filepath.Join(extension, "basic"), 0o755); err != nil {
		t.Fatal(err)
	}

	plan, err := discoverChain("version", "local", []string{"basic"}, []string{builtin}, nil)

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(plan.command, []string{"go:/basic/version"}) ||
		plan.entries[len(plan.before)].Step == nil {
		t.Fatalf("command handlers = %q", plan.command)
	}

	// An extension can still replace the built-in plugin.
	plan, err = discoverChain(
		"version",
		"local",
		[]string{"basic"},
		[]string{extension, builtin},
		nil,
	)

	if err != nil {
		t.Fatal(err)
	}

	if len(plan.command) != 0 || len(plan.before) != 0 {
		t.Fatalf("extension plan = %+v", plan)
	}
}

func TestLinkHelpListsOpenAndLinkCommands(t *testing.T) {
	values := map[string]string{
		"link_global_urls": "",
		"link_urls":        "* docs=https://example.invalid/docs Project docs\n* app-admin#admin=https://example.invalid Admin GUI",
	}
	want := "PROJECT: LINKS\n\n" +
		"  open docs\n    Project docs\n\n  open app admin\n    Admin GUI\n\n" +
		"  link docs\n    Project docs\n\n  link app admin\n    Admin GUI\n\n"

	if got := linkHelp(env(values)); got != want {
		t.Fatalf("linkHelp = %q", got)
	}
}

func TestHelpFiltersExamplesAndCommands(t *testing.T) {
	cli := t.TempDir()
	help := "TAITO CLI\n\nQUICK EXAMPLES\n\n  DB\n    db connect   # Connect\n    start        # Start\n\nOPTIONS\n\n" +
		"PROJECT: DATABASE OPERATIONS\n\n  db connect\n    Access database\n    ---\n\n  start\n    Start it\n\n"

	if err := os.WriteFile(filepath.Join(cli, "help.txt"), []byte(help), 0o600); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{
		"taito_cli_path":     cli,
		"taito_project_path": t.TempDir(),
		"link_urls":          "* docs=https://x Docs",
	}
	step, _, _ := testStep(t, env)
	got := step.help("db-connect")
	want := "\nQUICK EXAMPLES\n\n  db connect   # Connect\n\nCOMMANDS\n\n  db connect\n    Access database\n\n\n"

	if got != want {
		t.Fatalf("help = %q, want %q", got, want)
	}

	full := step.help("")

	if !strings.Contains(
		full,
		"PROJECT: LINKS\n\n  open docs\n    Docs\n\n  link docs\n    Docs\n\nPROJECT: DATABASE OPERATIONS",
	) ||
		strings.Contains(full, "---") {
		t.Fatalf("full help = %q", full)
	}
}

func TestFinishCommandHandlesUnimplementedCommands(t *testing.T) {
	cli := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(cli, "help.txt"),
		[]byte("QUICK EXAMPLES\n\nOPTIONS\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	base := map[string]string{
		"taito_plugin_path": "/plugins/basic", "taito_env": "local", "taito_target_env": "local",
		"taito_cli_path": cli, "taito_project_path": t.TempDir(),
	}
	with := func(command string) map[string]string {
		env := map[string]string{"taito_command": command, "taito_orig_command": command}

		maps.Copy(env, base)

		return env
	}

	step, output, _ := testStep(t, with("init"))

	if err := step.finishCommand(); err != nil ||
		output.String() != "\nbasic\nNothing to initialize\n" {
		t.Fatalf("init: %v, %q", err, output.String())
	}

	step, output, _ = testStep(t, with("missing-command"))
	err := step.finishCommand()

	var status ExitStatus

	if !errors.As(err, &status) || status != 1 ||
		!strings.Contains(output.String(), "Unknown command: 'missing command'.") {
		t.Fatalf("unknown: %v, %q", err, output.String())
	}

	step, output, _ = testStep(t, with("--plan"))

	if err := step.finishCommand(); !errors.As(err, &status) ||
		!strings.Contains(output.String(), "Unknown option: '--plan'.") ||
		strings.Contains(output.String(), "Unknown command") {
		t.Fatalf("option: %v, %q", err, output.String())
	}

	env := with("status")
	env["taito_commands_only_chain"] = "/plugins/kubectl/status-50"
	step, output, _ = testStep(t, env)

	if err := step.finishCommand(); err != nil || output.Len() != 0 {
		t.Fatalf("implemented: %v, %q", err, output.String())
	}
}

func TestFinishCommandRunsAliasesOnTheHost(t *testing.T) {
	env := map[string]string{
		"taito_plugin_path":          "/plugins/basic",
		"taito_command":              "develop",
		"taito_orig_command":         "develop",
		"taito_env":                  "local",
		"taito_target_env":           "local",
		"taito_options":              "-c",
		"taito_command_root_context": "develop",
	}
	step, _, runner := testStep(t, env)

	if err := step.finishCommand(); err != nil {
		t.Fatal(err)
	}

	if len(runner.Calls) != 1 ||
		!strings.Contains(
			runner.Calls[0].Arguments[4],
			"taito-go -c env-apply:local --clean --start --init",
		) {
		t.Fatalf("ran %v", runner.Lines())
	}
}

func TestBrowserCommand(t *testing.T) {
	for _, test := range []struct {
		env  map[string]string
		url  string
		want string
	}{
		{map[string]string{"taito_host_os": "macos", "taito_default_browser": "chrome"}, "https://x", "open -a 'Google Chrome' 'https://x'"},
		{map[string]string{"taito_host_os": "macos"}, "http://x", "open 'http://x'"},
		{map[string]string{"taito_host_os": "windows"}, "https://x", "start 'chrome' 'https://x'"},
		{map[string]string{"taito_host_os": "linux"}, "ftp://x", ""},
	} {
		got := browserCommand(func(name string) string { return test.env[name] }, test.url)

		if got != test.want {
			t.Errorf("browserCommand(%v, %q) = %q", test.env, test.url, got)
		}
	}

	linux := browserCommand(func(string) string { return "" }, "https://x")

	if !strings.Contains(linux, "xdg-open 'https://x' ||") ||
		!strings.Contains(linux, "if [ -z '' ]; then") {
		t.Fatalf("linux command = %q", linux)
	}
}

func TestVersionEndsTheChain(t *testing.T) {
	checkout := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(checkout, "CHANGELOG.md"),
		[]byte("# Changelog\n\n## 2.3.1 (2026)\n\n- Fix\n\n## 2.3.0\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	step, output, _ := testStep(t, map[string]string{"taito_checkout_path": checkout})

	if err := step.printVersion(); !errors.Is(err, errStopChain) ||
		output.String() != "2.3.1 (2026)\n" {
		t.Fatalf("version: %v, %q", err, output.String())
	}

	// The release notes of the runtime win over those of the checkout,
	// which are the release notes of the Go version.
	runtime := t.TempDir()

	if err := os.WriteFile(
		filepath.Join(runtime, "CHANGELOG.md"),
		[]byte("# 1.x\n\n## 0.321.0\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	step, output, _ = testStep(
		t,
		map[string]string{"taito_checkout_path": checkout, "taito_cli_path": runtime},
	)

	if err := step.printVersion(); !errors.Is(err, errStopChain) || output.String() != "0.321.0\n" {
		t.Fatalf("runtime version: %v, %q", err, output.String())
	}
}

func TestEnvironmentApplyCleansOnlyWithTheOption(t *testing.T) {
	project := t.TempDir()

	if err := os.MkdirAll(filepath.Join(project, "tmp", "nested"), 0o755); err != nil {
		t.Fatal(err)
	}

	env := map[string]string{"taito_project_path": project}
	step, output, _ := testStep(t, env)

	if err := step.cleanEnvironment(); err != nil || !fileExists(filepath.Join(project, "tmp")) ||
		output.String() != "Not cleaning any files\n" {
		t.Fatalf("without --clean: %v, %q", err, output.String())
	}

	step, _, _ = testStep(t, env, "--clean")

	if err := step.cleanEnvironment(); err != nil || fileExists(filepath.Join(project, "tmp")) {
		t.Fatalf("with --clean: %v", err)
	}
}

func TestDeploymentVerifyRevertsFailedTests(t *testing.T) {
	t.Chdir(t.TempDir())

	if err := os.WriteFile("taitoflag_test_failed", []byte("failed\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	step, _, runner := testStep(
		t,
		map[string]string{
			"taito_env":      "dev",
			"taito_mode":     "ci",
			"ci_exec_test":   "true",
			"ci_exec_revert": "true",
			"taito_options":  "-c",
		},
	)
	err := step.verifyDeployment()

	var status ExitStatus

	if !errors.As(err, &status) || status != 1 {
		t.Fatalf("err = %v", err)
	}

	want := []string{"taito -c db revert:dev", "taito -c deployment revert:dev"}

	if !slices.Equal(runner.Lines(), want) {
		t.Fatalf("ran %q, want %q", runner.Lines(), want)
	}
}

func TestOpenLinkShowsAndOpensConfiguredLinks(t *testing.T) {
	links := "* docs=https://example.invalid/docs Docs\n* app[:ENV]#application=https://app.example.invalid App\n* git=git@example.invalid:app Git"
	env := func(command string, quiet bool) map[string]string {
		return map[string]string{
			"taito_command": command, "link_urls": links, "taito_quiet": fmt.Sprint(quiet),
			"taito_plugin_path": "/plugins/links-global", "taito_host_os": "macos",
		}
	}

	step, output, _ := testStep(t, env("link-app", false))

	if err := step.openLink(); !errors.Is(err, errStopChain) ||
		output.String() != "\nlinks-global\nShowing link application\nhttps://app.example.invalid\n" {
		t.Fatalf("link: %v, %q", err, output.String())
	}

	step, output, runner := testStep(t, env("open-docs", true))

	if err := step.openLink(); !errors.Is(err, errStopChain) || output.String() != "\n" ||
		len(
			runner.Calls,
		) != 1 || !slices.Contains(runner.Calls[0].Arguments, "open 'https://example.invalid/docs'") {
		t.Fatalf("open: %v, %q, %v", err, output.String(), runner.Lines())
	}

	step, output, runner = testStep(t, env("open-git", true))

	if err := step.openLink(); !errors.Is(err, errStopChain) || len(runner.Calls) != 0 ||
		!strings.Contains(
			output.String(),
			"Cannot open the link in a browser:\ngit@example.invalid:app",
		) {
		t.Fatalf("open non-web link: %v, %q, %v", err, output.String(), runner.Lines())
	}

	step, output, _ = testStep(t, env("link-missing", false))

	var status ExitStatus

	if err := step.openLink(); !errors.As(err, &status) || status != 1 ||
		!strings.Contains(output.String(), "does not contain such link as 'missing'") {
		t.Fatalf("missing: %v, %q", err, output.String())
	}

	step, _, _ = testStep(t, env("status", false))

	if middleware("links-global", "links.open").Applies(step) {
		t.Fatal("applies to other commands")
	}
}

// middleware returns a built-in middleware step.
func middleware(plugin, name string) goStep {
	step, ok := builtinSteps.Lookup("", "go:/"+plugin+"/"+name)

	if !ok {
		panic("no middleware " + plugin + "/" + name)
	}

	return step
}

func TestFinishCommandQuotesTheHostScript(t *testing.T) {
	t.Chdir(t.TempDir())

	env := map[string]string{
		"taito_plugin_path":          "/plugins/basic",
		"taito_command":              "db-copy-between",
		"taito_orig_command":         "db-copy-between",
		"taito_env":                  "dev",
		"taito_target_env":           "dev",
		"taito_dest_env":             "test",
		"taito_options":              "-c",
		"taito_command_root_context": "it's",
	}
	step, _, runner := testStep(t, env, "my db")

	if err := step.finishCommand(); err != nil {
		t.Fatal(err)
	}

	script := runner.Calls[0].Arguments[4]

	for _, want := range []string{`export taito_command_root_context='it'\''s'`, "taito-go -c db-dump:dev ./tmp/dump-",
		"taito-go -c db-recreate:test 'my db'", "taito-go -c db-import:test ./tmp/dump-", "\n    trap 'rm -f ./tmp/dump-"} {
		if !strings.Contains(script, want) {
			t.Errorf("missing %q in %q", want, script)
		}
	}

	if info, err := os.Stat("tmp"); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("dump directory: %v, %v", info, err)
	}

	step, _, runner = testStep(t, env)

	if err := step.finishCommand(); err != nil {
		t.Fatal(err)
	}

	if script := runner.Calls[0].Arguments[4]; !strings.Contains(
		script,
		"taito-go -c db-recreate:test \n",
	) {
		t.Errorf("passes an empty argument: %q", script)
	}
}

func TestManualSecretSaysWhyItAsksAgain(t *testing.T) {
	step, output, _ := testStep(t, nil)
	step.streams.Stdin = strings.NewReader(
		"password1\npassword2\nshort\nshort\nlongenough\nlongenough\n",
	)

	value, err := step.manualSecret(chainSecret{name: "api.key", method: "manual"}, "API key")

	if err != nil || value != "longenough" ||
		!strings.Contains(output.String(), "Values did not match. Try again.") ||
		!strings.Contains(output.String(), "The value must be at least 8 characters. Try again.") {
		t.Fatalf("%q, %v, output %q", value, err, output.String())
	}
}

func TestPrintConfigurationMasksSecrets(t *testing.T) {
	step, output, _ := testStep(t, nil)
	step.environment = []string{
		"taito_project=acme",
		"secret_value_1=hunter2",
		"default_secret_value_2=hunter3",
		"taito_auth_id_token=jwt",
		"AWS_SECRET_ACCESS_KEY=aws-hunter4",
		"DO_API_KEY=do-hunter5",
		"secret_name_1=db.password",
	}

	if err := step.printConfiguration(); err != nil {
		t.Fatal(err)
	}

	// The values are unlike anything in the environment of the test, which
	// is printed too.
	for _, value := range []string{"hunter2", "hunter3", "jwt", "aws-hunter4", "do-hunter5"} {
		if strings.Contains(output.String(), value) {
			t.Fatalf("printed %q: %s", value, output)
		}
	}

	if !strings.Contains(output.String(), "\ntaito_project=acme\n") ||
		!strings.Contains(output.String(), "\nsecret_value_1='***'\n") {
		t.Fatalf("output %s", output)
	}
}
