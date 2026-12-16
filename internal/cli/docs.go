package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/docgen"
)

// docsCommand generates the reference of the docs site. It is hidden: make
// docs runs it, and a test checks that the committed pages are current.
func (app *App) docsCommand() *cobra.Command {
	var directory, file, all string
	var plugin bool

	cmd := app.group("docs", "Generate the reference documentation",
		app.command(spec{
			use:   "reference",
			short: "Write the CLI and taito.yaml reference pages",
			long:  "Reference writes cli/*.mdx and config/*.mdx under the output directory and removes their other .mdx files.",
			example: examples(
				rootName + " docs reference --out docs/src/content/docs/reference",
			),
			args: cobra.NoArgs,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&directory, "out", "", "the reference directory of the docs site")
			},
			run: func(cmd *cobra.Command, _ []string) error {
				if directory == "" {
					return usageErrorf(cmd, "specify the reference directory with --out")
				}

				return docgen.WriteReference(cmd.Root(), directory)
			},
		}),
		app.command(spec{
			use:   "schema",
			short: "Write the JSON Schema of taito.yaml or taito-plugin.yaml",
			example: examples(
				rootName+" docs schema --out docs/public/schema/taito.schema.json",
				rootName+" docs schema --plugin --out docs/public/schema/taito-plugin.schema.json",
			),
			args: cobra.NoArgs,
			flags: func(flags *pflag.FlagSet) {
				flags.StringVar(&file, "out", "", "the file to write (default: stdout)")
				flags.BoolVar(&plugin, "plugin", false, "write the schema of plugin manifests")
				flags.StringVar(&all, "all", "", "write every schema into this directory instead")
			},
			run: func(*cobra.Command, []string) error {
				if all != "" {
					schemas, err := docgen.SchemaFiles()

					if err != nil {
						return err
					}

					for name, schema := range schemas {
						if err := os.WriteFile(
							filepath.Join(all, name),
							schema,
							0o644,
						); err != nil {
							return fmt.Errorf("write schema: %w", err)
						}
					}

					return nil
				}

				schema, err := docgen.Schema(plugin)

				if err != nil {
					return err
				}

				if file == "" {
					_, err = app.Stdout.Write(schema)
					return err
				}

				if err := os.WriteFile(file, schema, 0o644); err != nil {
					return fmt.Errorf("write schema: %w", err)
				}

				return nil
			},
		}),
	)
	cmd.Hidden = true

	return cmd
}
