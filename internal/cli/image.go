package cli

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/ops"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// A registry that cannot be asked is asked again: skipping a build or
// refusing a deployment on a wrong answer would both do harm.
const imageAttempts = 3

// imageUnknownStatus is the exit status of image exists when the
// registry did not tell whether it has the image.
const imageUnknownStatus = 3

// imageRetryPause is the pause between the attempts; tests shorten it.
var imageRetryPause = 2 * time.Second

const (
	imageTagHelp = "the tag of the image, such as the commit of the build"
	imageRefHelp = "The reference of an image is its repository and the tag: images.TARGET.repository with\n" +
		"--image-tag."
)

func (app *App) imageCommand() *cobra.Command {
	return app.group(
		"image",
		"Build, look up or promote a configured container image",
		app.imageBake(),
		app.imageExists(),
		app.imagePromote(),
		app.command(spec{
			use:   "load FILE [FILE ...]",
			short: "Load image archives into the local Docker engine",
			long: "Load loads image archives, such as ones that docker save wrote, into the local Docker engine with\n" +
				"docker load. The paths are relative to the project root.",
			example: examples(
				rootName + " image load dist/app.tar dist/worker.tar",
			),
			args: cobra.MinimumNArgs(1),
			steps: func(_ *cobra.Command, args []string, config project.Effective) ([]process.Command, error) {
				return image.LoadArchives(config.Directory, args)
			},
		}),
	)
}

func (app *App) imageBake() *cobra.Command {
	var (
		options      ops.BakeOptions
		unlessExists bool
	)

	return app.command(spec{
		use:   "bake TARGET",
		short: "Build an image with Docker Bake",
		long: "Bake builds an image with docker buildx bake: the bakeTarget of its bakeFile, which may be a\n" +
			"group of the file, with its builder when it sets one. The Bake file decides the tags.\n\n" +
			"The Bake file gets the variables section of the project and the TAITO_* values in the\n" +
			"environment. Docker Bake reads one only for a variable that the file declares, as in\n" +
			"variable \"IMAGE_REGISTRY\" {}. A variable of the project wins over one of the same name\n" +
			"in the environment of the shell.\n\n" +
			"Options:\n\n" +
			"  - --image-tag passes a tag in the variable that imageTagVariable of the image names, such as\n" +
			"    TAG, and bake refuses a file that does not declare it. An image with a repository gets its\n" +
			"    whole reference too, such as TAITO_IMAGE_SERVER for the image server.\n" +
			"  - --push pushes what the build produced. Without it, the Bake file decides.\n" +
			"  - --unless-exists builds nothing when the registry already has the image with the tag, so\n" +
			"    that a rerun of a pipeline does not replace an image that was tested. It needs --image-tag\n" +
			"    and a repository.",
		example: examples(
			rootName+" image bake app",
			"# Build and push the image of a commit, unless the registry has it",
			rootName+" image bake --image-tag \"$GITHUB_SHA\" --push --unless-exists app",
			"# Print the docker buildx bake command",
			rootName+" image bake --plan app",
		),
		args:    cobra.ExactArgs(1),
		targets: imageTargets,
		plan:    true,
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(&options.ImageTag, "image-tag", "",
				"pass an image tag in the Bake variable that imageTagVariable names")
			flags.BoolVar(&options.Push, "push", false, "push what the build produced")
			flags.BoolVar(&unlessExists, "unless-exists", false,
				"build nothing when the registry has the image with the tag")
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			step, err := ops.ImageBake(config, args[0], options)

			if err != nil {
				return err
			}

			if !unlessExists {
				return app.execute(cmd.Context(), config, []process.Command{step})
			}

			reference, err := ops.ImageReference(config, args[0], options.ImageTag)

			if err != nil {
				return fmt.Errorf("--unless-exists: %w", err)
			}

			if app.plan {
				return app.execute(
					cmd.Context(),
					config,
					[]process.Command{ops.ImageInspect(config, reference), step},
				)
			}

			exists, err := app.imageInRegistry(cmd.Context(), config, reference)

			if err != nil {
				return err
			}

			if exists {
				return ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
					"Built nothing: the registry has %s.", reference,
				)))
			}

			return app.execute(cmd.Context(), config, []process.Command{step})
		},
	})
}

