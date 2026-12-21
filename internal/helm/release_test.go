package helm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func TestReleaseCommands(t *testing.T) {
	release := Release{Context: "ctx", Namespace: "ns"}

	for _, test := range []struct {
		operation string
		args      []string
		want      string
	}{
		{"history", []string{"app"}, "helm --kube-context ctx --namespace ns history app"},
		{"rollback", []string{"app", "3"}, "helm --kube-context ctx --namespace ns rollback app 3"},
		{"upgrade", []string{"--install", "app", "./chart"}, "helm --kube-context ctx --namespace ns upgrade --install app ./chart"},
		{"list", nil, "helm --kube-context ctx --namespace ns list"},
		{"uninstall", []string{"app"}, "helm --kube-context ctx --namespace ns uninstall app"},
		{"debug", []string{"app"}, "helm --kube-context ctx --namespace ns --debug uninstall app"},
	} {
		release, operation := release, test.operation

		if operation == "debug" {
			release.Debug, operation = true, "uninstall"
		}

		commands, err := release.Commands(operation, test.args)

		if err != nil {
			t.Fatalf("%s: %v", test.operation, err)
		}

		lines := make([]string, len(commands))

		for i, command := range commands {
			lines[i] = process.QuoteArgs(command.Arguments)
		}

		if got := strings.Join(lines, "\n"); got != test.want {
			t.Errorf("%s:\n got  %s\n want %s", test.operation, got, test.want)
		}
	}
}

// A workflow step that removes a release succeeds when it is gone.
func TestUninstallIfPresent(t *testing.T) {
	commands, err := Release{Context: "ctx", Namespace: "ns"}.UninstallIfPresent("app")

	if err != nil || len(commands) != 1 || process.QuoteArgs(commands[0].Arguments) !=
		"helm --kube-context ctx --namespace ns uninstall --ignore-not-found app" {
		t.Fatalf("%v: %v", commands, err)
	}

	if _, err := (Release{}).UninstallIfPresent("app"); err == nil {
		t.Error("uninstalled without a context")
	}
}

func TestReleaseCommandErrors(t *testing.T) {
	for _, test := range []struct {
		release   Release
		operation string
		args      []string
	}{
		{Release{}, "history", []string{"app"}},
		{Release{Context: "c"}, "history", []string{"app"}},
		{Release{Context: "c", Namespace: "n"}, "rollback", []string{"app"}},
		{Release{Context: "c", Namespace: "n"}, "list", []string{"app"}},
		{Release{Context: "c", Namespace: "n"}, "upgrade", []string{"app"}},
		{Release{Context: "c", Namespace: "n"}, "delete", []string{"app"}},
	} {
		if _, err := test.release.Commands(test.operation, test.args); err == nil {
			t.Errorf("%s %q succeeded", test.operation, test.args)
		}
	}
}

