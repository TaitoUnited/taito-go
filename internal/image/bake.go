package image

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/TaitoUnited/taito-go/internal/process"
)

type Bake struct {
	Runner         process.Runner
	Streams        process.IO
	Inherited      []string
	Context        string
	Dockerfile     string
	Target         string
	Name           string
	ImageTag       string
	StaticAssets   string
	BuilderImage   string
	Cache          string
	CachePrefix    string
	CacheScope     string
	Branch         string
	FallbackBranch string
	CacheWrite     bool
	RuntimeOutput  string
	BuilderOutput  string
	Builder        string
	RuntimeTags    []string
	BuilderTags    []string
}

type bakeTarget struct {
	Context    string            `json:"context"`
	Dockerfile string            `json:"dockerfile"`
	Stage      string            `json:"target,omitempty"`
	Args       map[string]string `json:"args"`
	Tags       []string          `json:"tags"`
	Contexts   map[string]string `json:"contexts,omitempty"`
	CacheFrom  []string          `json:"cache-from"`
	CacheTo    []string          `json:"cache-to"`
	Output     []string          `json:"output"`
}

type bakeManifest struct {
	Targets map[string]bakeTarget `json:"target"`
}

func (options Bake) manifest() bakeManifest {
	common := bakeTarget{
		Context:    options.Context,
		Dockerfile: options.Dockerfile,
		Args: map[string]string{
			"BUILD_TARGET":                 options.Name,
			"BUILD_VERSION":                "UNKNOWN",
			"BUILD_IMAGE_TAG":              options.ImageTag,
			"BUILD_STATIC_ASSETS_LOCATION": options.StaticAssets,
		},
	}
	builder := common
	builder.Stage = "builder"
	builder.Tags = options.BuilderTags
	builder.CacheFrom, builder.CacheTo = options.cacheEntries("-builder")
	builder.Output = bakeOutput(options.BuilderOutput)

	runtime := common
	runtime.Stage = options.Target
	runtime.Tags = options.RuntimeTags
	runtime.Contexts = map[string]string{
		options.BuilderImage + ":" + options.ImageTag: "target:builder",
		options.BuilderImage + ":latest":              "target:builder",
	}
	runtime.CacheFrom, runtime.CacheTo = options.cacheEntries("")
	runtime.Output = bakeOutput(options.RuntimeOutput)

	return bakeManifest{Targets: map[string]bakeTarget{"builder": builder, "runtime": runtime}}
}

func (options Bake) cacheEntries(suffix string) (from, to []string) {
	from, to = []string{}, []string{}

	switch options.Cache {
	case "registry":
		prefix := "type=registry,ref=" + options.CachePrefix

		for _, branch := range []string{options.Branch, options.FallbackBranch} {
			if branch != "" {
				from = append(from, prefix+branch+suffix)
			}
		}

		if options.CacheWrite {
			to = append(
				to,
				prefix+options.Branch+suffix+",mode=max,image-manifest=true,oci-mediatypes=true",
			)
		}
	case "gha":
		cache := "type=gha,scope=" + options.CacheScope + suffix
		from = append(from, cache)

		if options.CacheWrite {
			to = append(to, cache+",mode=max")
		}
	}

	return from, to
}

func bakeOutput(output string) []string {
	switch output {
	case "push":
		return []string{"type=registry"}
	case "load":
		return []string{"type=docker"}
	default:
		return []string{"type=cacheonly"}
	}
}

// Run builds targets with a temporary Bake manifest.
func (options Bake) Run(ctx context.Context, targets []string) error {
	if options.Context == "" || options.Dockerfile == "" || options.BuilderImage == "" ||
		len(targets) == 0 {
		return errors.New(
			"specify a context, Dockerfile, builder image, and build targets for Docker Bake",
		)
	}

	file, err := os.CreateTemp("", "taito-bake-*.json")

	if err != nil {
		return fmt.Errorf("create Bake manifest: %w", err)
	}

	defer os.Remove(file.Name())

	writeErr := json.NewEncoder(file).Encode(options.manifest())

	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("write Bake manifest: %w", err)
	}

	step := BakeFile("", file.Name(), options.Builder, false, targets...)
	step.Inherited = options.Inherited

	return process.Use(options.Runner).Run(ctx, step, options.Streams)
}

// BakeFile builds targets of a Bake file. With push, it pushes what the
// build produced, whatever output the file sets.
func BakeFile(directory, file, builder string, push bool, targets ...string) process.Command {
	args := []string{"buildx", "bake"}

	if builder != "" {
		args = append(args, "--builder", builder)
	}

	args = append(args, "-f", file)

	if push {
		args = append(args, "--push")
	}

	return process.New(directory, "docker").With(append(args, targets...)...)
}

func Promotion(directory, source, destination string) (process.Command, error) {
	if source == "" || destination == "" || source[0] == '-' || destination[0] == '-' {
		return process.Command{}, errors.New(
			"specify valid source and destination image references for Docker promotion",
		)
	}

	return process.New(
		directory,
		"docker",
		"buildx",
		"imagetools",
		"create",
		// Keeps a single manifest as it is, so that the copy has the digest
		// of the source: by default it is wrapped in a new image index.
		"--prefer-index=false",
		"--tag",
		destination,
		source,
	), nil
}

func Tag(directory, source, destination string) (process.Command, error) {
	if source == "" || destination == "" || source[0] == '-' || destination[0] == '-' {
		return process.Command{}, errors.New(
			"specify valid source and destination image references for Docker tagging",
		)
	}

	return process.New(directory, "docker", "image", "tag", source, destination), nil
}
