package image

import (
	"context"
	"fmt"

	"github.com/TaitoUnited/taito-go/internal/process"
)

type InlineBuild struct {
	Directory    string
	Context      string
	Dockerfile   string
	RuntimeStage string
	Name         string
	ImageTag     string
	StaticAssets string
	BuilderCache string
	RuntimeCache string
	PullCache    bool
	BuilderTags  []string
	RuntimeTags  []string
	// Inherited is the environment taken over from the caller, which
	// traces leave out.
	Inherited []string
	Runner    process.Runner
	Streams   process.IO
}

// Run builds the builder and runtime stages, after pulling the cache
// images when PullCache is set.
func (build InlineBuild) Run(ctx context.Context) error {
	if build.Context == "" || build.Dockerfile == "" || len(build.BuilderTags) == 0 ||
		len(build.RuntimeTags) == 0 {
		return fmt.Errorf("specify a context, Dockerfile, and builder and runtime tags")
	}

	docker := process.Tool{
		Name:      "docker",
		Directory: build.Directory,
		Inherited: build.Inherited,
		Runner:    build.Runner,
		Streams:   build.Streams,
	}

	if build.PullCache {
		for _, reference := range []string{build.BuilderCache, build.RuntimeCache} {
			// A missing cache image only makes the build slower, but an
			// interrupted pull stops the build.
			if reference != "" {
				if err := docker.Run(ctx, "pull", reference); process.IsInterrupted(ctx, err) {
					return err
				}
			}
		}
	}

	common := []string{"buildx", "build", "--load", "--build-arg", "BUILDKIT_INLINE_CACHE=1"}
	args := []string{
		"--build-arg", "BUILD_TARGET=" + build.Name,
		"--build-arg", "BUILD_VERSION=UNKNOWN",
		"--build-arg", "BUILD_IMAGE_TAG=" + build.ImageTag,
		"--build-arg", "BUILD_STATIC_ASSETS_LOCATION=" + build.StaticAssets,
	}
	builder := append(append([]string{}, common...), "--target", "builder", "-f", build.Dockerfile)
	builder = append(builder, args...)

	if build.BuilderCache != "" {
		builder = append(builder, "--cache-from", build.BuilderCache)
	}

	builder = appendTags(builder, build.BuilderTags)

	runtime := append([]string{}, common...)

	if build.RuntimeStage != "" {
		runtime = append(runtime, "--target", build.RuntimeStage)
	}

	runtime = append(runtime, "-f", build.Dockerfile)

	for _, reference := range []string{build.BuilderCache, build.RuntimeCache} {
		if reference != "" {
			runtime = append(runtime, "--cache-from", reference)
		}
	}

	runtime = append(runtime, args...)
	runtime = appendTags(runtime, build.RuntimeTags)

	return process.RunAll(ctx, build.Runner, []process.Command{
		docker.Command(append(builder, build.Context)...),
		docker.Command(append(runtime, build.Context)...),
	}, build.Streams)
}

func appendTags(command, tags []string) []string {
	for _, tag := range tags {
		command = append(command, "--tag", tag)
	}

	return command
}