func TestUpgradeFetchesDeclaredDependencies(t *testing.T) {
	directory := t.TempDir()
	chart := filepath.Join(directory, "chart")

	if err := os.Mkdir(chart, 0o755); err != nil {
		t.Fatal(err)
	}

	write := func(name, content string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(filepath.Join(chart, name)), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(chart, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	upgrade := func(args ...string) string {
		t.Helper()

		commands, err := (Release{Context: "ctx", Namespace: "ns", Directory: directory}).Commands(
			"upgrade",
			append(args, "app", "chart"),
		)

		if err != nil {
			t.Fatal(err)
		}

		lines := make([]string, len(commands)-1)

		for i, command := range commands[:len(commands)-1] {
			lines[i] = process.QuoteArgs(command.Arguments)
		}

		return strings.Join(lines, "\n")
	}

	write("Chart.yaml", "apiVersion: v2\nname: app\n")

	if got := upgrade(); got != "" {
		t.Errorf("no dependencies: %q", got)
	}

	write(
		"Chart.yaml",
		"apiVersion: v2\nname: app\ndependencies:\n  - name: redis\n    version: 1.0.0\n",
	)

	if got := upgrade(); got != "helm dependency update chart" {
		t.Errorf("unlocked: %q", got)
	}

	if got := upgrade("--dry-run=client"); got != "" {
		t.Errorf("unlocked dry run: %q", got)
	}

	write("Chart.lock", "dependencies: []\n")

	if got := upgrade("--dry-run=client"); got != "helm dependency build chart" {
		t.Errorf("locked dry run: %q", got)
	}

	// A dry run writes nothing when charts/ has the locked versions.
	write(
		"Chart.lock",
		"dependencies:\n  - name: redis\n    repository: https://charts.example\n    version: 1.0.0\n",
	)

	if got := upgrade("--dry-run=client"); got != "helm dependency build chart" {
		t.Errorf("dry run without the archive: %q", got)
	}

	write("charts/redis-1.0.0.tgz", "archive")

	if got := upgrade("--dry-run=client"); got != "" {
		t.Errorf("dry run with the archive: %q", got)
	}

	if got := upgrade(); got != "helm dependency build chart" {
		t.Errorf("upgrade with the archive: %q", got)
	}

	// The archive of a local chart may be older than its directory.
	write(
		"Chart.lock",
		"dependencies:\n  - name: redis\n    repository: file://../redis\n    version: 1.0.0\n",
	)

	if got := upgrade("--dry-run=client"); got != "helm dependency build chart" {
		t.Errorf("dry run with a local dependency: %q", got)
	}
}

// A chart of apiVersion v1 lists its dependencies in requirements.yaml and
// locks them in requirements.lock.
func TestUpgradeFetchesRequirementsOfV1Chart(t *testing.T) {
	directory := t.TempDir()
	chart := filepath.Join(directory, "chart")

	write := func(name, content string) {
		t.Helper()

		if err := os.MkdirAll(filepath.Dir(filepath.Join(chart, name)), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(filepath.Join(chart, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	upgrade := func(args ...string) string {
		t.Helper()

		commands, err := (Release{Context: "ctx", Namespace: "ns", Directory: directory}).Commands(
			"upgrade",
			append(args, "app", "chart"),
		)

		if err != nil {
			t.Fatal(err)
		}

		lines := make([]string, len(commands)-1)

		for i, command := range commands[:len(commands)-1] {
			lines[i] = process.QuoteArgs(command.Arguments)
		}

		return strings.Join(lines, "\n")
	}

	write("Chart.yaml", "apiVersion: v1\nname: app\nversion: 1.0.0\n")

	if got := upgrade(); got != "" {
		t.Errorf("no requirements: %q", got)
	}

	write("requirements.yaml", "dependencies: []\n")

	if got := upgrade(); got != "" {
		t.Errorf("no dependencies: %q", got)
	}

	write(
		"requirements.yaml",
		"dependencies:\n  - name: redis\n    version: 1.0.0\n    repository: https://charts.example\n",
	)

	if got := upgrade(); got != "helm dependency update chart" {
		t.Errorf("unlocked: %q", got)
	}

	if got := upgrade("--dry-run=client"); got != "" {
		t.Errorf("unlocked dry run: %q", got)
	}

	// A Chart.lock does not lock the requirements of a v1 chart.
	write("Chart.lock", "dependencies: []\n")

	if got := upgrade(); got != "helm dependency update chart" {
		t.Errorf("Chart.lock of a v1 chart: %q", got)
	}

	write(
		"requirements.lock",
		"dependencies:\n  - name: redis\n    repository: https://charts.example\n    version: 1.0.0\n",
	)

	if got := upgrade(); got != "helm dependency build chart" {
		t.Errorf("locked: %q", got)
	}

	if got := upgrade("--dry-run=client"); got != "helm dependency build chart" {
		t.Errorf("locked dry run without the archive: %q", got)
	}

	write("charts/redis-1.0.0.tgz", "archive")

	if got := upgrade("--dry-run=client"); got != "" {
		t.Errorf("locked dry run with the archive: %q", got)
	}

	// A requirements.yaml of a v2 chart is not Helm's to read.
	write("Chart.yaml", "apiVersion: v2\nname: app\nversion: 1.0.0\n")

	if got := upgrade(); got != "" {
		t.Errorf("v2 chart with requirements.yaml: %q", got)
	}

	write("Chart.yaml", "apiVersion: v1\nname: app\nversion: 1.0.0\n")
	write("requirements.yaml", "dependencies: [")

	if _, err := (Release{Context: "c", Namespace: "n", Directory: directory}).Commands(
		"upgrade", []string{"app", "chart"},
	); err == nil || !strings.Contains(err.Error(), "requirements.yaml") {
		t.Errorf("invalid requirements.yaml: %v", err)
	}
}
