package cli

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

func TestContainerModeRunsToolsInTheImage(t *testing.T) {
	config := fixtureConfig + "tools:\n  image: example.com/tools:1\n"

	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsNetworkVariable, "host")

	out := invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err != nil || len(out.runner.Calls) < 2 {
		t.Fatalf("scale: %v", out.err)
	}

	// The image is checked once, before the first tool.
	got := strings.Join(out.runner.Calls[0].Arguments, " ")

	if got != "docker image inspect --format {{.Id}} example.com/tools:1" ||
		strings.Count(out.runner.Text(), "docker image inspect") != 1 {
		t.Errorf("image check: %s", out.runner.Text())
	}

	for _, call := range out.runner.Calls[1:] {
		args := call.Arguments
		image := slices.Index(args, "example.com/tools:1")

		if image < 0 ||
			!slices.Equal(
				args[:6],
				[]string{"docker", "run", "--rm", "--init", "--pull", "never"},
			) ||
			args[image+1] != "--context" ||
			!slices.Equal(args[image-2:image], []string{"--entrypoint", "kubectl"}) ||
			!slices.Contains(args, "host") {
			t.Errorf("not kubectl in the tools image: %q", args)
		}
	}

	// A plan shows the tool commands, and names the image they run in.
	if out := invoke(
		t, config, "kubernetes", "scale", "--env", "local", "web", "3", "--plan",
	); out.err != nil || len(out.runner.Calls) != 0 ||
		!strings.Contains(out.stdout, "Tools image    example.com/tools:1\n") ||
		!strings.Contains(out.stdout, `["kubectl" `) {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	// TAITO_TOOLS_IMAGE overrides tools.image.
	t.Setenv(toolsImageVariable, "local/tools:dev")

	out = invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err != nil ||
		!strings.Contains(out.runner.Text(), "--entrypoint kubectl local/tools:dev ") {
		t.Fatalf("scale with %s: %v\n%s", toolsImageVariable, out.err, out.runner.Text())
	}

	// An image from the variable that docker would read as an option, or
	// as more than one word, is refused before docker runs.
	for _, image := range []string{"--privileged", "local/tools:dev --privileged"} {
		t.Setenv(toolsImageVariable, image)

		out = invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

		if out.err == nil || !strings.Contains(out.err.Error(), "is not an image reference") ||
			len(out.runner.Calls) != 0 {
			t.Errorf("image %q: %v\n%s", image, out.err, out.runner.Text())
		}
	}

	// Without an image a tool cannot run, and a command without tools can.
	t.Setenv(toolsImageVariable, "")

	out = invoke(t, fixtureConfig, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err == nil || !strings.Contains(out.err.Error(), "container mode needs a tools image") {
		t.Errorf("scale without an image: %v", out.err)
	}

	if out := invoke(t, fixtureConfig, "config", "validate"); out.err != nil {
		t.Errorf("config validate without an image: %v", out.err)
	}

	// On the host nothing is wrapped.
	t.Setenv(toolsModeVariable, "host")

	out = invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

	if out.err != nil || out.runner.Calls[0].Arguments[0] != "kubectl" {
		t.Errorf("host mode: %v, %s", out.err, out.runner.Text())
	}

	t.Setenv(toolsModeVariable, "docker")

	if out := invoke(
		t,
		config,
		"version",
	); out.err == nil ||
		!strings.Contains(out.err.Error(), "TAITO_TOOLS must be host or container") {
		t.Errorf("unknown mode: %v", out.err)
	}
}

func TestToolsNetworkIsCheckedOnce(t *testing.T) {
	home := t.TempDir()

	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("DOCKER_HOST", "unix:///test.sock")
	t.Setenv(toolsImageVariable, "tools:1")

	app := &App{Stderr: &strings.Builder{}}

	// The check connects from the container to a port of taito.
	connect := func(command process.Command) string {
		script := command.Arguments[len(command.Arguments)-1]

		if connection, err := net.Dial(
			"tcp",
			"127.0.0.1:"+script[strings.LastIndex(script, "/")+1:],
		); err == nil {
			_ = connection.Close()
		}

		return ""
	}

	reachable := &processtest.Runner{}
	reachable.On("docker", "run", "--rm", "--network", "host").Respond = connect

	for range 2 {
		if network := app.toolsNetwork(reachable); network != process.HostNetwork {
			t.Fatalf("network = %q", network)
		}
	}

	// The check never pulls the image.
	if len(reachable.Calls) != 1 ||
		!strings.Contains(reachable.Text(), "--pull=never --entrypoint bash tools:1 -c ") {
		t.Errorf("checks: %s", reachable.Text())
	}

	// Another Docker endpoint is checked again. A container that does not
	// reach the host gets the default network, with a note.
	t.Setenv("DOCKER_HOST", "unix:///other.sock")

	var note strings.Builder

	app.Stderr = &note
	unreachable := &processtest.Runner{}
	unreachable.On("docker", "run").Fails(1, "")

	for range 2 {
		if network := app.toolsNetwork(unreachable); network != bridgeNetwork {
			t.Fatalf("network = %q", network)
		}
	}

	if len(unreachable.Calls) != 1 || strings.Count(note.String(), "With Docker Desktop") != 1 {
		t.Errorf("checks: %s\nnote: %s", unreachable.Text(), note.String())
	}

	// The answer for the first endpoint is still remembered.
	t.Setenv("DOCKER_HOST", "unix:///test.sock")

	if network := app.toolsNetwork(
		reachable,
	); network != process.HostNetwork ||
		len(reachable.Calls) != 1 {
		t.Errorf("network = %q, checks: %s", network, reachable.Text())
	}

	// Without the image there is no answer to remember.
	t.Setenv("DOCKER_HOST", "unix:///third.sock")

	missing := &processtest.Runner{}
	missing.On("docker", "run").Fails(125, "Unable to find image")

	for range 2 {
		if network := app.toolsNetwork(missing); network != bridgeNetwork {
			t.Fatalf("network = %q", network)
		}
	}

	if len(missing.Calls) != 2 {
		t.Errorf("checks: %s", missing.Text())
	}

	// An explicit network needs no check.
	t.Setenv(toolsNetworkVariable, "project_default")

	if network := app.toolsNetwork(
		missing,
	); network != "project_default" ||
		len(missing.Calls) != 2 {
		t.Errorf("network = %q, checks: %s", network, missing.Text())
	}
}

// Nobody chose a mode: a project with a tools image runs its tools in it,
// and the user settings choose otherwise.
func TestToolsModeDefaultsToTheImage(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAITO_HOME", home)
	t.Setenv(toolsNetworkVariable, "host")

	settings := func(content string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Join(home, ".taito"), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(
			filepath.Join(home, ".taito", "settings.yaml"),
			[]byte(content),
			0o600,
		); err != nil {
			t.Fatal(err)
		}
	}

	first := func(config string) string {
		t.Helper()

		out := invoke(t, config, "kubernetes", "scale", "--env", "local", "web", "3")

		if out.err != nil || len(out.runner.Calls) == 0 {
			t.Fatalf("scale: %v", out.err)
		}

		// The check of the image comes before the first tool.
		calls := slices.DeleteFunc(
			out.runner.Lines(),
			func(line string) bool { return strings.HasPrefix(line, "docker image inspect ") },
		)

		return calls[0]
	}

	withImage := fixtureConfig + "tools:\n  image: example.com/tools:1\n"

	if got := first(
		withImage,
	); !strings.Contains(
		got,
		"--entrypoint kubectl example.com/tools:1 ",
	) {
		t.Errorf("a project with an image: %s", got)
	}

	if got := first(fixtureConfig); !strings.HasPrefix(got, "kubectl ") {
		t.Errorf("a project without an image: %s", got)
	}

	// Without Docker the tools of PATH are all there is.
	found := lookPath
	lookPath = func(string) (string, error) { return "", os.ErrNotExist }

	out := invoke(t, withImage, "kubernetes", "scale", "--env", "local", "web", "3")

	lookPath = found

	if out.err != nil || out.runner.Calls[0].Arguments[0] != "kubectl" ||
		!strings.Contains(out.stderr, "Docker is not installed") {
		t.Errorf("without Docker: %v, %s\n%s", out.err, out.runner.Text(), out.stderr)
	}

	out = invoke(t, fixtureConfig, "doctor")

	if !strings.Contains(out.stdout, "host (no tools image is set)") {
		t.Errorf("doctor does not tell why the tools run on the host:\n%s", out.stdout)
	}

	// The image of the user settings serves projects without one.
	t.Setenv(toolsNetworkVariable, "")
	settings("tools:\n  image: example.com/mine:2\n  network: mine\n")

	got := first(fixtureConfig)

	if !strings.Contains(got, "--network mine ") ||
		!strings.Contains(got, "--entrypoint kubectl example.com/mine:2 ") {
		t.Errorf("the image of the user settings: %s", got)
	}

	if got := first(
		withImage,
	); !strings.Contains(
		got,
		"--entrypoint kubectl example.com/tools:1 ",
	) {
		t.Errorf("the image of the project comes first: %s", got)
	}

	t.Setenv(toolsNetworkVariable, "host")

	// The mode of the user settings, which TAITO_TOOLS overrides.
	settings("tools:\n  mode: host\n")

	if got := first(withImage); !strings.HasPrefix(got, "kubectl ") {
		t.Errorf("host mode in the user settings: %s", got)
	}

	t.Setenv(toolsModeVariable, "container")

	if got := first(withImage); !strings.HasPrefix(got, "docker run ") {
		t.Errorf("%s over the user settings: %s", toolsModeVariable, got)
	}

	t.Setenv(toolsModeVariable, "")

	for content, message := range map[string]string{
		"tools:\n  mode: docker\n": "tools.mode must be host or container",
		"tools:\n  mod: host\n":    "field mod not found",
	} {
		settings(content)

		out := invoke(t, fixtureConfig, "version")

		if out.err == nil || !strings.Contains(out.err.Error(), message) {
			t.Errorf("settings %q: %v", content, out.err)
		}
	}
}

// A tools image that Docker does not have is pulled, as a step of its own,
// before the first tool; one that cannot be pulled stops the command.
func TestContainerModePullsAMissingImage(t *testing.T) {
	config := fixtureConfig + "tools:\n  image: example.com/tools:1\n"

	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsNetworkVariable, "host")

	scale := func(runner *processtest.Runner) result {
		t.Helper()

		directory := t.TempDir()
		writeFile(t, filepath.Join(directory, "taito.yaml"), config)

		var stdout, stderr strings.Builder

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &stderr,
			Runner: runner,
			Dir:    directory,
		}
		err := run(t.Context(), app, []string{"kubernetes", "scale", "--env", "local", "web", "3"})

		return result{stdout.String(), stderr.String(), err, runner}
	}

	missing := &processtest.Runner{}
	missing.On("docker", "image", "inspect").
		Fails(1, "Error response from daemon: No such image: example.com/tools:1")
	missing.On("docker", "pull").Returns("1: Pulling from tools\n")

	out := scale(missing)
	lines := out.runner.Lines()

	if out.err != nil || len(lines) < 3 || lines[1] != "docker pull example.com/tools:1" ||
		!strings.HasPrefix(lines[2], "docker run ") ||
		strings.Count(out.runner.Text(), "docker pull") != 1 {
		t.Fatalf("pull: %v\n%s", out.err, out.runner.Text())
	}

	if !strings.Contains(
		out.stderr,
		"taito-go: Pulling the tools image example.com/tools:1, which is not on this computer.\n1: Pulling from tools\n",
	) {
		t.Errorf("stderr: %q", out.stderr)
	}

	// A failed pull names the image and the way out, and no tool runs.
	unknown := &processtest.Runner{}
	unknown.On("docker", "image", "inspect").Fails(1, "Error: No such image: example.com/tools:1")
	unknown.On("docker", "pull").
		Fails(1, "Error response from daemon: pull access denied for example.com/tools\n")

	out = scale(unknown)
	want := `tools image "example.com/tools:1" is not available: Error response from daemon: pull access denied for example.com/tools; ` +
		"set TAITO_TOOLS_IMAGE or tools.image to another image, or TAITO_TOOLS=host to use the tools on PATH"

	if out.err == nil || out.err.Error() != want || len(out.runner.Calls) != 2 {
		t.Errorf("failed pull: %v\n%s", out.err, out.runner.Text())
	}

	// Another failure of the check is not taken for a missing image.
	down := &processtest.Runner{}
	down.On("docker", "image", "inspect").Fails(1, "Cannot connect to the Docker daemon")

	if out := scale(
		down,
	); out.err == nil || !strings.Contains(out.err.Error(), `check the tools image "example.com/tools:1"`) ||
		len(out.runner.Calls) != 1 {
		t.Errorf("Docker not running: %v\n%s", out.err, out.runner.Text())
	}

	// A plan neither checks nor pulls the image.
	if out := scale(&processtest.Runner{}); out.err != nil {
		t.Fatal(out.err)
	}

	if out := invoke(
		t, config, "kubernetes", "scale", "--env", "local", "web", "3", "--plan",
	); out.err != nil || len(out.runner.Calls) != 0 {
		t.Errorf("plan: %v, %s", out.err, out.runner.Text())
	}
}

