package bridge

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// The zone keeps its own Helm charts in ./helm, one chart per directory.
const zoneHelmDirectory = "helm"

var valuesReference = regexp.MustCompile(`\$\{([^}]+)\}`)

// zoneCharts lists the entries of ./helm in name order.
func zoneCharts() ([]string, bool, error) {
	entries, err := os.ReadDir(zoneHelmDirectory)

	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, err
	}

	charts := make([]string, 0, len(entries))

	for _, entry := range entries {
		charts = append(charts, entry.Name())
	}

	return charts, true, nil
}

// zoneInstallCharts installs the confirmed zone Helm charts in the
// taito-zone namespace. ${NAME} references in values.yaml are replaced with
// settings, and with nothing when a setting is unset.
func (step nativeStep) zoneInstallCharts() error {
	charts, found, err := zoneCharts()

	if err != nil {
		return err
	}

	if !found {
		step.println("Nothing to install. No custom Helm charts located in './helm'.")
		return nil
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	for _, chart := range charts {
		if !step.confirmed("Install helm chart "+chart+" on Kubernetes", defaultYes) {
			continue
		}

		step.println("- Deploying chart " + chart + " using Helm")

		if err := step.installZoneChart(chart); err != nil {
			return err
		}
	}

	return nil
}

func (step nativeStep) installZoneChart(chart string) error {
	directory := filepath.Join(zoneHelmDirectory, chart)
	values := filepath.Join(directory, "values.yaml")
	rendered := filepath.Join(directory, "values-tmp.yaml")
	_ = os.Remove(rendered)

	defer os.Remove(rendered)

	var options []string

	if data, err := os.ReadFile(values); err == nil {
		substituted := valuesReference.ReplaceAllStringFunc(
			string(data),
			func(reference string) string {
				return step.getenv(valuesReference.FindStringSubmatch(reference)[1])
			},
		)

		if err := os.WriteFile(rendered, []byte(substituted), 0o600); err != nil {
			return err
		}

		options = []string{"-f", "./" + rendered}
	}

	chartPath := "./" + directory

	if err := step.run(process.New("", "helm", "dependency", "update", chartPath)); err != nil {
		return err
	}

	upgrade := process.New("", "helm", "upgrade")

	// --debug prints the values, which have the secrets substituted in.
	if step.getenv("taito_debug") == "true" {
		upgrade = upgrade.With("--debug")
	}

	upgrade = upgrade.With("--install", "--namespace", "taito-zone").
		With(options...).
		With(chart, chartPath)

	return step.run(upgrade)
}

// zoneDeleteCharts deletes the confirmed zone Helm releases.
func (step nativeStep) zoneDeleteCharts() error {
	charts, found, err := zoneCharts()

	if err != nil || !found {
		return err
	}

	if err := step.useKubeContext(); err != nil {
		return err
	}

	for _, chart := range charts {
		if !step.confirmed("Delete helm chart "+chart+" from Kubernetes", defaultYes) {
			continue
		}

		step.println("- Deleting chart " + chart + " using Helm")

		if err := step.run(process.New("", "helm", "delete", chart)); err != nil {
			return err
		}
	}

	return nil
}

func (step nativeStep) zoneListCharts() error {
	if err := step.useKubeContext(); err != nil {
		return err
	}

	return step.run(process.New("", "helm", "list"))
}
