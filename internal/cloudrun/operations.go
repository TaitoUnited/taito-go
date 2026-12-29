package cloudrun

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// restartNonceName is the environment variable that restart sets to a new
// random value, so that Cloud Run creates a new revision of an unchanged
// service. It stays on the service; the next restart replaces it and a
// Terraform apply may remove it.
const restartNonceName = "TAITO_RESTART_NONCE"

// sshAnnotation enables Cloud Run SSH on a revision or service.
const sshAnnotation = "run.googleapis.com/ssh-enabled"

// ErrNotRestartable tells that a service is not in a state that restart
// supports.
var ErrNotRestartable = errors.New(
	"restart requires a ready single-container service with 100% untagged traffic following latest",
)

var imageDigestPattern = regexp.MustCompile(`^.+@sha256:[a-f0-9]{64}$`)

type cloudRunMetadata struct {
	Generation  *int64            `json:"generation"`
	Annotations map[string]string `json:"annotations"`
}

type cloudRunCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Message string `json:"message"`
	Reason  string `json:"reason"`
}

type cloudRunTraffic struct {
	RevisionName   string  `json:"revisionName"`
	LatestRevision bool    `json:"latestRevision"`
	Percent        int     `json:"percent"`
	Tag            *string `json:"tag"`
}

type cloudRunContainer struct {
	Env []struct {
		Name      string           `json:"name"`
		Value     string           `json:"value"`
		ValueFrom *json.RawMessage `json:"valueFrom"`
	} `json:"env"`
}

type cloudRunRevision struct {
	Metadata cloudRunMetadata       `json:"metadata"`
	Spec     cloudRunRevisionSpec   `json:"spec"`
	Status   cloudRunRevisionStatus `json:"status"`
}

type cloudRunRevisionSpec struct {
	Containers []cloudRunContainer `json:"containers"`
}

type cloudRunRevisionStatus struct {
	Conditions  []cloudRunCondition `json:"conditions"`
	ImageDigest string              `json:"imageDigest"`
}

// cloudRunSnapshot is what a concurrent deployment changes: the spec,
// including the traffic settings, and the generation. The status changes on
// its own, for example when conditions are refreshed.
type cloudRunSnapshot struct {
	Metadata cloudRunMetadata `json:"metadata"`
	Spec     map[string]any   `json:"spec"`
}

type cloudRunRestart struct {
	service string
	before  cloudRunSnapshot
	image   string
}

func (client Client) restart(ctx context.Context, services []string) error {
	fmt.Fprintf(client.Streams.Stdout, "PROJECT: %s REGION: %s\n", client.Project, client.Region)

	restarts := make([]cloudRunRestart, 0, len(services))

	for _, service := range services {
		var before cloudRunSnapshot
		var description cloudRunService

		if err := client.describe(ctx, service, &before, &description); err != nil {
			return fmt.Errorf("%s: restart preflight failed; no services updated: %w", service, err)
		}

		image, err := client.restartImage(ctx, service, description)

		if err != nil {
			return fmt.Errorf("%s: restart preflight failed; no services updated: %w", service, err)
		}

		restarts = append(restarts, cloudRunRestart{service, before, image})
	}

	var random [16]byte

	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Errorf("create restart nonce: %w", err)
	}

	nonce := hex.EncodeToString(random[:])
	suffix := "r" + nonce[:12]

	for i, restart := range restarts {
		if err := client.restartService(ctx, restart, nonce, suffix); err != nil {
			return fmt.Errorf(
				"could not restart Cloud Run services: %w\nCompleted: %s\nFailed: %s (replacement %s-%s)\nUnattempted: %s",
				err,
				serviceList(services[:i]),
				restart.service,
				restart.service,
				suffix,
				serviceList(services[i+1:]),
			)
		}
	}

	return nil
}

func (client Client) restartService(
	ctx context.Context,
	restart cloudRunRestart,
	nonce, suffix string,
) error {
	service := restart.service
	revision := service + "-" + suffix
	fmt.Fprintf(client.Streams.Stdout, "Restarting %s as %s\n", service, revision)

	var current cloudRunSnapshot

	if err := client.describe(ctx, service, &current); err != nil {
		return err
	}

	if !reflect.DeepEqual(current.Spec, restart.before.Spec) ||
		!reflect.DeepEqual(current.Metadata.Generation, restart.before.Metadata.Generation) {
		return fmt.Errorf("%s changed during restart; retry after deployment completes", service)
	}

	update := client.command("run", "services", "update", service).
		With("--image", restart.image, "--revision-suffix", suffix,
			"--update-env-vars", restartNonceName+"="+nonce, "--format=value(status.latestReadyRevisionName)")

	if err := process.Use(client.Runner).
		Run(ctx, update, process.IO{Stderr: client.Streams.Stderr}); err != nil {
		return fmt.Errorf("update Cloud Run service %s: %w", service, err)
	}

	var replacement cloudRunService

	if err := client.describe(ctx, service, &replacement); err != nil {
		return err
	}

	matched := false

	if containers := replacement.Spec.Template.Spec.Containers; len(containers) == 1 {
		for _, variable := range containers[0].Env {
			matched = matched || variable.Name == restartNonceName && variable.Value == nonce
		}
	}

	failure := fmt.Errorf(
		"%s: replacement %s failed readiness, image, or traffic verification",
		service,
		revision,
	)

	if replacement.Status.LatestReadyRevisionName != revision || !matched {
		return failure
	}

	image, err := client.restartImage(ctx, service, replacement)

	if err != nil {
		return fmt.Errorf("%w: %w", failure, err)
	}

	if image != restart.image {
		return failure
	}

	fmt.Fprintf(client.Streams.Stdout, "Ready: %s (%s)\n", service, revision)

	return nil
}

