package helm

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Release runs helm for the releases of one Kubernetes context and
// namespace.
type Release struct {
	Context   string
	Namespace string
	Directory string
	// Debug adds --debug to the release commands.
	Debug bool
}

func (release Release) helm() process.Tool {
	return process.Tool{Name: "helm", Directory: release.Directory}
}

// scoped is helm in the kube context and namespace of the release. Every
// release command gets its scope from here.
func (release Release) scoped() process.Tool {
	helm := release.helm().With("--kube-context", release.Context, "--namespace", release.Namespace)

	if release.Debug {
		helm = helm.With("--debug")
	}

	return helm
}

// releaseArgs is the number of arguments of the release operations.
var releaseArgs = map[string]int{
	"history":   1,
	"list":      0,
	"rollback":  2,
	"status":    1,
	"uninstall": 1,
}

// UninstallIfPresent uninstalls the release name, and succeeds when it is
// not installed, as a workflow step that removes a deployment does: after
// environment down, environment destroy runs it again.
func (release Release) UninstallIfPresent(name string) ([]process.Command, error) {
	if _, err := release.Commands("uninstall", []string{name}); err != nil {
		return nil, err
	}

	return []process.Command{
		release.scoped().Command("uninstall", "--ignore-not-found", name),
	}, nil
}

func (release Release) Commands(operation string, args []string) ([]process.Command, error) {
	if release.Context == "" || release.Namespace == "" {
		return nil, errors.New(
			"configure a Kubernetes context and namespace for Helm release commands",
		)
	}

	if wantArgs, ok := releaseArgs[operation]; ok {
		if len(args) != wantArgs {
			return nil, fmt.Errorf("invalid Helm %s arguments", operation)
		}

		return []process.Command{
			release.scoped().Command(append([]string{operation}, args...)...),
		}, nil
	}

	if operation != "upgrade" {
		return nil, fmt.Errorf("unknown Helm release command %q", operation)
	}

	if len(args) < 2 {
		return nil, errors.New("specify a release and chart for Helm upgrade")
	}

	chart := args[len(args)-1]
	dryRun := slices.ContainsFunc(
		args,
		func(arg string) bool { return strings.HasPrefix(arg, "--dry-run") },
	)
	commands, err := release.dependencies(chart, dryRun)

	if err != nil {
		return nil, err
	}

	return append(commands, release.scoped().Command(append([]string{operation}, args...)...)), nil
}

// dependencies returns the commands that fetch the chart's dependencies.
// Charts without dependencies need none. With a Chart.lock, "dependency
// build" installs the locked versions without rewriting the lock. Without
// one, "dependency update" resolves and writes it, except in a dry run,
// which then relies on the charts/ directory as it is. A dry run also
// leaves the build out when charts/ has every locked version already, so
// that it writes nothing; when one is missing, the render needs it and the
// build downloads it. Both refresh the repository indexes themselves.
func (release Release) dependencies(chart string, dryRun bool) ([]process.Command, error) {
	directory := chart

	if !filepath.IsAbs(directory) {
		directory = filepath.Join(release.Directory, directory)
	}

	data, err := os.ReadFile(filepath.Join(directory, "Chart.yaml"))

	if errors.Is(err, os.ErrNotExist) {
		// Let helm report a missing or packaged chart.
		return nil, nil
	}

	if err != nil {
		return nil, fmt.Errorf("read Helm chart: %w", err)
	}

	var metadata struct {
		Dependencies []yaml.Node `yaml:"dependencies"`
	}

	if err := yaml.Unmarshal(data, &metadata); err != nil {
		return nil, fmt.Errorf("read %s: %w", filepath.Join(directory, "Chart.yaml"), err)
	}

	if len(metadata.Dependencies) == 0 {
		return nil, nil
	}

	helm := release.helm()

	switch _, err := os.Stat(filepath.Join(directory, "Chart.lock")); {
	case err == nil:
		if dryRun && dependenciesPresent(directory) {
			return nil, nil
		}

		return []process.Command{helm.Command("dependency", "build", chart)}, nil
	case !errors.Is(err, os.ErrNotExist):
		return nil, fmt.Errorf("inspect Helm chart lock: %w", err)
	case dryRun:
		return nil, nil
	default:
		return []process.Command{helm.Command("dependency", "update", chart)}, nil
	}
}

// dependenciesPresent tells whether charts/ of the chart in directory has
// the archive of every dependency of its Chart.lock. A dependency of a
// local directory (file://) is never present: its archive may be older
// than the directory.
func dependenciesPresent(directory string) bool {
	data, err := os.ReadFile(filepath.Join(directory, "Chart.lock"))

	if err != nil {
		return false
	}

	var lock struct {
		Dependencies []struct {
			Name       string `yaml:"name"`
			Version    string `yaml:"version"`
			Repository string `yaml:"repository"`
		} `yaml:"dependencies"`
	}

	if err := yaml.Unmarshal(data, &lock); err != nil || len(lock.Dependencies) == 0 {
		return false
	}

	for _, dependency := range lock.Dependencies {
		archive := filepath.Join(
			directory,
			"charts",
			dependency.Name+"-"+dependency.Version+".tgz",
		)

		if strings.HasPrefix(dependency.Repository, "file:") || dependency.Name == "" ||
			filepath.Base(archive) != dependency.Name+"-"+dependency.Version+".tgz" {
			return false
		}

		if info, err := os.Stat(archive); err != nil || !info.Mode().IsRegular() {
			return false
		}
	}

	return true
}
