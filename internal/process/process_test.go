package process

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

func TestQuote(t *testing.T) {
	for word, want := range map[string]string{
		"":              "''",
		"plain":         "plain",
		"--flag=value":  "--flag=value",
		"two words":     "'two words'",
		"it's":          `'it'\''s'`,
		"$HOME":         "'$HOME'",
		"a/b:c@d%e+f,g": "a/b:c@d%e+f,g",
	} {
		if got := Quote(word); got != want {
			t.Errorf("Quote(%q) = %q, want %q", word, got, want)
		}
	}
}

func TestCommandStringRedactsSecrets(t *testing.T) {
	command := Command{
		Directory:   "/work dir",
		Arguments:   []string{"psql", "-c", "select 1"},
		Environment: []string{"PGHOST=db"},
		Secrets:     []string{"PGPASSWORD=hunter2"},
	}
	got := command.String()
	want := "cd '/work dir' && PGHOST=db PGPASSWORD=*** psql -c 'select 1'"

	if got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

// A JSON plan masks what String masks, and keeps the field names.
func TestCommandJSONRedactsSecrets(t *testing.T) {
	command := New("/work", "az", "login", "-p", "hunter2", "--federated-token=tok3n")
	command.Environment = []string{
		"PGHOST=db",
		"PGPASSWORD=pw",
		"EMPTY_TOKEN=",
		"URL=postgres://u:s3cret@db/x",
	}
	command.Secrets = []string{"DATABASE_URL=postgres://u:s3cret@db/x"}
	command.Inherited = []string{"taito_secret=inherited"}
	command.Redact = []string{"hunter2", "tok3n"}

	data, err := json.Marshal(command)

	if err != nil {
		t.Fatal(err)
	}

	want := `{"directory":"/work","arguments":["az","login","-p","***","--federated-token=***"],` +
		`"environment":["PGHOST=db","PGPASSWORD=***","EMPTY_TOKEN=","URL=***"]}`

	if string(data) != want {
		t.Fatalf("JSON\n got %s\nwant %s", data, want)
	}

	// Empty fields are left out as before, and a plan reads back.
	if data, err = json.Marshal(
		New("", "true"),
	); err != nil ||
		string(data) != `{"arguments":["true"]}` {
		t.Fatalf("JSON %s: %v", data, err)
	}

	var back Command

	if err := json.Unmarshal(
		[]byte(want),
		&back,
	); err != nil || back.Directory != "/work" ||
		len(back.Environment) != 4 {
		t.Fatalf("unmarshal %+v: %v", back, err)
	}
}

func TestSummary(t *testing.T) {
	for _, test := range []struct {
		command Command
		want    string
	}{
		{Command{Arguments: []string{"kubectl", "--context", "c", "get", "pods"}}, "kubectl"},
		{Command{Arguments: []string{"helm", "upgrade", "release", "chart"}}, "helm upgrade release"},
		{Command{Arguments: []string{"terraform", "plan", "-state=x"}}, "terraform plan"},
		{Command{Arguments: []string{"/usr/bin/psql", "-h", "host"}}, "psql"},
		{Command{Arguments: []string{"kubectl", "--context", "c"}, Label: "kubectl get pods"}, "kubectl get pods"},
		{Command{}, "command"},
	} {
		if got := Summary(test.command); got != test.want {
			t.Errorf("Summary(%q) = %q, want %q", test.command.Arguments, got, test.want)
		}
	}
}

func TestCommandStringRedactsArguments(t *testing.T) {
	command := New("", "az", "login", "-p", "hunter2", "--federated-token=tok3n")
	command.Redact = []string{"hunter2", "tok3n", ""}

	if got := command.String(); got != "az login -p '***' '--federated-token=***'" {
		t.Fatalf("String() = %q", got)
	}

	if command.Arguments[3] != "hunter2" {
		t.Fatal("redaction changed the arguments")
	}
}

func TestToolBuildsCommands(t *testing.T) {
	tool := Tool{
		Name:        "kubectl",
		Args:        []string{"--context", "c"},
		Directory:   "/d",
		Environment: []string{"A=1"},
	}
	command := tool.With("--namespace", "n").Command("get", "pods", "-o", "json")

	if got := command.String(); got != "cd /d && A=1 kubectl --context c --namespace n get pods -o json" {
		t.Fatalf("command %q", got)
	}

	if got := Summary(command); got != "kubectl get pods" {
		t.Fatalf("summary %q", got)
	}

	if len(tool.Args) != 2 {
		t.Fatalf("With changed the tool: %q", tool.Args)
	}
}

func TestToolRunsThroughItsRunner(t *testing.T) {
	var out bytes.Buffer

	tool := Tool{Name: "sh", Args: []string{"-c"}, Runner: Exec{}, Streams: IO{Stdout: &out}}

	if err := tool.Run(
		context.Background(),
		"echo streamed",
	); err != nil ||
		out.String() != "streamed\n" {
		t.Fatalf("Run: %v, %q", err, out.String())
	}

	var value struct{ A int }

	if err := tool.Decode(
		context.Background(),
		&value,
		`echo '{"A": 2}'`,
	); err != nil ||
		value.A != 2 {
		t.Fatalf("Decode: %v, %+v", err, value)
	}

	if err := tool.Decode(
		context.Background(),
		&value,
		"echo nope",
	); err == nil ||
		!strings.Contains(err.Error(), "decode the output of sh") {
		t.Fatalf("Decode of invalid JSON: %v", err)
	}

	if tool.Succeeds(context.Background(), "exit 1") ||
		!tool.Succeeds(context.Background(), "exit 0") {
		t.Fatal("Succeeds")
	}

	_, err := tool.Output(context.Background(), "echo 'Error (NotFound)' >&2; exit 1")

	if !StderrContains(err, "(Forbidden)", "(NotFound)") || StderrContains(err, "(Forbidden)") ||
		StderrContains(nil, "x") {
		t.Fatalf("StderrContains: %v", err)
	}
}

func TestIsInterrupted(t *testing.T) {
	ctx := context.Background()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()

	failure := errors.New("exit status 1")

	for _, test := range []struct {
		ctx  context.Context
		err  error
		want bool
	}{
		{ctx, nil, false},
		{ctx, failure, false},
		{ctx, errors.Join(Interrupted{syscall.SIGINT}, failure), true},
		{cancelled, failure, true},
		{cancelled, nil, false},
	} {
		if got := IsInterrupted(test.ctx, test.err); got != test.want {
			t.Errorf("IsInterrupted(%v) = %v", test.err, got)
		}
	}
}

func TestStartRunsInTheBackgroundUntilStopped(t *testing.T) {
	marker := NewMarker("ready", nil)
	background, err := Start(
		New("", "sh", "-c", "echo getting; echo ready; exec sleep 30"),
		IO{Stdout: marker},
	)

	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-marker.Seen():
	case <-time.After(5 * time.Second):
		t.Fatal("the marker was not seen")
	}

	if !strings.Contains(marker.Tail(), "getting") {
		t.Fatalf("tail %q", marker.Tail())
	}

	background.Stop(5 * time.Second)

	select {
	case <-background.Done():
	default:
		t.Fatal("Stop returned before the command exited")
	}

	if background.Err() == nil {
		t.Fatal("a terminated command reported success")
	}
}

