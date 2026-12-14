package bridge

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestContractListsEveryBridgeVariable keeps bridgeEnvironment in step with the
// Go and Bash sources.
func TestContractListsEveryBridgeVariable(t *testing.T) {
	pattern := regexp.MustCompile(`\b(TAITO_GO_[A-Z_]+|taito_go_[a-z_]+)\b`)
	commands := map[string]bool{}

	for _, name := range []string{ResolveCommand, ProjectDirectoryCommand, ChainNextCommand,
		ProviderCommand, HostActionCommand, ContractVersionCommand, ProjectEnvironmentCommand} {
		commands[strings.TrimPrefix(name, "__")] = true
	}

	found := map[string]string{}

	for _, root := range []string{"../../internal", "../../legacy/src", "../../legacy/lib", "../../legacy/plugins"} {
		err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || strings.HasSuffix(path, "_test.go") ||
				strings.HasSuffix(path, ".bats") ||
				strings.HasSuffix(path, "contract.go") {
				return err
			}

			data, err := os.ReadFile(path)

			if err != nil {
				return err
			}

			for _, name := range pattern.FindAllString(string(data), -1) {
				found[name] = path
			}

			return nil
		})

		if err != nil {
			t.Fatal(err)
		}
	}

	for name, path := range found {
		if _, listed := bridgeEnvironment[name]; !listed && !commands[name] {
			t.Errorf("%s (used in %s) is not listed in bridgeEnvironment", name, path)
		}
	}
}

func TestBashExpectsThisContractVersion(t *testing.T) {
	data, err := os.ReadFile("../../legacy/src/taito")

	if err != nil {
		t.Fatal(err)
	}

	if want := "taito_go_contract_version=" + ContractVersion + "\n"; !strings.Contains(
		string(data),
		want,
	) {
		t.Fatalf("legacy/src/taito does not set %q", strings.TrimSpace(want))
	}
}
