package bridge

import (
	"bufio"
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// The opt-in Bake build mode (taito_docker_build_mode=bake). It builds the
// builder and runtime targets with one docker buildx bake call, uses a real
// BuildKit cache backend and pushes directly from BuildKit.

// imagesPushedFlag lists the images that Bake already pushed, so that the
// push step does not push them again.
const imagesPushedFlag = "./taitoflag_images_pushed"

// dockerBakeConfig is the cache backend and the outputs of the runtime and
// builder images: push, load or none.
type dockerBakeConfig struct {
	cache, output, builderOutput string
}

// bakeConfig validates the taito_docker_* settings and chooses the cache
// and the outputs.
func (job dockerJob) bakeConfig() (dockerBakeConfig, error) {
	container, local, save := job.targetOfType("container"), job.local(), job.save
	config := dockerBakeConfig{cache: cmp.Or(job.getenv("taito_docker_cache"), "none")}

	if job.getenv("taito_docker_cache") == "" && job.ci() &&
		job.getenv("taito_ci_pull_docker_cache") != "false" &&
		!local {
		config.cache = "registry"
	}

	switch config.cache {
	case "registry", "builder", "none":
	case "gha":
		if job.getenv("ACTIONS_RUNTIME_TOKEN") == "" {
			return config, job.fail(
				"taito_docker_cache=gha needs ACTIONS_RUNTIME_TOKEN and ACTIONS_CACHE_URL (or ACTIONS_RESULTS_URL). " +
					"Pass them to the Taito CLI container with 'docker run -e ACTIONS_RUNTIME_TOKEN -e ACTIONS_CACHE_URL -e ACTIONS_RESULTS_URL'.",
			)
		}
	default:
		return config, job.fail("Unknown taito_docker_cache '" + config.cache +
			"'. Use 'registry', 'gha', 'builder' or 'none' with taito_docker_build_mode=bake.")
	}

	// Load the runtime image only if something needs it locally.
	config.output = cmp.Or(job.getenv("taito_docker_output"), "push")

	if job.getenv("taito_docker_output") == "" &&
		(local || !container || save || !job.ci() || job.getenv("taito_ci_no_env") == "true") {
		config.output = "load"
	}

	if config.output != "push" && config.output != "load" {
		return config, job.fail(
			"Unknown taito_docker_output '" + config.output + "'. Use 'push' or 'load'.",
		)
	}

	pushBuilder := job.getenv("taito_docker_push_builder") == "true"

	if pushBuilder && local {
		return config, job.fail(
			"taito_docker_push_builder is not supported with the local container registry provider.",
		)
	}

	// Load the builder image only for tests, packaging and image files.
	config.builderOutput = "none"

	switch {
	case job.getenv("ci_exec_test") != "false" || !job.ci() || !container || save:
		config.builderOutput = "load"
	case pushBuilder:
		config.builderOutput = "push"
	}

	job.println(
		"Docker build mode: bake, builder: " + cmp.Or(
			job.getenv("taito_docker_builder"),
			"default",
		) + ", cache: " + config.cache +
			", output: " + config.output + ", builder output: " + config.builderOutput,
	)

	return config, nil
}

// unsafeCacheBranch matches the characters that a cache tag cannot have.
var unsafeCacheBranch = regexp.MustCompile(`[^a-zA-Z0-9_.-]`)

// bakeBuild builds targets (runtime, builder) with Bake and records the
// images that it pushed in taitoflag_images_pushed.
func (job dockerJob) bakeBuild(targets ...string) error {
	config := job.config
	runtimeTags, builderTags := []string{job.untested}, []string{}

	if config.output == "load" {
		runtimeTags = append(runtimeTags, job.image)
	}

	switch config.builderOutput {
	case "load":
		builderTags = []string{
			job.builderTagged,
			job.builderLocal,
			job.builderLocalTagged,
			job.tester,
		}
	case "push":
		builderTags = []string{job.builderTagged}
	}

	contextDirectory, err := absoluteDirectory(job.context)

	if err != nil {
		return job.cdError(err)
	}

	serviceDirectory, err := absoluteDirectory(job.serviceDir)

	if err != nil {
		return job.cdError(err)
	}

	if config.builderOutput != "none" && !slices.Contains(targets, "builder") {
		targets = append(targets, "builder")
	}

	// Forget earlier pushes of the tags that this build replaces.
	if err := forgetPushes(job.untested, job.builderTagged); err != nil {
		return err
	}

	if err := job.ensureBuilder(); err != nil {
		return err
	}

	project := job.getenv("taito_project")
	bake := image.Bake{
		Runner:       job.runner,
		Streams:      job.streams,
		Inherited:    job.variables(),
		Context:      contextDirectory,
		Dockerfile:   serviceDirectory + "/" + job.dockerfile,
		Target:       job.stage,
		Name:         job.name,
		ImageTag:     job.tag,
		StaticAssets: job.getenv("taito_static_assets_location"),
		BuilderImage: project + "-" + job.name + "-builder",
		Cache:        config.cache,
		CachePrefix:  job.prefix + "-cache:",
		CacheScope:   project + "-" + job.name,
		CacheWrite:   cmp.Or(job.getenv("taito_docker_cache_write"), "true") == "true",
		Branch: unsafeCacheBranch.ReplaceAllString(
			cmp.Or(job.getenv("taito_docker_cache_branch"), job.getenv("taito_branch"),
				job.getenv("taito_env"), "local"),
			"-",
		),
		FallbackBranch: unsafeCacheBranch.ReplaceAllString(
			job.getenv("taito_docker_cache_fallback_branch"),
			"-",
		),
		RuntimeOutput: config.output,
		BuilderOutput: config.builderOutput,
		Builder:       job.getenv("taito_docker_builder"),
		RuntimeTags:   runtimeTags,
		BuilderTags:   builderTags,
	}

	if err := statusOf(
		bake.Run(
			job.ctx,
			slices.Concat(strings.Fields(job.getenv("taito_docker_build_extra_args")), targets),
		),
	); err != nil {
		return err
	}

	if slices.Contains(targets, "runtime") && config.output == "push" {
		if err := recordPush(job.untested); err != nil {
			return err
		}
	}

	if config.builderOutput == "push" {
		return recordPush(job.builderTagged)
	}

	return nil
}

// absoluteDirectory is the absolute path of an existing directory, like
// $(cd directory && pwd).
func absoluteDirectory(directory string) (string, error) {
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return "", fmt.Errorf("cd: %s: No such file or directory", directory)
	}

	return filepath.Abs(directory)
}

