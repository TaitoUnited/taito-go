package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/git"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/secret"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// exportOptions are the options of secret export.
type exportOptions struct {
	directory string
	all       bool
}

func (app *App) secretExportCommand() *cobra.Command {
	var options exportOptions

	return app.command(spec{
		use:   "export [TARGET ...]",
		short: "Write secrets to files in a directory",
		long: "Export writes each secret that you name, or with --all every secret of the environment that has a\n" +
			"value, to a file named after the secret in the directory of --dir. It is for a job that reads\n" +
			"secrets from files, such as a CI/CD job whose Compose file mounts them.\n\n" +
			"  - The files get mode 0600 and hold the values exactly as stored.\n" +
			"  - Export creates the directory with mode 0700. It refuses one that other users can read, and\n" +
			"    one inside a Git working tree that Git does not ignore, where the files could be committed.\n" +
			"  - Nothing is written unless every secret is read. A secret that you name must have a value.\n" +
			"    --all leaves out the ones that have none, and says so.\n" +
			"  - --plan lists the secrets and their files without reading a value.\n\n" +
			"The files stay until you remove them. Remove the directory when the job is done, also when it\n" +
			"fails, such as with 'trap \"rm -rf DIR\" EXIT' in a script. For one command that needs secret\n" +
			"files, the secretFiles setting of a task writes them to a private directory and removes them\n" +
			"when the task ends.\n\n" +
			secretNameHelp + secretEnvHelp,
		args:    cobra.ArbitraryArgs,
		targets: secretTargets,
		plan:    true,
		example: examples(
			"# Write two secrets of dev to files that a CI/CD job reads",
			rootName+" secret export --env dev --dir \"$RUNNER_TEMP/secrets\" database-password api-token",
			"# Every secret of the environment that has a value",
			rootName+" secret export --env dev --dir \"$RUNNER_TEMP/secrets\" --all",
			"# List the files without reading a secret",
			rootName+" secret export --env dev --dir tmp/secrets --all --plan",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(&options.directory, "dir", "",
				"the directory of the files, which is created with mode 0700 (required)")
			flags.BoolVar(&options.all, "all", false,
				"every secret of the environment that has a value")
		},
		run: func(cmd *cobra.Command, args []string) error {
			return app.exportSecrets(cmd, args, options)
		},
	})
}

// secretExportPlan is the plan of secret export: the secrets and the files
// that it writes, never values.
type secretExportPlan struct {
	SchemaVersion int              `json:"schemaVersion"`
	ConfigPath    string           `json:"configPath"`
	Environment   string           `json:"environment,omitempty"`
	Operation     string           `json:"operation"`
	Directory     string           `json:"directory"`
	Secrets       []secretPlanItem `json:"secrets"`
}

func (app *App) exportSecrets(cmd *cobra.Command, aliases []string, options exportOptions) error {
	switch {
	case options.directory == "":
		return usageErrorf(cmd, "name the directory of the files with --dir")
	case options.all && len(aliases) > 0:
		return usageErrorf(cmd, "name the secrets to export, or pass --all, not both")
	case !options.all && len(aliases) == 0:
		return usageErrorf(
			cmd,
			"name the secrets to export, or pass --all for every secret of the environment",
		)
	}

	config, err := app.resolve()

	if err != nil {
		return err
	}

	directory, err := filepath.Abs(options.directory)

	if err != nil {
		return fmt.Errorf("resolve the directory of the secret files: %w", err)
	}

	if options.all {
		aliases = slices.Sorted(maps.Keys(config.Secrets))
	} else if aliases, err = ops.SecretNames(config, aliases); err != nil {
		return err
	}

	files := map[string]string{}

	for _, alias := range aliases {
		if err := ops.CheckSecret(config, alias); err != nil {
			// With --all, a secret that the environment cannot reach, such
			// as one that local inherits, is left out.
			if options.all {
				writeNote(app.Stderr, ui.Warn, "left out secret %q: %v", alias, err)
				continue
			}

			return err
		}

		files[alias] = alias
	}

	if app.plan {
		plan := secretExportPlan{
			SchemaVersion: 1,
			ConfigPath:    config.Path,
			Environment:   config.Environment,
			Operation:     "export",
			Directory:     directory,
		}

		for _, name := range slices.Sorted(maps.Keys(files)) {
			plan.Secrets = append(plan.Secrets, secretPlanItem{
				Secret: files[name],
				Store:  config.Secrets[files[name]].Store(),
				File:   filepath.Join(directory, name),
			})
		}

		return app.write(plan, func(out io.Writer) error {
			text := newReport(out)
			text.line("# Configuration", plan.ConfigPath)
			text.line("# Environment", plan.Environment)
			text.line("# Export", "these secrets to files of mode 0600 in "+directory)

			if err := text.flush(); err != nil {
				return err
			}

			table := &ui.Table{Indent: "  ", Tones: []ui.Tone{ui.Accent}}

			for _, entry := range plan.Secrets {
				table.Row(entry.Secret, entry.Store, entry.File)
			}

			return ui.Write(out, table)
		})
	}

	if err := app.checkSecretDirectory(
		cmd.Context(), directory, slices.Sorted(maps.Keys(files)),
	); err != nil {
		return err
	}

	written, err := app.writeSecretFiles(
		cmd.Context(), config, directory, files, options.all, true,
	)

	if err != nil {
		return err
	}

	// With --all the directory holds the secrets of this environment, and
	// no file of an earlier export of another: prod-token does not stay
	// beside the secrets of dev.
	if options.all {
		if err := app.removeEarlierExports(directory, written); err != nil {
			return err
		}
	}

	if len(written) == 0 {
		return ui.Write(app.Stderr, ui.Text("No secret has a value; nothing to export."))
	}

	return ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
		"Wrote %s to %s. Remove the directory when you are done: rm -rf %s",
		countNoun(len(written), "secret"),
		directory,
		directory,
	)))
}

