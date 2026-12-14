package cli

import (
	"errors"
	"fmt"
	"slices"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// validateExtensions checks the plugins that the project enables in any
// environment. It prints warnings and returns the errors.
func (app *App) validateExtensions(file project.File) error {
	names := slices.Clone(file.Environments())

	if !slices.Contains(names, project.LocalEnvironment) {
		names = append(names, project.LocalEnvironment)
	}

	for _, sample := range file.Samples("") {
		if sample.Name != sample.Entry {
			names = append(names, sample.Name)
		}
	}

	var configs []project.Effective

	for _, name := range names {
		config, err := file.Resolve(name)

		if err != nil {
			return err
		}

		configs = append(configs, config)
	}

	problems, err := checkGoPlugins(configs)

	if err != nil {
		return err
	}

	for _, warning := range problems.warnings {
		if _, err := fmt.Fprintln(app.Stderr, "warning: "+warning); err != nil {
			return err
		}
	}

	var errs []error

	for _, problem := range problems.errors {
		errs = append(errs, errors.New(problem))
	}

	return errors.Join(errs...)
}
