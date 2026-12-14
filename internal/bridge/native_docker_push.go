package bridge

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/image"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// buildVersion is the semantic version of the release that a release
// step wrote to taitoflag_version, or "" without one.
func (step nativeStep) buildVersion() (string, error) {
	version, err := os.ReadFile(
		filepath.Join(step.getenv("taito_project_path"), "taitoflag_version"),
	)

	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("read the release version: %w", err)
	}

	return strings.TrimRight(string(version), "\n"), nil
}

// dockerPush pushes the untested image, and the cache images of two-step
// builds, unless the images already existed. With a taitoflag_version it
// also tags the image with the semantic version. Of other targets than
// containers only the builder image is pushed, and
// nothing when their build was skipped.
func (step nativeStep) dockerPush(args dockerArgs) error {
	if err := step.require(
		"taito_project_path",
		"taito_container_registry",
		"taito_target",
	); err != nil {
		return err
	}

	if err := step.requireTag(args.tag); err != nil {
		return err
	}

	if reason := step.skippedBuild(step.withBuildDefaults(args)); reason != "" {
		step.println("Skipping push. " + reason)
		return nil
	}

	onlyBuilder := !step.targetOfType("container")

	if onlyBuilder {
		step.println("Target is not a container. Pushing only the builder image.")
	} else {
		step.println("Target is a container. Pushing all images.")
	}

	semantic, err := step.buildVersion()

	if err != nil {
		return err
	}

	job := step.dockerJob(args)

	if !job.included() {
		return step.fail(job.name + " not included in taito_targets")
	}

	job, err = job.withBakeMode()

	if err != nil {
		return err
	}

	built := !imagesExist() && (!job.ci() || job.getenv("ci_exec_build") == "true")

	if built {
		if err := job.pushBuilt(onlyBuilder); err != nil {
			return err
		}
	} else {
		job.println("- Image " + job.tag + " already exists. Skipping push.")
	}

	if semantic == "" || onlyBuilder {
		return nil
	}

	job.println("- Tagging an existing image with semantic version " + semantic)
	versioned := job.prefix + ":" + semantic
	// Without a new build, only the released image is guaranteed to exist.
	source := job.image

	if built {
		source = job.untested
	}

	switch {
	case job.local():
		return job.tagOnHost(source, versioned)
	case job.bake:
		return job.retag(source, versioned)
	}

	// An earlier job may have built or pulled the image on another machine.
	if !job.dockerSucceeds("image", "inspect", source) {
		job.println("- Pulling " + source + " to tag it")

		if err := job.docker("pull", source); err != nil {
			return err
		}
	}

	command, err := image.Tag("", source, versioned)

	if err != nil {
		return err
	}

	if err := job.run(command); err != nil {
		return err
	}

	return job.pushImage(versioned)
}

// pushBuilt pushes the images of a new build. Bake pushed most of them
// already.
func (job dockerJob) pushBuilt(onlyBuilder bool) error {
	job.println("- Pushing images")

	var images []string

	switch {
	case job.bake:
		pushed, err := pushedImages()

		if err != nil {
			return err
		}

		if !onlyBuilder {
			images = append(images, job.untested)
		}

		if job.getenv("taito_docker_push_builder") == "true" {
			images = append(images, job.builderTagged)
		}

		images = slices.DeleteFunc(
			images,
			func(image string) bool { return slices.Contains(pushed, image) },
		)
	case !onlyBuilder:
		images = append(images, job.untested)
	}

	if !job.local() && !job.bake && job.getenv("taito_ci_pull_docker_cache") != "false" {
		images = append(images, job.builder, job.latest)
	}

	for _, reference := range images {
		if err := job.pushImage(reference); err != nil {
			return err
		}
	}

	return nil
}