// In container mode doctor checks that Docker has the image, without
// pulling it, and which of the tools the image has.
func TestDoctorChecksTheToolsImage(t *testing.T) {
	config := "version: 1\ntools:\n  image: example.com/tools:1\ndatabases:\n  db:\n    dialect: postgres\n    host: 127.0.0.1\n    name: app\n"

	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsNetworkVariable, "host")

	doctor := func(runner *processtest.Runner, args ...string) (doctorReport, string, error) {
		t.Helper()

		directory := t.TempDir()
		writeFile(t, filepath.Join(directory, "taito.yaml"), config)

		var stdout strings.Builder

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &strings.Builder{},
			Runner: runner,
			Dir:    directory,
		}
		err := run(t.Context(), app, append([]string{"doctor"}, args...))

		var report doctorReport

		if slices.Contains(args, "json") {
			if err := json.Unmarshal([]byte(stdout.String()), &report); err != nil {
				t.Fatal(err)
			}
		}

		return report, stdout.String(), err
	}

	tools := func(report doctorReport) map[string]toolCheck {
		found := map[string]toolCheck{}

		for _, tool := range report.Tools {
			found[tool.Name] = tool
		}

		return found
	}

	// The image is there, with psql and pg_dump in it, and no pg_restore.
	present := &processtest.Runner{}
	present.On("docker", "run", "--rm", "--pull", "never", "--entrypoint", "sh", "example.com/tools:1").
		Returns("pg_dump\npsql\n")

	report, _, err := doctor(present, "--output", "json")
	found := tools(report)

	if err != nil || report.ToolsError != "" || report.ToolsImage != "example.com/tools:1" ||
		report.ToolsNetwork != "host" {
		t.Fatalf("doctor: %v, %+v", err, report)
	}

	for name, path := range map[string]string{"psql": toolsImagePath, "pg_dump": toolsImagePath, "pg_restore": ""} {
		if tool := found[name]; tool.Path != path || tool.Image != "example.com/tools:1" ||
			tool.Install != "" {
			t.Errorf("%s: %+v", name, tool)
		}
	}

	want := []string{
		"docker image inspect --format '{{.Id}}' example.com/tools:1",
		`docker run --rm --pull never --entrypoint sh example.com/tools:1 -c 'for tool; do command -v "$tool" > /dev/null && echo "$tool"; done; true' sh pg_dump pg_restore psql`,
	}

	if got := present.Lines(); !slices.Equal(got, want) {
		t.Errorf("commands:\n%s", strings.Join(got, "\n"))
	}

	if _, text, _ := doctor(
		present,
	); !regexp.MustCompile(`pg_restore +not in the tools image\n`).
		MatchString(text) ||
		!regexp.MustCompile(`psql +in the tools image\n`).MatchString(text) {
		t.Errorf("text:\n%s", text)
	}

	// Without the image nothing is pulled, and doctor tells what to do.
	missing := &processtest.Runner{}
	missing.On("docker", "image", "inspect").
		Fails(1, "Error response from daemon: No such image: example.com/tools:1")

	report, _, err = doctor(missing, "--strict", "--output", "json")

	if err == nil ||
		!strings.Contains(
			report.ToolsError,
			`tools image "example.com/tools:1" is not on this computer`,
		) ||
		!strings.Contains(report.ToolsError, `run "docker pull example.com/tools:1" now`) ||
		strings.Contains(missing.Text(), "docker pull") ||
		strings.Contains(missing.Text(), "docker run") {
		t.Errorf("missing image: %v, %+v\n%s", err, report, missing.Text())
	}

	if tool := tools(report)["psql"]; tool.Path != "" ||
		tool.Problem != "the tools image is not on this computer" {
		t.Errorf("psql without the image: %+v", tool)
	}

	if _, text, _ := doctor(
		missing,
	); !regexp.MustCompile(`psql +in the tools image, not checked: the tools image is not on this computer\n`).
		MatchString(text) ||
		!regexp.MustCompile(`Tools +container: tools image "example.com/tools:1" is not on this computer`).
			MatchString(text) {
		t.Errorf("text:\n%s", text)
	}
}