// imageLookup is the result of image exists.
type imageLookup struct {
	Reference string `json:"reference"`
	Exists    bool   `json:"exists"`
}

func (app *App) imageExists() *cobra.Command {
	var imageTag string

	return app.command(spec{
		use:   "exists TARGET",
		short: "Tell whether the registry has an image with a tag",
		long: "Exists asks the registry whether it has an image with a tag, with docker buildx imagetools\n" +
			"inspect, and pulls nothing. " + imageRefHelp + "\n\n" +
			"The exit status is 0 when the image exists and 1 when it does not, so a pipeline can require\n" +
			"an image before it deploys it. A registry that refuses or does not answer is asked three\n" +
			"times, and then the status is 3, as it is for an image without a repository or a tag: only\n" +
			"the answer of the registry is taken as a missing image.",
		example: examples(
			"# Deploy to production only what was released",
			rootName+" image exists --env prod --image-tag \"$GITHUB_SHA\" server",
			"# Print the docker command",
			rootName+" image exists --image-tag 1.4.2 --plan server",
		),
		args:    cobra.ExactArgs(1),
		targets: imageTargets,
		plan:    true,
		json:    true,
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(&imageTag, "image-tag", "", imageTagHelp)
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			// Only the answer of the registry gives the status 1: a pipeline
			// builds or stops on it.
			unknown := func(err error) error {
				fmt.Fprintf(app.Stderr, "%s: %v\n", rootName, err)

				return process.ExitStatus(imageUnknownStatus)
			}

			reference, err := ops.ImageReference(config, args[0], imageTag)

			if err != nil {
				return unknown(err)
			}

			if app.plan {
				return app.execute(
					cmd.Context(),
					config,
					[]process.Command{ops.ImageInspect(config, reference)},
				)
			}

			exists, err := app.imageInRegistry(cmd.Context(), config, reference)

			switch {
			case err == nil:
			case process.IsInterrupted(cmd.Context(), err):
				return err
			default:
				return unknown(err)
			}

			err = app.writeValue(imageLookup{reference, exists}, func(out io.Writer) error {
				if exists {
					return ui.Write(out, ui.Text(reference+" exists."))
				}

				return ui.Write(out, ui.Text(reference+" does not exist."))
			})

			if err != nil || exists {
				return err
			}

			return process.ExitStatus(1)
		},
	})
}

func (app *App) imagePromote() *cobra.Command {
	var (
		imageTag     string
		all          bool
		unlessExists bool
	)

	return app.command(spec{
		use:   "promote [TARGET]",
		short: "Copy a built image to its release reference",
		long: "Promote copies the image at promote.from to promote.to with docker buildx imagetools create,\n" +
			"without pulling or rebuilding it, such as to release an image that passed its tests. It changes\n" +
			"the registry and does not ask for confirmation.\n\n" +
			"Both references may use ${image.repository}, the repository of the image, and ${image.tag},\n" +
			"the tag of --image-tag, as in ${image.repository}:${image.tag}-untested.\n\n" +
			"Options:\n\n" +
			"  - --image-tag gives the tag of ${image.tag}.\n" +
			"  - --all promotes every image that has a promote section, in the order of their names. With\n" +
			"    --image-tag it leaves out a promotion that does not use ${image.tag}.\n" +
			"  - --unless-exists leaves a destination that exists as it is, for a registry with immutable\n" +
			"    tags and for a rerun of a pipeline.",
		example: examples(
			rootName+" image promote --env prod app",
			"# Release the images that a commit built, once its tests passed",
			rootName+" image promote --env dev --image-tag \"$GITHUB_SHA\" --all --unless-exists",
			"# Print the docker buildx imagetools command",
			rootName+" image promote --env prod --plan app",
		),
		args:    cobra.MaximumNArgs(1),
		targets: imageTargets,
		plan:    true,
		// Promote changes a registry; bake builds locally.
		remote: true,
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(&imageTag, "image-tag", "", imageTagHelp+", for ${image.tag}")
			flags.BoolVar(&all, "all", false, "promote every image that has a promote section")
			flags.BoolVar(&unlessExists, "unless-exists", false,
				"leave a destination that exists as it is")
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			var names []string

			switch {
			case all && len(args) > 0:
				return usageErrorf(cmd, "give a target or --all, not both")
			case all:
				if names = ops.PromotedImages(config); len(names) == 0 {
					return fmt.Errorf("no image of %s has a promote section", config.Path)
				}
			case len(args) == 0:
				return usageErrorf(cmd, "give the image to promote, or --all")
			default:
				names = args
			}

			promotions := make([]ops.ImagePromotion, 0, len(names))

			for _, name := range names {
				promotion, err := ops.ImagePromote(config, name, imageTag)

				if err != nil {
					return err
				}

				// A promotion with fixed references is not that of the tag:
				// it would copy whatever its source points to now.
				switch {
				case imageTag == "" || promotion.Tagged:
				case all:
					if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
						"Left out %s: its promotion does not use %s.",
						name,
						project.ImageTagVariable,
					))); err != nil {
						return err
					}

					continue
				default:
					return fmt.Errorf(
						"images.%s.promote does not use %s, so --image-tag would have no effect; "+
							"leave --image-tag out to promote it",
						name,
						project.ImageTagVariable,
					)
				}

				promotions = append(promotions, promotion)
			}

			return app.promoteImages(cmd.Context(), config, promotions, unlessExists)
		},
	})
}