func TestStopKillsACommandThatIgnoresSIGTERM(t *testing.T) {
	marker := NewMarker("ready", nil)
	background, err := Start(
		New("", "sh", "-c", "trap '' TERM; echo ready; while :; do sleep 0.05; done"),
		IO{Stdout: marker},
	)

	if err != nil {
		t.Fatal(err)
	}

	<-marker.Seen()

	started := time.Now()

	background.Stop(100 * time.Millisecond)

	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("Stop took %s", elapsed)
	}
}

func TestMarkerFindsTextAcrossWrites(t *testing.T) {
	var out bytes.Buffer

	marker := NewMarker("ready now", &out)

	for _, part := range []string{"not ", "rea", "dy n", "ow\n"} {
		_, _ = marker.Write([]byte(part))
	}

	select {
	case <-marker.Seen():
	default:
		t.Fatal("the marker was not seen")
	}

	if out.String() != "not ready now\n" {
		t.Fatalf("passed on %q", out.String())
	}
}

func TestExecRunStreamsAndPassesSecrets(t *testing.T) {
	var out bytes.Buffer

	command := Command{
		Arguments:   []string{"sh", "-c", `printf '%s %s' "$VISIBLE" "$HIDDEN"; cat`},
		Environment: []string{"VISIBLE=a"},
		Secrets:     []string{"HIDDEN=b"},
		Stdin:       strings.NewReader(" input"),
	}

	if err := (Exec{}).Run(context.Background(), command, IO{Stdout: &out}); err != nil {
		t.Fatal(err)
	}

	if got := out.String(); got != "a b input" {
		t.Fatalf("output = %q", got)
	}
}

