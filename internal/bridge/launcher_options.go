package bridge

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// launcherOption is an option of the taito launchers with its value, if
// it takes one.
type launcherOption struct {
	name, value string
}

// valueOptions are the launcher options that take a value.
var valueOptions = []string{"-m", "--mount", "-o", "--organization", "-p", "--project"}

// splitLauncherArgs separates the launcher options from the command. The
// first word that is not an option starts the command, and everything
// after it belongs to the command, options too. A word for which keyword
// reports true is a launcher option despite having no dash, such as the
// upgrade of the host launcher; keyword may be nil.
func splitLauncherArgs(
	args []string,
	keyword func(string) bool,
) (options []launcherOption, command []string) {
	for index := 0; index < len(args); index++ {
		key := args[index]

		switch {
		case slices.Contains(valueOptions, key):
			option := launcherOption{name: key}

			if index+1 < len(args) {
				index++
				option.value = args[index]
			}

			options = append(options, option)
		case strings.HasPrefix(key, "-") || keyword != nil && keyword(key):
			options = append(options, launcherOption{name: key})
		default:
			return options, args[index:]
		}
	}

	return options, nil
}

// misplacedPlan returns an error when --plan comes after the command
// address and before any "--". Taito CLI 1.x passed every word after the
// address on to the command, so such a --plan would not stop the command
// from running for real.
func misplacedPlan(command []string) error {
	for index, word := range command {
		switch {
		case word == "--":
			return nil
		case word == "--plan" || strings.HasPrefix(word, "--plan="):
			corrected := slices.Concat(
				[]string{commandName(), word},
				command[:index],
				command[index+1:],
			)

			return fmt.Errorf(
				"--plan must come before the command, or it would run for real; use:\n  %s",
				process.QuoteArgs(corrected),
			)
		}
	}

	return nil
}

// goExecutable returns the path of this taito-go binary with symbolic
// links resolved.
func goExecutable() (string, error) {
	executable, err := os.Executable()

	if err != nil {
		return "", fmt.Errorf("find Go executable: %w", err)
	}

	executable, err = filepath.EvalSymlinks(executable)

	if err != nil {
		return "", fmt.Errorf("resolve Go executable: %w", err)
	}

	return executable, nil
}

// chainPlanner returns the taito-go binary that Bash handlers call back:
// TAITO_GO_CHAIN_PLANNER, or this binary, resolved like goExecutable.
func chainPlanner() (string, error) {
	if planner := os.Getenv("TAITO_GO_CHAIN_PLANNER"); planner != "" {
		return planner, nil
	}

	return goExecutable()
}