func (client Client) restartImage(
	ctx context.Context,
	service string,
	description cloudRunService,
) (string, error) {
	revision := description.Status.LatestReadyRevisionName
	generation := description.Metadata.Generation
	observed := description.Status.ObservedGeneration
	containers := description.Spec.Template.Spec.Containers
	wanted, serving := description.Spec.Traffic, description.Status.Traffic
	valid := revision != "" && description.Status.LatestCreatedRevisionName == revision &&
		generation != nil && observed != nil && *generation == *observed &&
		cloudRunReady(description.Status.Conditions) && len(containers) == 1 &&
		len(
			wanted,
		) == 1 && wanted[0].LatestRevision && wanted[0].Percent == 100 && wanted[0].Tag == nil &&
		len(
			serving,
		) == 1 && serving[0].RevisionName == revision && serving[0].Percent == 100 && serving[0].Tag == nil

	if valid {
		for _, variable := range containers[0].Env {
			if variable.Name == restartNonceName && variable.ValueFrom != nil {
				valid = false
			}
		}
	}

	if !valid {
		return "", fmt.Errorf("%s: %w", service, ErrNotRestartable)
	}

	deployed, err := client.describeRevision(ctx, revision)

	if err != nil {
		return "", err
	}

	if !cloudRunReady(deployed.Status.Conditions) ||
		!imageDigestPattern.MatchString(deployed.Status.ImageDigest) {
		return "", fmt.Errorf(
			"%s: revision %s is not ready with a pinned image digest",
			service,
			revision,
		)
	}

	return deployed.Status.ImageDigest, nil
}

func (client Client) describeRevision(ctx context.Context, name string) (cloudRunRevision, error) {
	var revision cloudRunRevision

	if err := client.Tool().DecodeCommand(
		ctx, client.command("run", "revisions", "describe", name).With("--format=json"), &revision,
	); err != nil {
		return cloudRunRevision{}, fmt.Errorf("describe Cloud Run revision %s: %w", name, err)
	}

	return revision, nil
}

func (client Client) shell(ctx context.Context, service string) error {
	if err := client.requireComponents(ctx, "shell", "beta"); err != nil {
		return err
	}

	var description cloudRunService

	if err := client.describe(ctx, service, &description); err != nil {
		return err
	}

	revision := ""

	for _, traffic := range description.Status.Traffic {
		if traffic.Percent <= 0 {
			continue
		}

		if traffic.RevisionName == "" || revision != "" && traffic.RevisionName != revision {
			return fmt.Errorf("%s: shell requires one serving revision", service)
		}

		revision = traffic.RevisionName
	}

	if revision == "" {
		return fmt.Errorf("%s: shell requires one serving revision", service)
	}

	selected, err := client.describeRevision(ctx, revision)

	if err != nil {
		return err
	}

	// The serving revision decides whether SSH is enabled; the service
	// annotation applies when the revision has none.
	enabled, found := selected.Metadata.Annotations[sshAnnotation]

	if !found {
		enabled = description.Metadata.Annotations[sshAnnotation]
	}

	if enabled != "true" {
		return fmt.Errorf(
			"%s: enable Cloud Run SSH on the service before connecting (annotation "+sshAnnotation+"=true, usually set in Terraform)",
			service,
		)
	}

	if selected.Metadata.Annotations["run.googleapis.com/execution-environment"] == "gen1" ||
		len(selected.Spec.Containers) != 1 {
		return fmt.Errorf(
			"%s: shell requires a second-generation, single-container revision",
			revision,
		)
	}

	fmt.Fprintf(
		client.Streams.Stdout,
		"PROJECT: %s REGION: %s SERVICE: %s\n",
		client.Project,
		client.Region,
		service,
	)

	return client.Tool().RunCommand(
		ctx, client.command("beta", "run", "services", "ssh", service).With("--revision", revision),
	)
}

func cloudRunReady(conditions []cloudRunCondition) bool {
	for _, condition := range conditions {
		if condition.Type == "Ready" && condition.Status == "True" {
			return true
		}
	}

	return false
}

func serviceList(list []string) string {
	if len(list) == 0 {
		return "none"
	}

	return strings.Join(list, " ")
}