func TestExecOutputCapturesDiagnostics(t *testing.T) {
	command := Command{Arguments: []string{"sh", "-c", "echo out; echo oops >&2; exit 3"}}
	output, err := (Exec{}).Output(context.Background(), command, nil)

	if string(output) != "out\n" {
		t.Fatalf("output = %q", output)
	}

	var exit *exec.ExitError

	if !errors.As(err, &exit) || exit.ExitCode() != 3 {
		t.Fatalf("error %v does not carry exit status 3", err)
	}

	if got := Stderr(err); got != "oops\n" {
		t.Fatalf("Stderr = %q", got)
	}

	if !strings.Contains(err.Error(), "sh: exit status 3: oops") {
		t.Fatalf("error message = %q", err)
	}
}

func TestExecTracesCommands(t *testing.T) {
	var trace bytes.Buffer

	runner := Exec{Trace: &trace}

	if err := runner.Run(context.Background(), New("", "true", "a b"), IO{}); err != nil {
		t.Fatal(err)
	}

	if got := trace.String(); got != "+ true 'a b'\n" {
		t.Fatalf("trace = %q", got)
	}
}

func TestTraceNamesSkippedFiles(t *testing.T) {
	var trace bytes.Buffer

	command := New("", "true")
	command.Files = []File{{
		Path:    "/p/.taito/tmp/rendered/helm-app-dev.yaml",
		Sources: []string{"/p/scripts/helm.yaml"},
		Skipped: []string{"/p/scripts/helm-dev.yaml", "/p/a b.yaml"},
	}}

	writeTrace(&trace, command)

	want := "+ true\n+ # skipped, not found: /p/scripts/helm-dev.yaml '/p/a b.yaml' " +
		"(rendering /p/.taito/tmp/rendered/helm-app-dev.yaml)\n"

	if got := trace.String(); got != want {
		t.Fatalf("trace = %q", got)
	}
}

func TestRunAllStopsAtFailedStep(t *testing.T) {
	var out bytes.Buffer

	err := RunAll(context.Background(), Exec{}, []Command{
		New("", "echo", "one"),
		New("", "false"),
		New("", "echo", "three"),
	}, IO{Stdout: &out})

	var step *StepError

	if !errors.As(err, &step) || step.Index != 2 || step.Total != 3 {
		t.Fatalf("error = %v", err)
	}

	if out.String() != "one\n" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestExecForwardsTerminationAndReportsInterruption(t *testing.T) {
	ready := make(chan struct{})
	done := make(chan error, 1)

	var out syncBuffer

	out.onWrite = func() { close(ready) }

	go func() {
		command := New(
			"",
			"sh",
			"-c",
			`trap 'echo stopped; exit 0' TERM; echo started; while :; do sleep 0.05; done`,
		)

		done <- (Exec{}).Run(context.Background(), command, IO{Stdout: &out})
	}()

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not start")
	}

	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	select {
	case err := <-done:
		var interrupted Interrupted

		if !errors.As(err, &interrupted) || interrupted.ExitCode() != 128+int(syscall.SIGTERM) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("child was not stopped")
	}

	if !strings.Contains(out.String(), "stopped") {
		t.Fatalf("child did not handle SIGTERM: %q", out.String())
	}
}

func TestExecStopsChildWhenContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)

	defer cancel()

	err := (Exec{GracePeriod: time.Second}).Run(ctx, New("", "sleep", "10"), IO{})

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v", err)
	}
}

// syncBuffer is a goroutine-safe writer that signals its first write. It
// does not embed bytes.Buffer so that io.Copy cannot bypass Write through
// ReadFrom.
type syncBuffer struct {
	mu      sync.Mutex
	data    bytes.Buffer
	onWrite func()
	once    bool
}

func (buffer *syncBuffer) Write(data []byte) (int, error) {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()

	n, err := buffer.data.Write(data)

	if !buffer.once && buffer.onWrite != nil {
		buffer.once = true
		buffer.onWrite()
	}

	return n, err
}

func (buffer *syncBuffer) String() string {
	buffer.mu.Lock()
	defer buffer.mu.Unlock()

	return buffer.data.String()
}

func TestBashPassesArgumentsAsPositionalParameters(t *testing.T) {
	command := Bash(`printf '%s|' "$@"`, "two words", "$HOME")

	want := []string{
		"/bin/bash",
		"-c",
		`printf '%s|' "$@"`,
		"--",
		"two words",
		"$HOME",
	}

	if strings.Join(command.Arguments, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("arguments = %q", command.Arguments)
	}

	var out bytes.Buffer

	if err := (Exec{}).Run(context.Background(), command, IO{Stdout: &out}); err != nil {
		t.Fatal(err)
	}

	if out.String() != "two words|$HOME|" {
		t.Fatalf("output = %q", out.String())
	}
}

func TestCommandStringHidesInheritedAndSecretLookingValues(t *testing.T) {
	command := Command{
		Arguments: []string{"kubectl", "get", "pods"},
		Inherited: []string{"secret_value_1=hunter2", "taito_env=dev"},
		Environment: []string{
			"KUBECONFIG=/k",
			"secret_value_2=s3cret",
			"taito_admin_key=k3y",
			"COPY=pa55",
			"EMPTY_PASSWORD=",
		},
		Secrets: []string{"PGPASSWORD=pa55"},
	}

	got := command.String()

	for _, value := range []string{"hunter2", "taito_env", "s3cret", "k3y", "pa55"} {
		if strings.Contains(got, value) {
			t.Fatalf("String() shows %q: %s", value, got)
		}
	}

	if want := "KUBECONFIG=/k secret_value_2=*** taito_admin_key=*** COPY=*** EMPTY_PASSWORD='' PGPASSWORD=*** kubectl get pods"; got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}

	var out bytes.Buffer

	shell := Command{
		Arguments:   []string{"sh", "-c", `printf '%s %s' "$A" "$B"`},
		Inherited:   []string{"A=inherited", "B=inherited"},
		Environment: []string{"B=own"},
	}

	if err := (Exec{}).Run(
		context.Background(),
		shell,
		IO{Stdout: &out},
	); err != nil ||
		out.String() != "inherited own" {
		t.Fatalf("environment = %q, %v", out.String(), err)
	}
}