// removeEarlierExports removes the files of directory that an earlier
// export wrote and that are not among written, the files of this one, and
// names them on stderr. Only the files of the manifest are removed.
func (app *App) removeEarlierExports(directory string, written []string) error {
	var removed []string

	for _, name := range exportedFiles(directory) {
		if slices.Contains(written, name) || name == exportManifest ||
			!filepath.IsLocal(name) {
			continue
		}

		if err := os.Remove(filepath.Join(directory, name)); err != nil {
			if os.IsNotExist(err) {
				continue
			}

			return fmt.Errorf("remove the file %s of an earlier export: %w", name, err)
		}

		removed = append(removed, name)
	}

	if len(removed) == 0 {
		return nil
	}

	if err := recordExportedFiles(directory, nil, written); err != nil {
		return err
	}

	return ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
		"Removed %s of an earlier export that this environment does not have: %s.",
		countNoun(len(removed), "file"),
		strings.Join(removed, ", "),
	)))
}

// countNoun is count with noun, in the plural unless count is one.
func countNoun(count int, noun string) string {
	if count == 1 {
		return fmt.Sprintf("%d %s", count, noun)
	}

	return fmt.Sprintf("%d %ss", count, noun)
}

// checkSecretDirectory refuses a directory for the secret files with the
// names that Git would commit, or that other users can read. A directory that does not
// exist is checked by the nearest directory above it that does.
func (app *App) checkSecretDirectory(
	ctx context.Context,
	directory string,
	names []string,
) error {
	info, err := os.Lstat(directory)

	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("inspect the directory of the secret files: %w", err)
	case !info.IsDir():
		return fmt.Errorf("%s is not a directory; name a directory for the secret files", directory)
	case info.Mode().Perm()&0o077 != 0:
		return fmt.Errorf(
			"%s is open to other users (mode %04o); run chmod 700 on it, or name a directory that does not exist yet",
			directory,
			info.Mode().Perm(),
		)
	}

	existing := directory

	for {
		if _, err := os.Stat(existing); err == nil || filepath.Dir(existing) == existing {
			break
		}

		existing = filepath.Dir(existing)
	}

	repository := git.Repository{Directory: existing, Runner: app.Runner}

	// Git tells for each file that is written: a pattern may ignore one
	// name in the directory and not another.
	for _, name := range names {
		ignored, known := repository.Ignored(ctx, filepath.Join(directory, name))

		switch {
		case known && ignored:
			continue
		case known:
			return fmt.Errorf(
				"%s is in a Git working tree, and Git does not ignore %s in it, so the secret file could be committed; "+
					"add the directory to .gitignore, or name one outside the repository, such as one that mktemp -d makes",
				directory,
				name,
			)
		case repository.InWorkTree(ctx):
			return fmt.Errorf(
				"%s is in a Git working tree, and Git could not tell whether it ignores %s; "+
					"name a directory outside the repository, such as one that mktemp -d makes",
				directory,
				name,
			)
		}
	}

	return nil
}

