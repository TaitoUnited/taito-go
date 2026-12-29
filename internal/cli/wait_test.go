package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestWaitPollsUntilTheLinkAnswers(t *testing.T) {
	var requests atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/moved":
			http.Redirect(w, r, "/healthz", http.StatusFound)
		case requests.Add(1) < 3:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			fmt.Fprint(w, `{"commit":"abc123"}`)
		}
	}))

	t.Cleanup(server.Close)

	config := "version: 1\nlinks:\n  app:\n    url: " + server.URL + "\n"
	fast := []string{"wait", "--interval", "5ms"}

	out := invoke(t, config, append(fast, "--path", "/healthz", "--contains", "abc123", "app")...)

	if out.err != nil || requests.Load() != 3 || !strings.Contains(out.stderr, "app answers") {
		t.Fatalf("wait: %v, %d requests\n%s", out.err, requests.Load(), out.stderr)
	}

	// The previous release answers, and is not the one that is waited for.
	old := invoke(t, config, append(fast, "--timeout", "40ms", "--contains", "def456", "app")...)

	if old.err == nil || !strings.Contains(old.err.Error(), `without "def456"`) {
		t.Fatalf("old release: %v", old.err)
	}

	// A redirect to a page that answers does not count.
	moved := invoke(t, config, append(fast, "--timeout", "40ms", "--path", "/moved", "app")...)

	if moved.err == nil || !strings.Contains(moved.err.Error(), "302") {
		t.Fatalf("redirect: %v", moved.err)
	}

	before := requests.Load()
	plan := invoke(t, config, "wait", "--plan", "--path", "/healthz", "app")

	if plan.err != nil || requests.Load() != before ||
		!strings.Contains(plan.stdout, server.URL+"/healthz") {
		t.Fatalf("plan: %v\n%s", plan.err, plan.stdout)
	}

	// A link that is given twice is asked once.
	twice := invoke(t, config, append(fast, "app", "app")...)

	if twice.err != nil || strings.Count(twice.stderr, "app answers") != 1 {
		t.Fatalf("twice: %v\n%s", twice.err, twice.stderr)
	}

	// A link with a path of its own, next to one without.
	paths := invoke(
		t,
		config,
		"wait",
		"--plan",
		"--output",
		"json",
		"app:/api/uptimez?full=1",
		"app",
	)

	if paths.err != nil || !strings.Contains(paths.stdout, "/api/uptimez?full=1") ||
		!strings.Contains(paths.stdout, `"app:/api/uptimez?full=1"`) {
		t.Fatalf("paths: %v\n%s", paths.err, paths.stdout)
	}

	if bad := invoke(t, config, "wait", "app:uptimez"); bad.err == nil ||
		!strings.Contains(bad.err.Error(), "starts with /") {
		t.Fatalf("bad path: %v", bad.err)
	}

	if unknown := invoke(t, config, "wait", "admin"); unknown.err == nil {
		t.Fatal("an unknown link was accepted")
	}
}

func TestUnderLinkKeepsTheQueryOfThePath(t *testing.T) {
	for _, test := range []struct{ link, path, want string }{
		{"https://x.example.com", "", "https://x.example.com"},
		{"https://x.example.com/", "/healthz", "https://x.example.com/healthz"},
		{"https://x.example.com/app", "api/version?full=1", "https://x.example.com/app/api/version?full=1"},
		{"https://x.example.com/app?tab=1", "/healthz", "https://x.example.com/app/healthz?tab=1"},
		{"http://[::1]:8080", "/healthz", "http://[::1]:8080/healthz"},
	} {
		if got, err := underLink(test.link, test.path); err != nil || got != test.want {
			t.Errorf("underLink(%q, %q) = %q, %v", test.link, test.path, got, err)
		}
	}
}
