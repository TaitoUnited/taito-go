// Package gcloud drives the gcloud command-line client.
package gcloud

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

var namePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

// Client runs gcloud in Directory.
type Client struct {
	Directory string
	Runner    process.Runner
	Streams   process.IO
}

// Tool returns the gcloud program of the client.
func (client Client) Tool() process.Tool {
	return process.Tool{
		Name:      "gcloud",
		Directory: client.Directory,
		Runner:    client.Runner,
		Streams:   client.Streams,
	}
}

type Auth struct {
	Project     string
	Environment string
	Mode        string
	Cluster     string
	Location    string
	Regional    bool
	BeforeInit  func() error
	// Command is the command that the reset hint names; taito by default.
	Command string
}

// Account returns the active gcloud account, or "" when none is set. Args
// such as --project are added to the query.
func (client Client) Account(ctx context.Context, args ...string) (string, error) {
	data, err := client.Tool().
		Output(ctx, slices.Concat([]string{"config", "get-value", "account", "--quiet"}, args)...)

	if account := strings.TrimSpace(string(data)); account != "(unset)" {
		return account, err
	}

	return "", err
}

// ClusterCredentials saves the kubeconfig credentials of the cluster.
func (client Client) ClusterCredentials(ctx context.Context, auth Auth) error {
	if !namePattern.MatchString(auth.Project) || !namePattern.MatchString(auth.Cluster) ||
		!namePattern.MatchString(auth.Location) {
		return errors.New(
			"configure the Google Cloud project and the Kubernetes cluster name and location",
		)
	}

	location := "--zone"

	if auth.Regional {
		location = "--region"
	}

	return client.Tool().Run(ctx, "container", "clusters", "get-credentials", auth.Cluster,
		"--project", auth.Project, location, auth.Location)
}

// CheckProject fails when project cannot be read. The error names the
// Terraform state bucket, when known, as the place to look next.
func (client Client) CheckProject(ctx context.Context, project, stateBucket string) error {
	if !namePattern.MatchString(project) {
		return fmt.Errorf("invalid Google Cloud project %q", project)
	}

	if _, err := client.Tool().Output(ctx, "projects", "describe", project); err != nil {
		if process.IsInterrupted(ctx, err) {
			return err
		}

		if stateBucket == "" {
			return fmt.Errorf(
				"cannot access Google Cloud project %q. Check its billing account and user permissions: %w",
				project,
				err,
			)
		}

		return fmt.Errorf(
			"cannot access Google Cloud project %q. Check its billing account, user permissions, and Terraform state bucket %q: %w",
			project,
			stateBucket,
			err,
		)
	}

	return nil
}