func (job dockerJob) cdError(err error) error {
	job.eprintln(err.Error())
	return ExitStatus(1)
}

// builderInfo matches the lines of docker buildx inspect that describe the
// builder.
var builderInfo = regexp.MustCompile(`^(Name|Driver|BuildKit version):`)

// ensureBuilder creates taito_docker_builder with taito_docker_builder_driver
// when it does not exist, and prints the builder that Bake uses.
func (job dockerJob) ensureBuilder() error {
	builder, driver, endpoint := job.getenv(
		"taito_docker_builder",
	), job.getenv(
		"taito_docker_builder_driver",
	), job.getenv(
		"taito_docker_builder_endpoint",
	)

	if builder != "" && !job.dockerSucceeds("buildx", "inspect", builder) {
		switch driver {
		case "docker-container":
		case "remote":
			if endpoint == "" {
				return job.fail(
					"taito_docker_builder_driver=remote needs taito_docker_builder_endpoint",
				)
			}
		case "":
			return job.fail(
				"Docker builder '" + builder + "' does not exist. Create it, or set taito_docker_builder_driver to create it automatically.",
			)
		default:
			return job.fail(
				"Unknown taito_docker_builder_driver '" + driver + "'. Use 'docker-container' or 'remote'.",
			)
		}

		create := []string{"buildx", "create", "--name", builder, "--driver", driver}

		if endpoint != "" {
			create = append(create, endpoint)
		}

		// A parallel artifact build may create the same builder at the same time.
		created, err := job.dockerTolerant(create...)

		if err != nil {
			return err
		}

		if !created && !job.dockerSucceeds("buildx", "inspect", builder) {
			return ExitStatus(1)
		}

		if job.config.cache == "builder" && driver == "docker-container" {
			job.println(
				"NOTE: Builder '" + builder + "' was just created, so taito_docker_cache=builder has no cache to use yet.",
			)
		}
	}

	inspect := process.New("", "docker", "buildx", "inspect")

	if builder != "" {
		inspect = inspect.With(builder)
	}

	output, _ := job.output(inspect, job.stderr())

	for line := range strings.Lines(output) {
		if line = strings.TrimRight(line, "\n"); builderInfo.MatchString(line) {
			job.println(line)
		}
	}

	return nil
}

// pushedImages reads taitoflag_images_pushed.
func pushedImages() ([]string, error) {
	file, err := os.Open(imagesPushedFlag)

	if os.IsNotExist(err) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	defer file.Close()

	var references []string

	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		references = append(references, scanner.Text())
	}

	return references, scanner.Err()
}

// forgetPushes removes images from taitoflag_images_pushed when it exists.
func forgetPushes(references ...string) error {
	if !fileExists(imagesPushedFlag) {
		return nil
	}

	pushed, err := pushedImages()

	if err != nil {
		return err
	}

	pushed = slices.DeleteFunc(
		pushed,
		func(pushed string) bool { return slices.Contains(references, pushed) },
	)

	return fsutil.WriteAtomic(imagesPushedFlag, 0o600, func(out io.Writer) error {
		for _, reference := range pushed {
			if _, err := fmt.Fprintln(out, reference); err != nil {
				return err
			}
		}

		return nil
	})
}

// recordPush adds an image to taitoflag_images_pushed.
func recordPush(reference string) error {
	file, err := os.OpenFile(imagesPushedFlag, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	_, err = fmt.Fprintln(file, reference)

	return errors.Join(err, file.Close())
}
