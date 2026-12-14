package workflow

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// run records the steps of a test workflow.
type run struct {
	log  *[]string
	call *Call[run]
}

func step(name string, phase Phase, order int, body func(run) error) Step[run] {
	return Step[run]{
		Plugin:      "p",
		Name:        name,
		Phase:       phase,
		Order:       order,
		Description: "Step " + name,
		Run: func(r run) error {
			*r.log = append(*r.log, name+":"+strings.Join(r.call.Args, ","))

			if body != nil {
				return body(r)
			}

			return nil
		},
	}
}

func executor(log *[]string) *Executor[run] {
	return &Executor[run]{
		Bind: func(call *Call[run]) run { return run{log: log, call: call} },
		External: func(call *Call[run]) error {
			*log = append(*log, "external:"+call.Entry.Path+":"+strings.Join(Refs(call.Rest), ","))

			if strings.HasSuffix(call.Entry.Path, "-inline") {
				return ErrNext
			}

			return nil
		},
	}
}

func TestSortKeepsPhasesOrderNumbersAndKeys(t *testing.T) {
	entries := []Entry[run]{
		External[run]("/x/b/env-apply-28", "b", Main, 28),
		Go(step("after", After, 10, nil), "k"),
		Go(step("save", Main, 28, nil), "/x/a/env-apply-28"),
		Go(step("generate", Main, 20, nil), "k"),
		External[run]("/x/hooks/pre-90", "x", Before, 90),
	}
	Sort(entries)
	got := Refs(entries)
	want := []string{
		"/x/hooks/pre-90",
		"go:/p/generate",
		"go:/p/save",
		"/x/b/env-apply-28",
		"go:/p/after",
	}

	if !slices.Equal(got, want) {
		t.Fatalf("order %q, want %q", got, want)
	}
}

func TestRunContinuesStopsAndHandsOver(t *testing.T) {
	var log []string

	cleanup := step("cleanup", Main, 10, func(r run) error {
		err := r.call.Continue([]string{"changed"})
		*r.log = append(*r.log, "cleaned")

		return err
	})
	entries := []Entry[run]{
		Go(step("first", Before, 5, nil), ""),
		Go(cleanup, ""),
		External[run]("/ext/proxy-inline", "ext", Main, 20),
		External[run]("/ext/status-50", "ext", Main, 30),
		Go(step("last", After, 95, nil), ""),
	}

	if err := executor(&log).Run(t.Context(), entries, []string{"a"}); err != nil {
		t.Fatal(err)
	}

	want := []string{
		"first:a", "cleanup:a",
		"external:/ext/proxy-inline:/ext/status-50,go:/p/last",
		"external:/ext/status-50:go:/p/last",
		"cleaned",
	}

	if !slices.Equal(log, want) {
		t.Fatalf("ran %q, want %q", log, want)
	}

	log = nil
	entries = []Entry[run]{
		entries[0],
		entries[1],
		Go(step("stop", Main, 15, func(run) error { return ErrStop }), ""),
		Go(step("never", Main, 16, nil), ""),
	}

	if err := executor(
		&log,
	).Run(t.Context(), entries, nil); err != nil ||
		!slices.Equal(log, []string{"first:", "cleanup:", "stop:changed", "cleaned"}) {
		t.Fatalf("stop: %v, ran %q", err, log)
	}

	log = nil
	failure := errors.New("failed")
	entries = []Entry[run]{
		Go(step("fail", Main, 1, func(run) error { return failure }), ""),
		Go(step("never", Main, 2, nil), ""),
	}

	if err := executor(
		&log,
	).Run(t.Context(), entries, nil); !errors.Is(err, failure) ||
		len(log) != 1 {
		t.Fatalf("failure: %v, ran %q", err, log)
	}
}

func TestRegistry(t *testing.T) {
	var registry Registry[run]

	registry.Add("env-apply", step("save", Main, 28, nil))
	registry.Add("secret-rotate", step("save", Main, 50, nil))
	registry.Add("", step("fetch", Before, 50, nil))

	if found, ok := registry.Lookup("secret-rotate", "go:/p/save"); !ok || found.Order != 50 {
		t.Fatalf("lookup = %+v, %v", found, ok)
	}

	if _, ok := registry.Lookup("env-apply", "go:/p/fetch"); !ok {
		t.Fatal("hooks are not found for every command")
	}

	if got := registry.Steps("env-apply", "p"); len(got) != 2 || got[0].Name != "fetch" {
		t.Fatalf("steps %+v", got)
	}

	if !registry.Has("p") || registry.Has("q") ||
		!slices.Equal(registry.Commands(), []string{"env-apply", "secret-rotate"}) {
		t.Fatal("plugins or commands")
	}

	defer func() {
		if recover() == nil {
			t.Fatal("accepted a duplicate step")
		}
	}()

	registry.Add("env-apply", step("save", Main, 30, nil))
}

func TestWritePlan(t *testing.T) {
	var out bytes.Buffer

	entries := []Entry[run]{
		Go(step("save", Main, 28, nil), ""),
		External[run]("/ext/x/env-apply-30", "x", Main, 30),
	}

	if err := WritePlan(&out, "env-apply", entries); err != nil {
		t.Fatal(err)
	}

	want := "Workflow env-apply:\n  1.  main  p  save                 Step save\n  2.  main  x  /ext/x/env-apply-30  external handler\n"

	if out.String() != want {
		t.Fatalf("plan\n%q\nwant\n%q", out.String(), want)
	}
}

func TestWritePlanStylesATerminal(t *testing.T) {
	var out bytes.Buffer

	entries := []Entry[run]{
		Go(step("save", Main, 28, nil), ""),
		External[run]("/ext/x/env-apply-30", "x", Main, 30),
	}

	if err := WritePlan(ui.Colours(&out), "env-apply", entries); err != nil {
		t.Fatal(err)
	}

	want := "\x1b[1mWorkflow env-apply:\x1b[m\n" +
		"  \x1b[2m1.\x1b[m  \x1b[2mmain\x1b[m  p  \x1b[36msave\x1b[m                 Step save\n" +
		"  \x1b[2m2.\x1b[m  \x1b[2mmain\x1b[m  x  \x1b[36m/ext/x/env-apply-30\x1b[m  external handler\n"

	if out.String() != want {
		t.Fatalf("plan\n%q\nwant\n%q", out.String(), want)
	}
}

func TestRunSkipsStepsThatDoNotApply(t *testing.T) {
	var log []string

	skipped := step("skipped", Before, 1, nil)
	skipped.When = func(r run) bool { return len(r.call.Args) > 1 }
	entries := []Entry[run]{Go(skipped, ""), Go(step("main", Main, 50, nil), "")}
	x := executor(&log)
	x.Start = func(call *Call[run], _ run) { log = append(log, "start:"+call.Entry.Step.Name) }

	if err := x.Run(
		t.Context(),
		entries,
		[]string{"a"},
	); err != nil ||
		!slices.Equal(log, []string{"start:main", "main:a"}) {
		t.Fatalf("ran %q, %v", log, err)
	}

	log = nil

	if err := x.Run(t.Context(), entries, []string{"a", "b"}); err != nil || len(log) != 4 {
		t.Fatalf("ran %q, %v", log, err)
	}
}
