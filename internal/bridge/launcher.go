package bridge

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// LaunchContainer replaces this process with the Bash container launcher,
// which calls this binary back as TAITO_GO_CHAIN_PLANNER.
func LaunchContainer(launcher string, args []string) error {
	if err := checkLauncher(launcher); err != nil {
		return err
	}

	environment := os.Environ()

	if os.Getenv("TAITO_GO_CHAIN_PLANNER") == "" {
		planner, err := chainPlanner()

		if err != nil {
			return err
		}

		environment = append(environment, "TAITO_GO_CHAIN_PLANNER="+planner)
	}

	argv := append([]string{launcher}, args...)

	if err := syscall.Exec(launcher, argv, environment); err != nil {
		return fmt.Errorf("start Bash container runner: %w", err)
	}

	return nil
}

// FindLegacyRoot returns the checkout or bundle whose legacy/ directory has
// the compatibility runtime: TAITO_LEGACY_ROOT, which may also name the
// legacy/ directory itself, or the parent of the directory of this binary.
func FindLegacyRoot() (string, error) {
	if root := os.Getenv("TAITO_LEGACY_ROOT"); root != "" {
		root, err := filepath.Abs(root)

		if err != nil {
			return "", fmt.Errorf("resolve TAITO_LEGACY_ROOT: %w", err)
		}

		if filepath.Base(root) == "legacy" && checkLauncher(LegacyRuntime(root)) != nil {
			root = filepath.Dir(root)
		}

		if err := checkLauncher(LegacyRuntime(root)); err != nil {
			return "", fmt.Errorf("TAITO_LEGACY_ROOT: %w", err)
		}

		return root, nil
	}

	executable, err := goExecutable()

	if err != nil {
		return "", err
	}

	return rootBesideBinary(executable)
}

func rootBesideBinary(executable string) (string, error) {
	root := filepath.Dir(filepath.Dir(executable))

	if err := checkLauncher(LegacyRuntime(root)); err != nil {
		return "", fmt.Errorf(
			"%w (build the preview under bin/ or set TAITO_LEGACY_ROOT to the checkout)",
			err,
		)
	}

	return root, nil
}

// LegacyRuntime returns the compatibility runtime of a checkout.
func LegacyRuntime(root string) string {
	return filepath.Join(root, "legacy", "src", "taito")
}

func checkLauncher(path string) error {
	info, err := os.Stat(path)

	if err != nil {
		return fmt.Errorf("find the compatibility runtime: %w", err)
	}

	if !info.Mode().IsRegular() || info.Mode().Perm()&0o111 == 0 {
		return fmt.Errorf("expected an executable compatibility runtime at %q", path)
	}

	if executable, err := goExecutable(); err == nil {
		if current, err := os.Stat(executable); err == nil && os.SameFile(info, current) {
			return fmt.Errorf("the compatibility runtime at %q points to the Go executable", path)
		}
	}

	return nil
}
