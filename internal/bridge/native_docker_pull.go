package bridge

import (
	"io"
	"regexp"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Pulling the images that already exist in the registry.

// The wait for an image that another pipeline is still building: 80
// retries 30 seconds apart, 40 minutes in all, like the Bash plugin.
const (
	pullRetries   = 80
	pullRetryWait = 30 * time.Second
)

// pullImages pulls the existing images, waiting for them to appear in the
// registry, and the builder image that Bake mode needs for tests and
// packaging. exists reports that the registry has the image.
func (job dockerJob) pullImages(exists bool) error {
	switch {
	case exists && job.ci() && job.getenv("taito_ci_pull_always") != "true" && job.getenv("ci_exec_build") == "false" &&
		job.getenv("ci_exec_test") == "false":
		// Nothing needs the images locally.
	case job.local():
		// The images were built on this machine and shipped to taito_host.
		job.println(
			"- Using the local images. The local container registry provider has no registry to pull from.",
		)
	default:
		if err := job.pullUntilFound(); err != nil {
			return err
		}
	}

	if !job.bake || job.config.builderOutput != "load" {
		return nil
	}

	if job.getenv("taito_docker_push_builder") != "true" {
		restore, err := job.mapSharedDir()

		defer restore()

		if err != nil {
			return err
		}

		return job.bakeBuild("builder")
	}

	if err := job.pull(job.builderTagged); err != nil {
		return err
	}

	for _, local := range []string{job.builderLocal, job.builderLocalTagged, job.tester} {
		if err := job.docker("image", "tag", job.builderTagged, local); err != nil {
			return err
		}
	}

	return nil
}

// pullUntilFound pulls the images, retrying the pulls that failed because
// the registry does not have the image yet or did not answer. Other
// failures, such as a denied pull, fail at once.
func (job dockerJob) pullUntilFound() error {
	reason := "Not building a new image because ci_exec_build is set to '" + job.getenv(
		"ci_exec_build",
	) +
		"' for '" + job.getenv(
		"taito_target_env",
	) + "' environment."

	for count := 1; ; count++ {
		job.println("- Pulling the existing image " + job.tag + ".")

		retry, err := job.pullOnce()

		switch {
		case err == nil:
			return nil
		case !retry:
			return err
		case count > pullRetries:
			job.eprintln(
				"- ERROR: Image " + job.tag + " not found from registry even after multiple retries. " + reason,
			)

			return ExitStatus(1)
		}

		job.printf(
			"- WARNING: Image %s not found from registry. %s Retry in %d secs.\n",
			job.tag,
			reason,
			int(pullRetryWait.Seconds()),
		)

		if err := job.sleep(pullRetryWait); err != nil {
			return err
		}
	}
}

// pullOnce pulls the image and, in two-step mode, the builder image, which
// it tags for the tests. retry reports a pull that may succeed later.
func (job dockerJob) pullOnce() (retry bool, err error) {
	references := []string{job.image}

	if !job.bake {
		references = append(references, job.builder)
	}

	for _, reference := range references {
		if retry, err := job.pullImage(reference); err != nil {
			return retry, err
		}
	}

	if job.bake {
		return false, nil
	}

	// TODO: we should pull/push the tagged image instead
	for _, tag := range []string{job.builderLocal, job.tester, job.builderTagged, job.builderLocalTagged} {
		if err := job.docker("image", "tag", job.builder, tag); err != nil {
			return false, err
		}
	}

	return false, nil
}

// missingImage matches the docker pull errors of an image that is not in
// the registry yet, or of a registry that did not answer.
var missingImage = regexp.MustCompile(
	`(?i)manifest unknown|not found|name unknown|does not exist|toomanyrequests|timeout|` +
		`connection (reset|refused)|temporarily unavailable|service unavailable`,
)

// pullImage pulls reference. retry reports a failure that matches
// missingImage, which a later pull may not have.
func (job dockerJob) pullImage(reference string) (retry bool, err error) {
	var stderr strings.Builder

	command := process.New("", "docker", "pull", reference)
	command.Inherited = job.variables()
	streams := job.streams
	streams.Stderr = io.MultiWriter(job.stderr(), &stderr)

	if err := job.runner.Run(job.ctx, command, streams); err != nil {
		return !process.IsInterrupted(job.ctx, err) &&
				missingImage.MatchString(stderr.String()), statusOf(
				err,
			)
	}

	return false, nil
}

// pull pulls an image, except from the local registry.
func (job dockerJob) pull(reference string) error {
	if job.local() {
		return nil
	}

	return job.docker("pull", reference)
}