// pushImage pushes an image to the registry. A
// failed push of a latest tag only warns. With the local registry provider
// the untested image is copied to taito_host over ssh, and other tags are
// tagged there from the untested image.
func (job dockerJob) pushImage(reference string) error {
	job.println("")

	if !job.local() {
		job.println(
			"Pushing image " + reference + " to registry. This may take some time. Please be patient.",
		)

		if !strings.HasSuffix(reference, ":latest") {
			return job.docker("push", reference)
		}

		pushed, err := job.dockerTolerant("push", reference)

		if err == nil && !pushed {
			job.println(
				"WARNING: Pushing latest tag failed. Tag immutability enabled on image repository?",
			)
		}

		return err
	}

	job.println(
		"Pushing image " + reference + " to registry. This may take some time. Please be patient.",
	)

	if err := job.require("taito_host"); err != nil {
		return err
	}

	// TODO: remove hardcoded -untested prefix hack
	if strings.HasSuffix(reference, "-untested") {
		return job.bash(`docker save "$1" | ssh "${@:3}" -C "$2" ${LINUX_SUDO:-} docker load`,
			slices.Concat([]string{reference, job.getenv("taito_host")}, sshOptions())...)
	}

	return job.tagOnHost(reference+"-untested", reference)
}

// tagOnHost tags an image of taito_host, where the local container registry
// provider keeps the images, over ssh.
func (job dockerJob) tagOnHost(source, destination string) error {
	script := "set -e\n" + job.getenv(
		"taito_setv",
	) + "\ndocker tag " + process.Quote(
		source,
	) + " " + process.Quote(
		destination,
	)
	remote := strings.TrimSpace(job.getenv("LINUX_SUDO") + " bash -c " + process.Quote(script))

	return job.tool(
		"ssh",
		slices.Concat(sshOptions(), []string{job.getenv("taito_host"), remote})...)
}

// retag copies a pushed tag to a new tag in the registry, without moving
// the layers through the local Docker daemon.
func (job dockerJob) retag(source, destination string) error {
	command, err := image.Promotion("", source, destination)

	if err != nil {
		return err
	}

	return job.run(command)
}

// dockerRelease pushes the tested image of a container with its final tag,
// loading it first from the file that artifact build saved. A Bake build
// that left no local image is promoted in the registry instead.
func (step nativeStep) dockerRelease() error {
	if err := step.require("taito_container_registry", "taito_target"); err != nil {
		return err
	}

	args := step.dockerArgs(false, true)

	if err := step.requireTag(args.tag); err != nil {
		return err
	}

	job := step.dockerJob(args)

	switch {
	case imagesExist():
		job.println(
			"Skipping artifact release. Image " + job.image + " already exists in registry.",
		)

		return nil
	case !job.included():
		return step.fail("Artifact " + job.name + " not included in taito_targets.")
	case !job.targetOfType("container"):
		// Artifact prepare packaged the function or static content.
		job.println(
			"Nothing to release with Docker. Target " + job.name + " is not a container, so it has no image to release.",
		)

		return nil
	}

	archive := job.name + ".docker"
	saved := isFile(archive)

	if saved {
		job.println("Load " + archive)

		if err := job.docker("load", "--input", archive); err != nil {
			return err
		}
	}

	job.println("Push " + job.image)
	job, err := job.withBakeMode()

	if err != nil {
		return err
	}

	// A load-only Bake build leaves the image locally, so push it as before.
	if job.bake && !saved && !job.local() && !job.dockerSucceeds("image", "inspect", job.image) {
		return job.retag(job.untested, job.image)
	}

	return job.pushImage(job.image)
}