// TestUnset checks that Unset removes variables of the environment of
// taito, also an empty one, and that entries of the command still apply.
func TestUnset(t *testing.T) {
	t.Setenv("TAITO_TEST_GONE", "1")
	t.Setenv("TAITO_TEST_EMPTY", "")
	t.Setenv("TAITO_TEST_KEPT", "kept")

	var out bytes.Buffer

	shell := Command{
		Arguments: []string{
			"sh",
			"-c",
			`printf '%s %s %s %s' "${TAITO_TEST_GONE-unset}" "${TAITO_TEST_EMPTY-unset}" "$TAITO_TEST_KEPT" "$TAITO_TEST_OWN"`,
		},
		Unset: []string{
			"TAITO_TEST_GONE",
			"TAITO_TEST_EMPTY",
			"TAITO_TEST_OWN",
		},
		Environment: []string{"TAITO_TEST_OWN=own"},
	}

	if err := (Exec{}).Run(
		context.Background(),
		shell,
		IO{Stdout: &out},
	); err != nil ||
		out.String() != "unset unset kept own" {
		t.Fatalf("environment = %q, %v", out.String(), err)
	}

	// A name that ends in * hides every variable that starts with it.
	t.Setenv("TAITO_TEST_OPTION_TARGET", "x")
	t.Setenv("TAITO_TEST_OPTION", "kept")

	prefixed := Command{Unset: []string{"TAITO_TEST_OPTION_*"}}
	passed := strings.Join(prefixed.environ(os.Environ()), "\n")

	if strings.Contains(passed, "TAITO_TEST_OPTION_TARGET") ||
		!strings.Contains(passed, "TAITO_TEST_OPTION=kept") {
		t.Errorf("a prefix of Unset hid the wrong variables")
	}

	if tool := (Tool{Name: "docker", Unset: []string{"DOCKER_HOST"}}); !slices.Equal(
		tool.Command("ps").Unset,
		[]string{"DOCKER_HOST"},
	) {
		t.Error("a tool command lost Unset")
	}
}

func TestSecretName(t *testing.T) {
	for name, want := range map[string]bool{
		"secret_value_0": true, "PGPASSWORD": true, "MYSQL_PWD": true, "GITHUB_TOKEN": true, "taito_admin_key": true,
		"AWS_SECRET_ACCESS_KEY": true, "KUBECONFIG": false, "taito_env": false, "PATH": false,
	} {
		if got := SecretName(name); got != want {
			t.Errorf("SecretName(%q) = %v", name, got)
		}
	}
}

// signalScript traps SIGINT and SIGTERM, reports them and keeps running
// until SIGTERM unless exitOnInt is set.
func signalScript(exitOnInt bool) Command {
	onInt := "echo int"

	if exitOnInt {
		onInt += "; exit 0"
	}

	return New(
		"",
		"sh",
		"-c",
		`trap '`+onInt+`' INT; trap 'echo term; exit 0' TERM; echo started; while :; do sleep 0.05; done`,
	)
}

// startSupervised runs command in the background and waits until it
// prints its first line.
func startSupervised(
	ctx context.Context,
	t *testing.T,
	runner Exec,
	command Command,
) (*syncBuffer, <-chan error) {
	t.Helper()

	ready := make(chan struct{})
	done := make(chan error, 1)
	out := &syncBuffer{onWrite: func() { close(ready) }}

	go func() { done <- runner.Run(ctx, command, IO{Stdout: out}) }()

	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("child did not start")
	}

	return out, done
}

func signalSelf(t *testing.T, sig syscall.Signal) {
	t.Helper()

	if err := syscall.Kill(syscall.Getpid(), sig); err != nil {
		t.Fatal(err)
	}
}

func wait(t *testing.T, done <-chan error) error {
	t.Helper()

	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("child was not stopped")
		return nil
	}
}

func fakeTerminal(t *testing.T, foreground bool) {
	t.Helper()

	saved := terminalSignalled
	terminalSignalled = func() bool { return foreground }

	t.Cleanup(func() { terminalSignalled = saved })
}

