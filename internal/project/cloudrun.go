package project

import (
	"errors"
	"fmt"
	"maps"
	"slices"
)

// CloudRun selects the Google Cloud Run services of a project.
type CloudRun struct {
	// Project is the Google Cloud project of the services.
	Project string `yaml:"project" schema:"required,pattern=name"`
	// Region is the region of the services.
	Region string `yaml:"region" schema:"required,pattern=name"`
	// Targets maps target names to Cloud Run service names. `taito-go cloud-run
	// status` and `restart` without a target use every service.
	Targets map[string]string `yaml:"targets" schema:"keys=name,values=name"`
	// Jobs are the Cloud Run jobs that `taito-go cloud-run execute` runs, by
	// the names that the command takes, such as a job that migrates the
	// database next to it. Taito does not create a job: define it with
	// Terraform, next to the service whose settings it shares.
	Jobs map[string]CloudRunJob `yaml:"jobs" schema:"keys=name"`
}

// CloudRunJob is a Cloud Run job that Taito executes.
type CloudRunJob struct {
	// Name is the name of the job in Cloud Run.
	Name string `yaml:"name" schema:"required,pattern=name"`
	// Image is the entry of `images` that the job runs. With it and
	// `--image-tag`, `taito-go cloud-run execute` sets the image of the job
	// to the reference of that image before it executes it, so that the
	// job runs the image of the deployment. The image needs a `repository`.
	Image string `yaml:"image" schema:"pattern=name"`
}

// Job returns the job that the command names.
func (config *CloudRun) Job(name string) (CloudRunJob, error) {
	if config == nil {
		return CloudRunJob{}, errors.New("configure cloudRun with its jobs")
	}

	job, found := config.Jobs[name]

	if !found {
		return job, fmt.Errorf("configure Cloud Run job %q under cloudRun.jobs", name)
	}

	return job, nil
}

func (config *CloudRun) validate() error {
	if config == nil {
		return nil
	}

	var problems []error

	if !ValidName(config.Project) || !ValidName(config.Region) {
		problems = append(
			problems,
			entry(errors.New("cloudRun requires project and region"), "cloudRun"),
		)
	}

	for _, name := range slices.Sorted(maps.Keys(config.Targets)) {
		if !ValidName(name) || !ValidName(config.Targets[name]) {
			problem := fmt.Errorf("cloudRun.targets entry %q must map a target to a service name",
				name)
			problems = append(problems, entry(problem, "cloudRun", "targets", name))
		}
	}

	for _, name := range slices.Sorted(maps.Keys(config.Jobs)) {
		if job := config.Jobs[name]; !ValidName(name) || !ValidName(job.Name) {
			problem := fmt.Errorf("cloudRun.jobs entry %q needs the name of a job", name)
			problems = append(problems, entry(problem, "cloudRun", "jobs", name))
		}
	}

	return errors.Join(problems...)
}

// Services uses stable alias ordering and deduplicates aliases for the same service.
func (config CloudRun) Services(target string) ([]string, error) {
	if target != "" {
		service, found := config.Targets[target]

		if !found {
			return nil, fmt.Errorf("configure Cloud Run target %q", target)
		}

		return []string{service}, nil
	}

	seen := make(map[string]bool)

	var services []string

	for _, alias := range slices.Sorted(maps.Keys(config.Targets)) {
		service := config.Targets[alias]

		if !seen[service] {
			services = append(services, service)
			seen[service] = true
		}
	}

	return services, nil
}

// validateJobImages checks that the image of each job is an image of the
// project that has a repository, which execute --image-tag needs.
func (config *CloudRun) validateJobImages(images map[string]Image) error {
	if config == nil {
		return nil
	}

	var problems []error

	for _, name := range slices.Sorted(maps.Keys(config.Jobs)) {
		alias := config.Jobs[name].Image

		if alias == "" {
			continue
		}

		image, found := images[alias]

		switch {
		case !found:
			problems = append(problems, entry(
				fmt.Errorf(
					"cloudRun.jobs.%s.image names %q, which is not an entry of images%s",
					name,
					alias,
					suggestion(alias, slices.Sorted(maps.Keys(images))),
				),
				"cloudRun", "jobs", name, "image",
			))
		case image.Repository == "":
			problems = append(problems, entry(
				fmt.Errorf(
					"cloudRun.jobs.%s.image names %q, which has no repository; set images.%s.repository",
					name,
					alias,
					alias,
				),
				"cloudRun", "jobs", name, "image",
			))
		}
	}

	return errors.Join(problems...)
}