// dockerPackage copies the /service directory of the untested image of a
// function or static content to tmp/TARGET/service, fills in the base
// path and the assets location, and zips it to tmp/TARGET.zip.
func (step nativeStep) dockerPackage(args dockerArgs) error {
	if err := step.require(
		"taito_project_path",
		"taito_container_registry",
		"taito_target",
	); err != nil {
		return err
	}

	if err := step.requireTag(args.tag); err != nil {
		return err
	}

	job := step.dockerJob(args)
	target := job.name

	// The Taito templates serve the client at the root path and the other
	// web targets under their names, such as /admin.
	basePath := "/" + target

	if listed(cmp.Or(job.getenv("taito_root_path_targets"), "client"), target) {
		basePath = ""
	}

	assetsPath := basePath

	if cdn := job.getenv("taito_cdn_project_path"); cdn != "" && !strings.HasPrefix(cdn, "-") {
		assetsPath = cdn + "/" + job.tag + "/" + target
	}

	switch {
	case !job.included():
		return step.fail(target + " not included in taito_targets")
	case job.ci() && job.getenv("ci_exec_build") != "true":
		return nil
	}

	job.println("Packaging ./tmp/" + target + ".zip for deployment")

	if job.verbose() {
		job.println("Docker image /service contents")

		if err := job.docker(
			"run", "--user", "0:0", "--entrypoint", "/bin/sh", job.untested, "-c",
			"ls -laF /service",
		); err != nil {
			return err
		}
	}

	service := "./tmp/" + target + "/service"

	if err := os.MkdirAll(service, 0o755); err != nil {
		return err
	}

	directory, err := os.Getwd()

	if err != nil {
		return err
	}

	hostPath := cmp.Or(
		job.getenv("DOCKER_HOST_PATH"),
		job.getenv("taito_host_project_path"),
		directory,
	)

	// The container removes the copy of the previous build, which it owns,
	// so that files deleted since then are not deployed.
	if err := job.docker(
		"run", "--user", "0:0", "-v", hostPath+"/tmp/"+target+":/tmp/"+target, "--entrypoint",
		"/bin/sh", job.untested, "-c",
		"rm -rf /tmp/"+target+"/service && cp -r /service /tmp/"+target,
	); err != nil {
		return err
	}

	vout, done := job.verboseOutput()

	defer done()

	_, _ = fmt.Fprint(vout, "\nDirectory contents\n")

	if err := job.runTo(process.New(service, "ls", "-laF"), vout); err != nil {
		return err
	}

	if entries, err := os.ReadDir(service); err != nil {
		return err
	} else if len(entries) == 0 {
		job.eprintln(
			"WARNING: Image " + job.untested + " has no /service content. Nothing to package.",
		)

		return nil
	}

	if err := fillAssetPaths(
		service,
		basePath,
		job.getenv("taito_cdn_domain"),
		assetsPath,
	); err != nil {
		return err
	}

	// zip adds to an existing archive, which would keep deleted files.
	if err := os.Remove("./tmp/" + target + ".zip"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	_, _ = fmt.Fprintf(vout, "\nCreating %s.zip\n", target)
	options := "-rq"

	if job.verbose() {
		options = "-r"
	}

	return job.run(process.New(service, "zip", options, "../../"+target+".zip", "."))
}

// fillAssetPaths replaces the BASE_PATH, ASSETS_DOMAIN and ASSETS_PATH
// placeholders of the HTML files, the runtime scripts and the web
// manifests, from which it also removes the start_url lines.
func fillAssetPaths(directory, basePath, assetsDomain, assetsPath string) error {
	root, err := os.OpenRoot(directory)

	if err != nil {
		return err
	}

	defer root.Close()

	return fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}

		var replacements []string

		name := entry.Name()

		switch {
		case matchName("*.html", name):
			// The last one is the double ASSETS_PATH quick fix.
			replacements = []string{
				"BASE_PATH",
				basePath,
				"ASSETS_DOMAIN",
				assetsDomain,
				"ASSETS_PATH",
				assetsPath,
				"//assets",
				"/assets",
			}
		case matchName("runtime.*.js", name), name == "manifest.json":
			replacements = []string{"ASSETS_PATH", assetsPath}
		default:
			return nil
		}

		data, err := root.ReadFile(path)

		if err != nil {
			return err
		}

		// One after another, like the sed calls.
		text := string(data)

		for index := 0; index < len(replacements); index += 2 {
			text = strings.ReplaceAll(text, replacements[index], replacements[index+1])
		}

		if name == "manifest.json" {
			lines := slices.DeleteFunc(
				strings.SplitAfter(text, "\n"),
				func(line string) bool { return strings.Contains(line, "start_url") },
			)
			text = strings.Join(lines, "")
		}

		if text == string(data) {
			return nil
		}

		return root.WriteFile(path, []byte(text), 0o644)
	})
}

// matchName reports whether a file name matches a find -name pattern.
func matchName(pattern, name string) bool {
	matched, _ := filepath.Match(pattern, name)
	return matched
}