func TestExecForwardsSIGINTThatReachedOnlyTaito(t *testing.T) {
	fakeTerminal(t, false)

	out, done := startSupervised(context.Background(), t, Exec{}, signalScript(true))
	signalSelf(t, syscall.SIGINT)

	var interrupted Interrupted

	if err := wait(
		t,
		done,
	); !errors.As(err, &interrupted) || interrupted.ExitCode() != 130 ||
		!IsInterrupted(context.Background(), err) {
		t.Fatalf("error = %v", err)
	}

	if out.String() != "started\nint\n" {
		t.Fatalf("output = %q", out.String())
	}
}

// stoppableChild prints its PID, reports each SIGINT and SIGTERM and keeps
// running until the file stop exists, then exits 0.
func stoppableChild(stop string) Command {
	return New(
		"",
		"sh",
		"-c",
		`trap 'echo int' INT; trap 'echo term' TERM; echo $$; while [ ! -e "$1" ]; do sleep 0.05; done`,
		"sh",
		stop,
	)
}

// childPID reads the PID that a child printed on its first line.
func childPID(t *testing.T, out *syncBuffer) int {
	t.Helper()

	line, _, _ := strings.Cut(out.String(), "\n")
	pid, err := strconv.Atoi(line)

	if err != nil {
		t.Fatalf("no PID in %q", out.String())
	}

	return pid
}