// writeSecretFiles reads the secrets of files, which maps file names to
// secret names, from their stores and writes each to its file in
// directory, with mode 0600, in a directory of mode 0700. It reads every
// secret before it writes the first. With skipMissing, a secret without a
// value is left out with a note, and otherwise fails. With record it
// keeps the list of the files that exports wrote in the directory, by
// which a later export knows the files that it may remove. It returns
// the names of the files that it wrote.
func (app *App) writeSecretFiles(
	ctx context.Context,
	config project.Effective,
	directory string,
	files map[string]string,
	skipMissing, record bool,
) ([]string, error) {
	providers := app.providers()

	var missing []string

	names := slices.Sorted(maps.Keys(files))
	values := make(map[string][]byte, len(files))
	byAlias := map[string][]byte{}

	for _, name := range names {
		alias := files[name]

		if value, read := byAlias[alias]; read {
			values[name] = value
			continue
		}

		if skipMissing {
			_, found, err := providers.FindSecret(ctx, config, alias)

			if err != nil {
				return nil, err
			}

			if !found {
				missing = append(missing, name)
				continue
			}
		}

		value, err := providers.ReadSecret(ctx, config, alias)

		if err != nil {
			return nil, err
		}

		byAlias[alias], values[name] = value, value
	}

	// Every secret is read: from here on files change. A secret without a
	// value must not leave the file of an earlier export, such as that of
	// another environment, in its place. Only a file that an export wrote
	// is removed; another file of that name is not Taito's to remove.
	owned := exportedFiles(directory)

	for _, name := range missing {
		stale := filepath.Join(directory, name)

		if _, err := os.Lstat(stale); err == nil && !slices.Contains(owned, name) {
			return nil, fmt.Errorf(
				"secret %q has no value, and %s exists and is not a file of an earlier export: "+
					"remove it, or name another directory",
				files[name], stale,
			)
		}
	}

	for _, name := range missing {
		note := fmt.Sprintf("Left out secret %q, which has no value.", files[name])
		stale := filepath.Join(directory, name)

		if _, err := os.Lstat(stale); err == nil {
			if err := os.Remove(stale); err != nil {
				return nil, fmt.Errorf(
					"remove the earlier file of secret %q: %w", files[name], err)
			}

			note = fmt.Sprintf(
				"Left out secret %q, which has no value, and removed its earlier file %s.",
				files[name], stale,
			)
		}

		if err := ui.Write(app.Stderr, ui.Text(note)); err != nil {
			return nil, err
		}
	}

	if len(values) == 0 {
		// The manifest must not keep the names of the files removed
		// above: a file that a person later writes under one of them
		// would count as a file of an export.
		if record && len(owned) > 0 {
			return nil, recordExportedFiles(directory, owned, nil)
		}

		return nil, nil
	}

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create the directory of the secret files: %w", err)
	}

	var written []string

	for _, name := range names {
		value, read := values[name]

		if !read {
			continue
		}

		if err := secret.WriteFile(directory, name, func(file io.Writer) error {
			_, err := file.Write(value)
			return err
		}); err != nil {
			return written, err
		}

		written = append(written, name)
	}

	if record {
		if err := recordExportedFiles(directory, owned, written); err != nil {
			return written, err
		}
	}

	return written, nil
}

// exportManifest is the file in a directory of exported secrets that
// lists the files which an export wrote there, one name on a line.
const exportManifest = ".taito-export"

// exportedFiles returns the names that the manifest of directory lists.
func exportedFiles(directory string) []string {
	data, err := os.ReadFile(filepath.Join(directory, exportManifest))

	if err != nil {
		return nil
	}

	return strings.Fields(string(data))
}

// recordExportedFiles writes the manifest of directory: the names that it
// listed and that still exist, and the names written now.
func recordExportedFiles(directory string, before, written []string) error {
	names := slices.Clone(written)

	for _, name := range before {
		if _, err := os.Lstat(filepath.Join(directory, name)); err == nil {
			names = append(names, name)
		}
	}

	slices.Sort(names)
	names = slices.Compact(names)

	return secret.WriteFile(directory, exportManifest, func(file io.Writer) error {
		_, err := io.WriteString(file, strings.Join(names, "\n")+"\n")
		return err
	})
}