// TestToolsImageVariant replaces {variant} in the tools image with the
// variant that the clouds of the project need, or with tools.variant, and
// uses an image without {variant} as it is.
func TestToolsImageVariant(t *testing.T) {
	const project = "version: 1\nkubernetes:\n  context: kind-dev\n  namespace: ns\n  targets:\n" +
		"    web: {selector: app=web, controller: deployment/web}\n" +
		"environments:\n  prod:\n    kubernetes: {context: gke_p_europe-north1_c}\n"

	t.Setenv(toolsModeVariable, "container")
	t.Setenv(toolsNetworkVariable, "host")
	t.Setenv(toolsImageVariable, "")

	scale := []string{"kubernetes", "scale", "--env", "local", "web", "3"}
	config := project + "tools:\n  image: example.com/tools:{variant}-1\n"

	// The local environment uses no cloud, but prod uses GKE: the variant
	// is that of the whole project.
	out := invoke(t, config, scale...)

	if out.err != nil ||
		!strings.Contains(out.runner.Text(), "--entrypoint kubectl example.com/tools:gcp-1 ") {
		t.Fatalf("scale: %v\n%s", out.err, out.runner.Text())
	}

	want := "example.com/tools:gcp-1 (variant gcp: the project uses Google Cloud in kubernetes.context)"

	if out := invoke(
		t,
		config,
		append(scale, "--plan")...); out.err != nil ||
		!strings.Contains(out.stdout, "Tools image    "+want+"\n") {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	if out := invoke(t, config, append(scale, "--plan", "--output", "json")...); out.err != nil ||
		!strings.Contains(
			out.stdout,
			`"toolsImage":"example.com/tools:gcp-1","toolsVariant":"gcp"`,
		) {
		t.Errorf("JSON plan: %v\n%s", out.err, out.stdout)
	}

	if out := invoke(
		t, config, "config", "explain",
	); out.err != nil ||
		!regexp.MustCompile(`Tools image +`+regexp.QuoteMeta(want)+`\n`).MatchString(out.stdout) {
		t.Errorf("config explain: %v\n%s", out.err, out.stdout)
	}

	var explained explanation

	if out := invoke(
		t, config, "config", "explain", "--output", "json",
	); out.err != nil || json.Unmarshal([]byte(out.stdout), &explained) != nil ||
		explained.ToolsImage == nil ||
		*explained.ToolsImage != (toolsImageChoice{
			Image: "example.com/tools:gcp-1", Source: "tools.image of taito.yaml", Variant: "gcp", Reason: "the project uses Google Cloud in kubernetes.context",
		}) {
		t.Errorf("config explain JSON: %v\n%s", out.err, out.stdout)
	}

	// doctor tells the variant and why.
	directory := t.TempDir()
	writeFile(t, filepath.Join(directory, "taito.yaml"), config)

	for _, args := range [][]string{{"doctor", "--output", "json"}, {"doctor"}} {
		var stdout strings.Builder

		app := &App{
			Stdin:  strings.NewReader(""),
			Stdout: &stdout,
			Stderr: &strings.Builder{},
			Runner: &processtest.Runner{},
			Dir:    directory,
		}

		if err := run(t.Context(), app, args); err != nil {
			t.Fatalf("doctor: %v", err)
		}

		var report doctorReport

		switch {
		case len(args) == 1:
			if !regexp.MustCompile(`Tools variant +gcp: the project uses Google Cloud in kubernetes.context\n`).
				MatchString(stdout.String()) {
				t.Errorf("doctor:\n%s", stdout.String())
			}
		case json.Unmarshal([]byte(stdout.String()), &report) != nil || report.ToolsImage != "example.com/tools:gcp-1" ||
			report.ToolsVariant != "gcp" || report.ToolsImageSource != "tools.image of taito.yaml":
			t.Errorf("doctor JSON:\n%s", stdout.String())
		}
	}

	// tools.variant overrides the choice.
	out = invoke(t, config+"  variant: all\n", append(scale, "--plan")...)

	if out.err != nil ||
		!strings.Contains(
			out.stdout,
			"example.com/tools:all-1 (variant all: tools.variant of taito.yaml)\n",
		) {
		t.Errorf("tools.variant: %v\n%s", out.err, out.stdout)
	}

	// TAITO_TOOLS_IMAGE takes {variant} too, and without it is used as it is,
	// tools.variant or not.
	t.Setenv(toolsImageVariable, "local/tools:{variant}")

	if out := invoke(
		t,
		project,
		scale...); out.err != nil ||
		!strings.Contains(out.runner.Text(), " local/tools:gcp ") {
		t.Errorf("TAITO_TOOLS_IMAGE with {variant}: %v\n%s", out.err, out.runner.Text())
	}

	t.Setenv(toolsImageVariable, "local/tools:dev")

	if out := invoke(
		t,
		config+"  variant: aws\n",
		append(scale, "--plan")...); out.err != nil ||
		!strings.Contains(out.stdout, "Tools image    local/tools:dev\n") {
		t.Errorf("TAITO_TOOLS_IMAGE as it is: %v\n%s", out.err, out.stdout)
	}
}

// TestToolsVariantWithoutProject is base outside a project.
func TestToolsVariantWithoutProject(t *testing.T) {
	t.Setenv(toolsImageVariable, "tools:{variant}")
	t.Chdir(t.TempDir())

	app := &App{Stderr: &strings.Builder{}}
	choice, err := app.chooseToolsImage()

	if err != nil ||
		choice != (toolsImageChoice{Image: "tools:base", Source: toolsImageVariable, Variant: "base", Reason: "no project configuration"}) {
		t.Errorf("choice %+v, %v", choice, err)
	}
}

// TestDefaultToolsImage keeps the tag scheme VARIANT-VERSION of the
// published image.
// A build that is not a release has no default image, so that it never
// pulls a tag that the workflow did not publish.
func TestDefaultToolsImage(t *testing.T) {
	stamped := runtimeVersion

	t.Cleanup(func() { runtimeVersion = stamped })

	for version, want := range map[string]string{
		"1.0.0":           "ghcr.io/taitounited/taito-tools:{variant}-1.0.0",
		"1.0.0-preview.1": "ghcr.io/taitounited/taito-tools:{variant}-1.0.0-preview.1",
		"12.3.45":         "ghcr.io/taitounited/taito-tools:{variant}-12.3.45",
		"development":     "",
		"0.0.0-ci.1":      "",
		"0.0.0-abc123":    "",
		"test-1":          "",
		"v1.0.0":          "",
		"1.0":             "",
		"":                "",
	} {
		runtimeVersion = version

		if image := defaultToolsImage(); image != want {
			t.Errorf("version %q: default image %q, want %q", version, image, want)
		}
	}
}

// A release build in container mode uses the image of its release, and a
// development build says that it has none.
func TestDefaultToolsImageChoice(t *testing.T) {
	stamped := runtimeVersion

	t.Cleanup(func() { runtimeVersion = stamped })
	t.Setenv(toolsImageVariable, "")
	t.Chdir(t.TempDir())

	app := &App{Stderr: &strings.Builder{}}
	runtimeVersion = "1.0.0-preview.1"
	choice, err := app.chooseToolsImage()

	if err != nil || choice.Image != "ghcr.io/taitounited/taito-tools:base-1.0.0-preview.1" ||
		choice.Source != "the image of this release" {
		t.Errorf("release choice %+v, %v", choice, err)
	}

	runtimeVersion = "development"

	if _, err := app.chooseToolsImage(); err == nil ||
		!strings.Contains(err.Error(), "version development") {
		t.Errorf("development choice error %v", err)
	}
}