// ctrlC delivers SIGINT like a terminal does: to taito and to its child.
func ctrlC(t *testing.T, child int) {
	t.Helper()

	signalSelf(t, syscall.SIGINT)

	if err := syscall.Kill(child, syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
}

// waitForLines waits until out has n lines.
func waitForLines(t *testing.T, out *syncBuffer, n int) {
	t.Helper()

	for deadline := time.Now().Add(5 * time.Second); strings.Count(out.String(), "\n") < n; {
		if time.Now().After(deadline) {
			t.Fatalf("output = %q, want %d lines", out.String(), n)
		}

		time.Sleep(10 * time.Millisecond)
	}
}

// interruptedBy reports whether err is an Interrupted error for sig.
func interruptedBy(err error, sig syscall.Signal) bool {
	var interrupted Interrupted

	return errors.As(err, &interrupted) && interrupted.Signal == sig
}

func TestExecLeavesATerminalCtrlCToTheChild(t *testing.T) {
	testCtrlCHandledByTheChild(t, 1)
}

func TestExecDoesNotEscalateRepeatedTerminalCtrlC(t *testing.T) {
	testCtrlCHandledByTheChild(t, 3)
}

// testCtrlCHandledByTheChild presses Ctrl-C presses times in a child that
// handles it and keeps running, as psql does, and then lets it exit 0.
func testCtrlCHandledByTheChild(t *testing.T, presses int) {
	fakeTerminal(t, true)

	ctx, stop := WithSignals(context.Background())

	defer stop()

	stopFile := filepath.Join(t.TempDir(), "stop")
	out, done := startSupervised(
		ctx,
		t,
		Exec{GracePeriod: 200 * time.Millisecond},
		stoppableChild(stopFile),
	)
	pid := childPID(t, out)

	for press := 1; press <= presses; press++ {
		ctrlC(t, pid)
		waitForLines(t, out, 1+press)
	}

	// Long enough to escalate to SIGKILL if the presses counted.
	time.Sleep(2*signalSettle + 300*time.Millisecond)

	if ctx.Err() != nil {
		t.Fatalf("Ctrl-C in the child cancelled taito: %v", context.Cause(ctx))
	}

	if err := os.WriteFile(stopFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := wait(t, done); err != nil {
		t.Fatalf("error = %v", err)
	}

	if want := strings.Repeat(
		"int\n",
		presses,
	); strings.TrimPrefix(
		out.String(),
		strconv.Itoa(pid)+"\n",
	) != want {
		t.Fatalf("output = %q, want the PID and %q", out.String(), want)
	}

	// The chain goes on.
	var next bytes.Buffer

	if err := (Exec{}).Run(
		ctx,
		New("", "echo", "ran"),
		IO{Stdout: &next},
	); err != nil ||
		next.String() != "ran\n" {
		t.Fatalf("next command: %v, output %q", err, next.String())
	}
}

func TestExecInterruptsWhenTheChildDiesOfCtrlC(t *testing.T) {
	fakeTerminal(t, true)

	ctx, stop := WithSignals(context.Background())

	defer stop()

	out, done := startSupervised(ctx, t, Exec{}, New("", "sh", "-c", "echo $$; exec sleep 10"))

	ctrlC(t, childPID(t, out))

	if err := wait(t, done); !interruptedBy(err, syscall.SIGINT) || !IsInterrupted(ctx, err) {
		t.Fatalf("error = %v", err)
	}

	if err := context.Cause(ctx); !interruptedBy(err, syscall.SIGINT) {
		t.Fatalf("cause = %v", err)
	}

	// No command starts after the interruption.
	if err := (Exec{}).Run(
		ctx,
		New("", "sh", "-c", "echo ran"),
		IO{Stdout: out},
	); !IsInterrupted(ctx, err) ||
		strings.Contains(out.String(), "ran") {
		t.Fatalf("error = %v, output %q", err, out.String())
	}
}

func TestExecEscalatesSignalsThatAreNotFromTheTerminal(t *testing.T) {
	for _, test := range []struct {
		name       string
		foreground bool
		signal     syscall.Signal
		first      string
	}{
		{"SIGINT outside the terminal foreground", false, syscall.SIGINT, "int"},
		{"SIGTERM in the terminal foreground", true, syscall.SIGTERM, "term"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fakeTerminal(t, test.foreground)

			ctx, stop := WithSignals(context.Background())

			defer stop()

			stopFile := filepath.Join(t.TempDir(), "stop")
			out, done := startSupervised(
				ctx,
				t,
				Exec{GracePeriod: 200 * time.Millisecond},
				stoppableChild(stopFile),
			)
			pid := childPID(t, out)

			// The first signal cancels taito and is passed on.
			signalSelf(t, test.signal)
			waitForLines(t, out, 2)

			select {
			case <-ctx.Done():
			case <-time.After(5 * time.Second):
				t.Fatal("WithSignals did not cancel the context")
			}

			if !interruptedBy(context.Cause(ctx), test.signal) {
				t.Fatalf("cause = %v", context.Cause(ctx))
			}

			// The second sends SIGTERM and SIGKILL after the grace period.
			signalSelf(t, test.signal)

			if err := wait(t, done); !interruptedBy(err, test.signal) {
				t.Fatalf("error = %v", err)
			}

			if want := fmt.Sprintf("%d\n%s\nterm\n", pid, test.first); out.String() != want {
				t.Fatalf("output = %q, want %q", out.String(), want)
			}

			// No command starts after the interruption.
			if err := (Exec{}).Run(
				ctx,
				New("", "sh", "-c", "echo ran"),
				IO{Stdout: out},
			); !IsInterrupted(ctx, err) ||
				strings.Contains(out.String(), "ran") {
				t.Fatalf("error = %v, output %q", err, out.String())
			}
		})
	}
}

func TestExecKillsAChildOnTheThirdSignal(t *testing.T) {
	fakeTerminal(t, false)

	command := New("", "sh", "-c", `trap '' INT TERM; echo started; while :; do sleep 0.05; done`)
	_, done := startSupervised(context.Background(), t, Exec{GracePeriod: time.Minute}, command)

	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGTERM, syscall.SIGTERM} {
		signalSelf(t, sig)
		time.Sleep(50 * time.Millisecond)
	}

	var interrupted Interrupted

	if err := wait(
		t,
		done,
	); !errors.As(err, &interrupted) ||
		interrupted.Signal != syscall.SIGTERM {
		t.Fatalf("error = %v", err)
	}
}

func TestExecAdoptsAnInterruptionThatCancelledTheContext(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	out, done := startSupervised(ctx, t, Exec{}, signalScript(false))

	cancel(Interrupted{syscall.SIGTERM})

	if err := wait(t, done); !IsInterrupted(ctx, err) || out.String() != "started\nterm\n" {
		t.Fatalf("error = %v, output %q", err, out.String())
	}
}