func (app *App) promoteImages(
	ctx context.Context,
	config project.Effective,
	promotions []ops.ImagePromotion,
	unlessExists bool,
) error {
	var steps []process.Command

	for _, promotion := range promotions {
		step, err := promotion.Command(config)

		if err != nil {
			return err
		}

		switch {
		case !unlessExists:
		case app.plan:
			steps = append(steps, ops.ImageInspect(config, promotion.To))
		default:
			exists, err := app.imageInRegistry(ctx, config, promotion.To)

			if err != nil {
				return err
			}

			if exists {
				if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
					"Left %s as it is: it exists.", promotion.To,
				))); err != nil {
					return err
				}

				continue
			}
		}

		steps = append(steps, step)
	}

	if len(steps) == 0 {
		return nil
	}

	return app.execute(ctx, config, steps)
}

// imageInRegistry tells whether the registry has the image at reference.
// Only the answer that the image is missing counts as missing: any other
// failure is tried again, and then fails.
func (app *App) imageInRegistry(
	ctx context.Context,
	config project.Effective,
	reference string,
) (bool, error) {
	command := ops.ImageInspect(config, reference)

	for attempt := 1; ; attempt++ {
		var stderr bytes.Buffer

		_, err := app.Runner.Output(ctx, command, &stderr)

		switch {
		case err == nil:
			return true, nil
		case process.IsInterrupted(ctx, err):
			return false, err
		case imageMissing(stderr.String(), reference):
			return false, nil
		case attempt == imageAttempts:
			_, _ = app.Stderr.Write(stderr.Bytes())

			// Some registries refuse a repository that does not exist yet.
			return false, fmt.Errorf(
				"ask the registry for %s: %w\nIf the repository does not exist yet, create it, or "+
					"push the first image without --unless-exists",
				reference,
				err,
			)
		}

		select {
		case <-ctx.Done():
			return false, context.Cause(ctx)
		case <-time.After(imageRetryPause):
		}
	}
}

// imageMissing tells whether output, the errors of docker buildx
// imagetools inspect, is the answer of the registry that it has no image
// at reference: the line that names the reference and ends in "not found",
// or the error code of a manifest or repository that the registry does not
// know. Anything else, such as a credential helper that was not found, is
// a registry that could not be asked.
func imageMissing(output, reference string) bool {
	for _, line := range strings.Split(output, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))

		if !strings.Contains(line, strings.ToLower(reference)) {
			continue
		}

		for _, refused := range []string{"unauthorized", "denied", "forbidden"} {
			if strings.Contains(line, refused) {
				return false
			}
		}

		if strings.HasSuffix(line, ": not found") || strings.Contains(line, "manifest unknown") ||
			strings.Contains(line, "name unknown") {
			return true
		}
	}

	return false
}
