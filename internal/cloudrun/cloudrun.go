package cloudrun

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// Client runs Cloud Run operations with gcloud in one project and region.
// The streams of its gcloud client connect the commands that stream, such
// as logs and ssh; reports go to Streams.Stdout.
type Client struct {
	gcloud.Client
	Project string
	Region  string
}

func (client Client) Run(ctx context.Context, operation string, services []string) error {
	if client.Project == "" || client.Region == "" {
		return errors.New("configure the Google Cloud project and region")
	}

	if len(services) == 0 {
		return errors.New("no Cloud Run services selected")
	}

	switch operation {
	case "status":
		return client.status(ctx, services)
	case "restart":
		return client.restart(ctx, services)
	case "logs", "shell":
		if len(services) != 1 {
			return fmt.Errorf("select one Cloud Run service for %s", operation)
		}

		if operation == "logs" {
			return client.logs(ctx, services[0])
		}

		return client.shell(ctx, services[0])
	default:
		return fmt.Errorf("unknown Cloud Run operation %q", operation)
	}
}

type cloudRunService struct {
	Metadata cloudRunMetadata      `json:"metadata"`
	Spec     cloudRunServiceSpec   `json:"spec"`
	Status   cloudRunServiceStatus `json:"status"`
}

type cloudRunServiceSpec struct {
	Template cloudRunRevisionTemplate `json:"template"`
	Traffic  []cloudRunTraffic        `json:"traffic"`
}

type cloudRunRevisionTemplate struct {
	Spec cloudRunRevisionSpec `json:"spec"`
}

type cloudRunServiceStatus struct {
	Conditions                []cloudRunCondition `json:"conditions"`
	LatestReadyRevisionName   string              `json:"latestReadyRevisionName"`
	LatestCreatedRevisionName string              `json:"latestCreatedRevisionName"`
	ObservedGeneration        *int64              `json:"observedGeneration"`
	Traffic                   []cloudRunTraffic   `json:"traffic"`
}

// command returns a gcloud command in the project and region. Options of
// the command follow with With, after the project and region.
func (client Client) command(args ...string) process.Command {
	return client.Tool().
		Command(append(args, "--project", client.Project, "--region", client.Region)...)
}

// describe describes a service and decodes the description into each of
// into. Diagnostics are captured into the error, as status describes
// services concurrently.
func (client Client) describe(ctx context.Context, service string, into ...any) error {
	data, err := client.Tool().OutputCommand(
		ctx, client.command("run", "services", "describe", service).With("--format=json"),
	)

	if err != nil {
		return fmt.Errorf("could not describe Cloud Run service '%s': %w", service, err)
	}

	for _, value := range into {
		if err := json.Unmarshal(data, value); err != nil {
			return fmt.Errorf("invalid Cloud Run response for %s: %w", service, err)
		}
	}

	return nil
}

// status describes up to four services at a time and prints one row per
// service in the given order. A service that could not be described gets a
// row with "error: MESSAGE" as its readiness, and status fails after the
// table.
func (client Client) status(ctx context.Context, services []string) error {
	rows := make([]string, len(services))
	problems := make([]error, len(services))
	limit := make(chan struct{}, 4)

	var group sync.WaitGroup

	for index, service := range services {
		group.Go(func() {
			limit <- struct{}{}

			defer func() { <-limit }()

			rows[index], problems[index] = client.statusRow(ctx, service)
		})
	}

	group.Wait()

	var report strings.Builder

	fmt.Fprintf(
		&report,
		"PROJECT: %s REGION: %s\nSERVICE\tREADY\tREVISION\n",
		client.Project,
		client.Region,
	)

	for _, row := range rows {
		report.WriteString(row)
	}

	if _, err := io.WriteString(client.Streams.Stdout, report.String()); err != nil {
		return err
	}

	if err := errors.Join(problems...); err != nil {
		return fmt.Errorf("could not read status for one or more Cloud Run services:\n%w", err)
	}

	return nil
}

func (client Client) statusRow(ctx context.Context, service string) (string, error) {
	var description cloudRunService

	if err := client.describe(ctx, service, &description); err != nil {
		return fmt.Sprintf("%s\terror: %s\t-\n", service, shortError(err)), err
	}

	// READY is Unknown both when the Ready condition is missing and when it
	// has no status, as Cloud Run reports neither for a settled service.
	ready := "Unknown"

	for _, condition := range description.Status.Conditions {
		if condition.Type == "Ready" {
			if condition.Status != "" {
				ready = condition.Status
			}

			break
		}
	}

	revision := description.Status.LatestReadyRevisionName

	if revision == "" {
		revision = "-"
	}

	return fmt.Sprintf("%s\t%s\t%s\n", service, ready, revision), nil
}

// shortError is the first line of the gcloud diagnostics of err, without
// the ERROR: prefix of gcloud, or of err when gcloud printed none.
func shortError(err error) string {
	message, _, _ := strings.Cut(cmp.Or(strings.TrimSpace(process.Stderr(err)), err.Error()), "\n")

	return strings.TrimPrefix(message, "ERROR: ")
}

// requireComponents stops when gcloud lacks one of its components that a
// command needs. gcloud would otherwise offer to install it, and install it
// without asking where its prompts are off, as in CI/CD. An installation
// of gcloud that a package manager maintains has no component list, and
// gets no check: its packages bring the components.
func (client Client) requireComponents(ctx context.Context, command string, names ...string) error {
	data, err := client.Tool().OutputCommand(ctx, client.Tool().Command(
		"components", "list", "--only-local-state", "--format=value(id)",
	))
	installed := strings.Fields(string(data))

	if err != nil || len(installed) == 0 {
		return nil //nolint:nilerr // no component list: nothing to check
	}

	var missing []string

	for _, name := range names {
		if !slices.Contains(installed, name) {
			missing = append(missing, name)
		}
	}

	if len(missing) == 0 {
		return nil
	}

	noun := "component"

	if len(missing) > 1 {
		noun = "components"
	}

	return fmt.Errorf(
		"%s needs the gcloud %s %s; install with: gcloud components install %s",
		command,
		noun,
		strings.Join(missing, " and "),
		strings.Join(missing, " "),
	)
}

// logs follows the logs of service. Log tailing is a beta command of gcloud;
// the GA "run services logs" only reads past entries.
func (client Client) logs(ctx context.Context, service string) error {
	if err := client.requireComponents(ctx, "logs", "beta", "log-streaming"); err != nil {
		return err
	}

	if err := client.describe(ctx, service); err != nil {
		return err
	}

	fmt.Fprintf(
		client.Streams.Stdout,
		"PROJECT: %s REGION: %s SERVICE: %s\n",
		client.Project,
		client.Region,
		service,
	)

	return client.Tool().
		RunCommand(ctx, client.command("beta", "run", "services", "logs", "tail", service))
}