func TestExecOutputDoesNotWaitForGrandchildren(t *testing.T) {
	started := time.Now()
	output, err := (Exec{GracePeriod: 100 * time.Millisecond}).Output(
		context.Background(),
		New("", "sh", "-c", "sleep 3 & echo done"),
		nil,
	)

	if err != nil || string(output) != "done\n" {
		t.Fatalf("output = %q, %v", output, err)
	}

	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("waited %s for the grandchild", elapsed)
	}
}

func TestWithSignalsStopReleasesTheContext(t *testing.T) {
	ctx, stop := WithSignals(context.Background())
	stop()

	if !errors.Is(ctx.Err(), context.Canceled) ||
		IsInterrupted(context.Background(), context.Cause(ctx)) {
		t.Fatalf("cause = %v", context.Cause(ctx))
	}
}

func TestStartWithTracesLikeTheRunner(t *testing.T) {
	var trace bytes.Buffer

	background, err := StartWith(Traced(&tracerProbe{}, &trace), New("", "true"), IO{})

	if err != nil {
		t.Fatal(err)
	}

	background.Stop(time.Second)

	if trace.String() != "+ true\n" {
		t.Fatalf("trace = %q", trace.String())
	}
}

// tracerProbe is a runner that is not an Exec.
type tracerProbe struct{ Exec }

// A terminal is told which step the output that follows belongs to.
func TestRunEachNamesTheStepsInATerminal(t *testing.T) {
	t.Setenv("LC_ALL", "C.UTF-8")

	var terminal, pipe bytes.Buffer

	commands := []Command{New("", "terraform", "init"), New("", "helm", "upgrade", "web")}
	runner := idleRunner{}

	if err := RunAll(
		context.Background(),
		runner,
		commands,
		IO{Stderr: ui.Colours(&terminal)},
	); err != nil {
		t.Fatal(err)
	}

	if err := RunAll(context.Background(), runner, commands, IO{Stderr: &pipe}); err != nil {
		t.Fatal(err)
	}

	want := "\x1b[36m›\x1b[m \x1b[1mStep 1 of 2: terraform init\x1b[m\n\x1b[32m✓\x1b[m Step 1 of 2 finished\n" +
		"\x1b[36m›\x1b[m \x1b[1mStep 2 of 2: helm upgrade web\x1b[m\n\x1b[32m✓\x1b[m Step 2 of 2 finished\n"

	if terminal.String() != want {
		t.Errorf("terminal:\n%q\nwant:\n%q", terminal.String(), want)
	}

	if pipe.Len() != 0 {
		t.Errorf("a pipe got %q", pipe.String())
	}
}

func TestRunEachDoesNotMarkAFailedStepFinished(t *testing.T) {
	t.Setenv("LC_ALL", "C.UTF-8")

	var terminal bytes.Buffer

	commands := []Command{New("", "terraform", "init"), New("", "helm", "upgrade", "web")}
	err := RunAll(
		context.Background(),
		idleRunner{fails: "helm"},
		commands,
		IO{Stderr: ui.Colours(&terminal)},
	)

	if err == nil {
		t.Fatal("no error")
	}

	if output := terminal.String(); !strings.Contains(output, "Step 1 of 2 finished") ||
		strings.Contains(output, "Step 2 of 2 finished") {
		t.Errorf("terminal:\n%q", output)
	}
}

// idleRunner runs nothing, and fails the program named by fails.
type idleRunner struct{ fails string }

func (runner idleRunner) Run(_ context.Context, command Command, _ IO) error {
	if runner.fails != "" && command.Arguments[0] == runner.fails {
		return errors.New("failed")
	}

	return nil
}

func (idleRunner) Output(context.Context, Command, io.Writer) ([]byte, error) { return nil, nil }
