package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/selfupdate"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// What the upgrade command asks its surroundings, which tests replace.
var (
	// executablePath returns the path of the running binary.
	executablePath = os.Executable
	// releaseClient returns the client that downloads releases.
	releaseClient = selfupdate.NewClient
)

func (app *App) upgradeCommand() *cobra.Command {
	var check, preview bool

	return app.command(spec{
		use:   "upgrade [VERSION]",
		short: "Upgrade " + rootName + " to another release",
		args:  cobra.MaximumNArgs(1),
		long: "Upgrade installs the latest release of Taito Go, or the release VERSION, and makes it the\n" +
			rootName + " on PATH. It downloads the archive of this computer and the checksum file of the\n" +
			"release, checks the archive against it, extracts it next to the release that runs, and runs\n" +
			"the activate script of the new release, which points the " + rootName + " link at it. Nothing is\n" +
			"installed unless the checksum matches.\n\n" +
			"The releases that were installed before stay where they are. Name one as VERSION to go back to\n" +
			"it, which downloads nothing. While Taito Go has no release that is not a preview, the latest\n" +
			"release is the newest preview; afterwards --preview selects the newest preview.\n\n" +
			"--check tells whether another release is available, and changes nothing.\n\n" +
			"It works for a " + rootName + " that was installed from a release archive, such as with install.sh.\n" +
			"A build of a source checkout is upgraded with git pull and make build. The upgrade needs\n" +
			"no project and no configuration.",
		example: examples(
			rootName+" upgrade",
			"# See whether a newer release exists",
			rootName+" upgrade --check",
			"# Install, or go back to, one version",
			rootName+" upgrade 1.0.0-preview.3",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.BoolVar(&check, "check", false,
				"tell whether another release is available, and install nothing")
			flags.BoolVar(&preview, "preview", false,
				"take the newest version, previews included")
		},
		run: func(cmd *cobra.Command, args []string) error {
			if check && len(args) > 0 {
				return usageErrorf(cmd, "--check takes no VERSION")
			}

			return app.upgrade(cmd.Context(), args, check, preview)
		},
	})
}

func (app *App) upgrade(ctx context.Context, args []string, check, preview bool) error {
	client, err := releaseClient()

	if err != nil {
		return err
	}

	executable, err := executablePath()

	if err != nil {
		return fmt.Errorf("find the %s that runs: %w", rootName, err)
	}

	installation, installErr := selfupdate.Installed(executable)
	current := installation.Version

	// A check needs no release to replace: a source build has a version
	// too.
	if check && installErr != nil {
		current = runtimeVersion
	} else if installErr != nil {
		return installErr
	}

	var version string

	if len(args) > 0 {
		version, err = selfupdate.ParseVersion(args[0])
	} else {
		version, err = client.Latest(ctx, preview)
	}

	if err != nil {
		return err
	}

	switch {
	case version == current && len(args) > 0:
		return ui.Write(app.Stdout, ui.Status{
			Tone: ui.Good, Text: fmt.Sprintf("Taito Go %s is installed already.", current),
		})
	case version == current:
		return ui.Write(app.Stdout, ui.Status{
			Tone: ui.Good,
			Text: fmt.Sprintf("Taito Go %s is installed, and it is the latest release.", current),
		})
	case check:
		return ui.Write(app.Stdout, ui.Status{Tone: ui.Plain, Text: fmt.Sprintf(
			"Taito Go %s is available, and %s is installed. Run '%s upgrade' to install it.",
			version, current, rootName,
		)})
	}

	bin, err := linkDirectory(executable)

	if err != nil {
		return err
	}

	bundle := installation.Existing(version)

	if bundle == "" {
		if err := ui.Write(app.Stderr, ui.Status{Tone: ui.Plain, Text: fmt.Sprintf(
			"Downloading Taito Go %s for %s from %s",
			version,
			selfupdate.Platform(),
			client.BaseURL,
		)}); err != nil {
			return err
		}

		if bundle, err = client.Download(ctx, version, installation.Root); err != nil {
			return err
		}
	}

	// The release links itself, and checks first that its binary runs.
	activate := process.New(installation.Root, filepath.Join(bundle, "activate")).With(bundle, bin)
	activate.Label = "activate"

	if err := process.Use(app.Runner).
		Run(ctx, activate, process.IO{Stderr: app.Stderr}); err != nil {
		return fmt.Errorf("activate Taito Go %s in %s: %w; %s stays at %s",
			version, bundle, err, rootName, current)
	}

	return ui.Write(app.Stdout,
		ui.Status{Tone: ui.Good, Text: fmt.Sprintf(
			"Taito Go %s is now the %s in %s. It was %s.", version, rootName, bin, current,
		)},
		ui.Paragraph{Text: fmt.Sprintf(
			"'%s version --notes' prints what changed. To go back, run '%s upgrade %s'.",
			rootName, rootName, current,
		)},
	)
}

// linkDirectory returns the directory of the link through which the
// running binary is found on PATH, which activate replaces.
func linkDirectory(executable string) (string, error) {
	resolved, err := filepath.EvalSymlinks(executable)

	if err != nil {
		return "", err
	}

	candidates := []string{executable}

	if found, err := lookPath(rootName); err == nil {
		candidates = append([]string{found}, candidates...)
	}

	for _, candidate := range candidates {
		info, err := os.Lstat(candidate)

		if err != nil || info.Mode()&os.ModeSymlink == 0 {
			continue
		}

		if target, err := filepath.EvalSymlinks(candidate); err == nil && target == resolved {
			return filepath.Dir(candidate), nil
		}
	}

	return "", fmt.Errorf(
		"the %s on PATH is not a link to the release that runs, %s, so there is no link to move: "+
			"run the activate script of a release with the directory of PATH that should have %s, "+
			"or install again with: %s",
		rootName, filepath.Dir(filepath.Dir(resolved)), rootName, selfupdate.InstallScript,
	)
}
