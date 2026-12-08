package bridge

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestDiscoverChainPreservesProviderAndExtensionOrdering(t *testing.T) {
	builtin, extension := t.TempDir(), t.TempDir()
	add := func(root, name string) string {
		t.Helper()

		path := filepath.Join(root, name)

		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, nil, 0755); err != nil {
			t.Fatal(err)
		}

		return path
	}
	add(builtin, "kubectl/logs-01")
	add(builtin, "docker-compose/logs-30")
	add(builtin, "kubectl/logs.bats")
	kube := add(extension, "kubectl/logs-50")
	pre := add(extension, "kubectl/hooks/pre-20")
	// Go steps replace handler files of the same name.
	add(builtin, "basic/hooks/post-95")
	add(builtin, "gcp-run/logs-40")

	plan, err := discoverChain("logs", "dev",
		[]string{"docker-compose:local", "kubectl:-local", "gcp-run:dev", "gcp-run:dev", "basic"},
		[]string{extension, builtin}, nil)

	if err != nil {
		t.Fatal(err)
	}

	if !slices.Equal(plan.plugins, []string{"kubectl", "gcp-run", "basic"}) ||
		!slices.Equal(plan.before, nativeFirst(builtin, pre)) ||
		!slices.Equal(plan.command, []string{"go:/gcp-run/service.logs", kube}) ||
		!slices.Equal(plan.after, []string{"go:/basic/command.finish"}) {
		t.Fatalf("unexpected chain: %+v", plan)
	}
}

// nativeFirst returns the built-in basic pre-hooks implemented in Go merged
// with an extension hook at priority 20. Steps of the same number keep the
// order of the handler files they replace.
func nativeFirst(builtin, extensionHook string) []string {
	if filepath.Join(builtin, "basic/hooks/pre-20") < extensionHook {
		return []string{"go:/basic/ci.user", "go:/basic/ci.secrets", extensionHook}
	}

	return []string{"go:/basic/ci.user", extensionHook, "go:/basic/ci.secrets"}
}

// TestGitGlobalStepsAreTheirCommands plans each command of the git-global
// plugin, which test/go-preview runs.
func TestGitGlobalStepsAreTheirCommands(t *testing.T) {
	plugins, err := filepath.Abs("../../legacy/plugins")

	if err != nil {
		t.Fatal(err)
	}

	for command, step := range map[string]string{
		"conventions": "conventions", "env": "branch", "env-list": "branches", "env-merge": "merge",
	} {
		plan, err := discoverChain(command, "local", []string{"git-global"}, []string{plugins}, nil)

		if err != nil {
			t.Fatal(err)
		}

		if want := []string{"go:/git-global/" + step}; !slices.Equal(plan.command, want) {
			t.Errorf("%s steps = %q, want %q", command, plan.command, want)
		}
	}
}
