package bridge

import (
	"cmp"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// The steps of the docker plugin, which builds the images of containers,
// functions and static content, pushes and releases them, packages the
// functions and static content from them, and runs the tests of a target in
// a container. The images are built in two steps with an inline cache, or
// with Docker Bake when taito_docker_build_mode is bake.

func dockerSteps() []commandStep {
	built := ofType("container", "function", "static_content")

	return []commandStep{
		newStep(
			"artifact-build",
			"docker",
			"image.build",
			50,
			"Build the images of the target",
			func(step nativeStep) error {
				return step.dockerBuild(
					step.dockerArgs(step.getenv("taito_docker_new_params") == "true", false),
				)
			},
		).when(built),
		newStep("artifact-load", "docker", "images.load", 50,
			"Load the images that artifact build saved", (nativeStep).dockerLoad).when(built),
		newStep("artifact-prepare", "docker", "image.prepare", 50,
			"Build and push the images, and package functions and static content",
			(nativeStep).dockerPrepare).when(built),
		newStep(
			"artifact-push",
			"docker",
			"image.push",
			50,
			"Push the images of the target",
			func(step nativeStep) error {
				return step.dockerPush(
					step.dockerArgs(step.getenv("taito_docker_new_params") == "true", true),
				)
			},
		).when(built),
		newStep("artifact-release", "docker", "image.release", 50,
			"Push the tested image of the target with its final tag",
			(nativeStep).dockerRelease).when(built),
		newStep("build-prepare", "docker", "registry.login", 5,
			"Reset the registry login when running CI/CD locally",
			(nativeStep).dockerRegistryLogin),
		newStep("util-test", "docker", "tests.run", 50,
			"Run the test suites of the target in a container",
			(nativeStep).dockerTest).when(built),
	}
}

// dockerArgs are the arguments of the build, push and package steps.
type dockerArgs struct {
	tag, stage, context, serviceDir, dockerfile, imagePath string
	save                                                   bool
}

// dockerArgs reads the arguments: IMAGE_TAG DOCKER_TARGET SAVE_IMAGE
// BUILD_CONTEXT SERVICE_DIR DOCKERFILE IMAGE_PATH with the new parameters of
// artifact prepare, and otherwise IMAGE_TAG IMAGE_PATH for a push or
// IMAGE_TAG BUILD_CONTEXT SERVICE_DIR DOCKERFILE IMAGE_PATH for a build.
func (step nativeStep) dockerArgs(newParams, push bool) dockerArgs {
	arg := func(index int) string {
		if index < len(step.args) {
			return step.args[index]
		}

		return ""
	}
	args := dockerArgs{tag: arg(0)}

	switch {
	case newParams:
		args.stage, args.save, args.context, args.serviceDir, args.dockerfile, args.imagePath = arg(
			1,
		), arg(
			2,
		) == "true", arg(
			3,
		), arg(
			4,
		), arg(
			5,
		), arg(
			6,
		)
	case push:
		args.imagePath = arg(1)
	default:
		args.context, args.serviceDir, args.dockerfile, args.imagePath = arg(
			1,
		), arg(
			2,
		), arg(
			3,
		), arg(
			4,
		)
	}

	return args
}

// dockerImages are the image names of a target.
type dockerImages struct {
	prefix, image, untested, latest, builder, builderTagged string
	builderLocal, builderLocalTagged, tester                string
}

// dockerJob builds, pushes or packages the images of the target.
type dockerJob struct {
	nativeStep
	dockerArgs
	dockerImages
	name string
	// bake selects Docker Bake, which config configures for builds.
	bake   bool
	config dockerBakeConfig
}

// dockerJob names the images of the target with the tag and path of args.
// The images are under IMAGE_PATH, by default taito_container_registry,
// and under its root for the target ".".
func (step nativeStep) dockerJob(args dockerArgs) dockerJob {
	name := step.getenv("taito_target")
	prefix := cmp.Or(args.imagePath, step.getenv("taito_container_registry"))

	if name != "." {
		prefix += "/" + name
	}

	local := step.getenv("taito_project") + "-" + name + "-"
	tagged := prefix + ":" + args.tag

	return dockerJob{nativeStep: step, dockerArgs: args, name: name, dockerImages: dockerImages{
		prefix:             prefix,
		image:              tagged,
		untested:           tagged + "-untested",
		latest:             prefix + ":latest",
		builder:            prefix + "-builder:latest",
		builderTagged:      prefix + "-builder:" + args.tag,
		builderLocal:       local + "builder:latest",
		builderLocalTagged: local + "builder:" + args.tag,
		tester:             local + "tester:latest",
	}}
}

// withBakeMode reads taito_docker_build_mode: two-step, the default, or
// bake.
func (job dockerJob) withBakeMode() (dockerJob, error) {
	switch mode := job.getenv("taito_docker_build_mode"); mode {
	case "", "two-step":
	case "bake":
		job.bake = true
	default:
		return job, job.fail(
			"Unknown taito_docker_build_mode '" + mode + "'. Use 'two-step' or 'bake'.",
		)
	}

	return job, nil
}

// included reports whether the target is one of taito_targets.
func (job dockerJob) included() bool {
	return job.inTargets(job.name)
}

func (job dockerJob) local() bool {
	return job.getenv("taito_container_registry_provider") == "local"
}

// requireTag fails without an image tag, like ${1:?Image tag not given}.
func (step nativeStep) requireTag(tag string) error {
	if tag == "" {
		return step.fail("Image tag not given")
	}

	return nil
}

func (step nativeStep) docker(args ...string) error {
	return step.tool("docker", args...)
}

// dockerTolerant runs docker with args and reports whether it succeeded.
// It returns an error only when taito was interrupted.
func (step nativeStep) dockerTolerant(args ...string) (bool, error) {
	command := process.New("", "docker").With(args...)
	command.Inherited = step.variables()
	err := step.runner.Run(step.ctx, command, step.streams)

	if process.IsInterrupted(step.ctx, err) {
		return false, statusOf(err)
	}

	return err == nil, nil
}

// dockerSucceeds reports whether docker exits successfully with args. The
// output is discarded, like &> /dev/null.
func (step nativeStep) dockerSucceeds(args ...string) bool {
	_, err := step.output(process.New("", "docker").With(args...), io.Discard)
	return err == nil
}

func markImagesExist() error {
	return os.WriteFile(imagesExistFlag, []byte("exist\n"), 0o644)
}

// dockerPrepare builds the images, pushes those of a container, or of any
// target with taito_ci_cache_all_targets_with_docker, unless CI/CD has no
// environment, and packages functions and static content. A target whose
// build is skipped has no images to push or package.
func (step nativeStep) dockerPrepare() error {
	args := step.withBuildDefaults(step.dockerArgs(true, false))

	if err := step.dockerBuild(args); err != nil {
		return err
	}

	if step.skippedBuild(args) != "" {
		step.println("Skipping push and packaging, since the build was skipped.")
		return nil
	}

	cacheAll := step.getenv("taito_ci_cache_all_targets_with_docker") == "true"

	if (step.targetOfType("container") || cacheAll) &&
		(!step.ci() || step.getenv("taito_ci_no_env") != "true") {
		if err := step.dockerPush(args); err != nil {
			return err
		}
	}

	if step.targetOfType("function", "static_content") {
		return step.dockerPackage(args)
	}

	return nil
}

// withBuildDefaults fills in the default build context, service directory
// and Dockerfile: ./TARGET, ./TARGET and Dockerfile.build if it exists,
// otherwise Dockerfile.
func (step nativeStep) withBuildDefaults(args dockerArgs) dockerArgs {
	name := step.getenv("taito_target")
	args.context = cmp.Or(args.context, "./"+name)
	args.serviceDir = cmp.Or(args.serviceDir, "./"+name)

	if args.dockerfile == "" {
		args.dockerfile = "Dockerfile"

		if isFile(args.serviceDir + "/Dockerfile.build") {
			args.dockerfile = "Dockerfile.build"
		}
	}

	return args
}

// skippedBuild is why the build of a function or static content target is
// skipped, or empty when the target is built. The arguments have their
// defaults. Push and packaging skip the same targets, which have no images.
func (step nativeStep) skippedBuild(args dockerArgs) string {
	switch {
	case step.targetOfType("container"):
		return ""
	case !isFile(args.serviceDir + "/" + args.dockerfile):
		return "Target is not a container and its Dockerfile does not exist."
	case step.getenv("ci_exec_build") == "false":
		// TODO: check that the package exists in the storage bucket.
		return "Target is not a container and should already be built."
	}

	return ""
}

// dockerBuild builds the builder and runtime images of the target. When the images of the tag already exist in the registry,
// or CI/CD does not build, it pulls them instead.
func (step nativeStep) dockerBuild(args dockerArgs) error {
	if err := step.require(
		"taito_project", "taito_container_registry", "taito_target_env", "taito_target",
	); err != nil {
		return err
	}

	if err := step.requireTag(args.tag); err != nil {
		return err
	}

	args = step.withBuildDefaults(args)

	if reason := step.skippedBuild(args); reason != "" {
		step.println("Skipping build. " + reason)
		return nil
	}

	job, err := step.dockerJob(args).withBakeMode()

	if err != nil {
		return err
	}

	if job.bake {
		if job.config, err = job.bakeConfig(); err != nil {
			return err
		}
	}

	if !imagesExist() && job.dockerSucceeds("manifest", "inspect", job.image) {
		job.println("Image " + job.image + " already exists on registry")

		if err := markImagesExist(); err != nil {
			return err
		}
	}

	if !job.included() {
		return step.fail(job.name + " not included in taito_targets")
	}

	if exists := imagesExist(); exists || job.ciSkipsBuild() {
		err = job.pullImages(exists)
	} else {
		err = job.buildImages()
	}

	if err != nil || !job.save {
		return err
	}

	return job.saveImages()
}

// buildImages builds the images with Bake or with two inline-cached
// builds, which use the latest images as the cache unless
// taito_ci_pull_docker_cache is false.
func (job dockerJob) buildImages() error {
	job.println("- Building image")

	restore, err := job.mapSharedDir()

	defer restore()

	if err != nil {
		return err
	}

	if job.bake {
		return job.bakeBuild("runtime")
	}

	build := image.InlineBuild{
		Context:      job.context,
		Dockerfile:   job.serviceDir + "/" + job.dockerfile,
		RuntimeStage: job.stage,
		Name:         job.name,
		ImageTag:     job.tag,
		StaticAssets: job.getenv("taito_static_assets_location"),
		BuilderTags: []string{
			job.builder,
			job.builderTagged,
			job.builderLocal,
			job.builderLocalTagged,
			job.tester,
		},
		RuntimeTags: []string{job.image, job.untested, job.latest},
		Inherited:   job.variables(),
		Runner:      job.runner,
		Streams:     job.streams,
	}

	if job.getenv("taito_ci_pull_docker_cache") != "false" {
		build.BuilderCache, build.RuntimeCache, build.PullCache = job.builder, job.latest, !job.local()
	}

	return statusOf(build.Run(job.ctx))
}

// saveImages saves the tester and runtime images to files for
// artifact load and release.
func (job dockerJob) saveImages() error {
	// TODO: rename tester -> builder everywhere (also bitbucket cicd scripts)
	archives := [][2]string{
		{job.name + "-tester.docker", job.tester},
		{job.name + ".docker", job.image},
	}

	for _, saved := range archives {
		if err := job.docker("save", "--output", saved[0], saved[1]); err != nil {
			return err
		}
	}

	job.println("Saved the images to " + archives[0][0] + " and " + archives[1][0])

	return nil
}

// mapSharedDir copies ./shared into the service directory for the build,
// in place of a shared symlink, which the build context could not follow.
// The returned restore puts the working tree back after the build, so
// that the next build copies ./shared again.
func (job dockerJob) mapSharedDir() (restore func(), err error) {
	restore = func() {}

	if !directoryExists("./shared") {
		return restore, nil
	}

	destination := job.serviceDir + "/shared"

	if symlink(job.serviceDir + "/src/shared") {
		destination = job.serviceDir + "/src/shared"
	}

	link := ""

	if symlink(destination) {
		if link, err = os.Readlink(destination); err != nil {
			return restore, err
		}

		if err := os.Remove(destination); err != nil {
			return restore, err
		}
	}

	if isFile(destination) || directoryExists(destination) {
		return restore, nil
	}

	restore = func() {
		err := os.RemoveAll(destination)

		if link != "" {
			err = errors.Join(err, os.Symlink(link, destination))
		}

		if err != nil {
			job.eprintln("WARNING: Could not restore " + destination + ": " + err.Error())
		}
	}

	job.println("Mapping ./shared to " + destination)

	return restore, job.tool("cp", "-r", "./shared", destination)
}

// dockerLoad loads the images that artifact build saved, only the tester
// images with the argument tester.
func (step nativeStep) dockerLoad() error {
	if err := step.require("taito_project"); err != nil {
		return err
	}

	archives, err := image.SavedArchives("", step.first() == "tester")

	if err != nil {
		return err
	}

	commands, err := image.LoadArchives("", archives)

	if err != nil {
		return err
	}

	for _, command := range commands {
		if err := step.run(command); err != nil {
			return err
		}
	}

	return nil
}

// dockerRegistryLogin resets the registry login after confirmation when
// CI/CD runs locally, where the earlier login may be stale. Projects
// without a container registry have nothing to log in to.
func (step nativeStep) dockerRegistryLogin() error {
	registry, _, _ := strings.Cut(step.getenv("taito_container_registry"), "/")

	if !strings.HasPrefix(step.getenv("taito_command_root_context"), "ci-run") || registry == "" ||
		registry == "local" ||
		!step.confirmed("Reset docker login credentials for "+registry, defaultNo) {
		return nil
	}

	step.println(
		"NOTE: In most cases you should use a limited access token instead of your real password.",
	)

	// Logging out of a registry without credentials fails harmlessly.
	if _, err := step.dockerTolerant("logout", registry); err != nil {
		return err
	}

	login := process.New("", "docker", "login", registry)
	login.Stdin = step.stdin()

	return step.run(login)
}
