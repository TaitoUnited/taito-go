// Package aws drives the aws command-line client.
package aws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Client runs aws for one region and credential profile.
type Client struct {
	Runner  process.Runner
	Streams process.IO
	// Inherited is added to every command as the environment taken over
	// from the caller, which traces leave out.
	Inherited []string
	Region    string
	// Profile names the credential profile, or "" for credentials from the
	// environment or the CI/CD role.
	Profile string
}

// Profile selects the credentials: access keys in the environment, the
// default credentials of an AWS-hosted CI/CD, or the user profile of the
// organization. It returns the profile for Client.Profile, which is ""
// for credentials that aws finds by itself, and a description of the
// credentials for messages.
func Profile(getenv func(string) string) (name, description string) {
	switch {
	case getenv("AWS_ACCESS_KEY_ID") != "":
		return "", "env var key"
	case getenv("taito_mode") == "ci" && getenv("taito_ci_provider") == "aws":
		return "", "default"
	}

	for _, name := range []string{getenv("taito_provider_user_profile"), getenv("taito_organization")} {
		if name != "" {
			return name, name
		}
	}

	return "default", "default"
}

// Options returns the region and profile options of every aws command.
func (client Client) Options() []string {
	options := []string{"--region", client.Region}

	if client.Profile != "" {
		options = append(options, "--profile", client.Profile)
	}

	return options
}

// Tool returns the aws program with the region and profile options, for
// commands that this client has no method for.
func (client Client) Tool() process.Tool {
	return process.Tool{
		Name: "aws", Args: client.Options(), Inherited: client.Inherited,
		Runner: client.Runner, Streams: client.Streams,
	}
}

func (client Client) output(ctx context.Context, args ...string) (string, error) {
	output, err := client.Tool().Output(ctx, args...)
	return strings.TrimSpace(string(output)), err
}

// Configured reports whether the profile has credentials.
func (client Client) Configured(ctx context.Context) bool {
	return client.Tool().Succeeds(ctx, "configure", "list")
}

// Configure asks for the credentials of the profile.
func (client Client) Configure(ctx context.Context) error {
	return client.Tool().Run(ctx, "configure")
}

// DisableURLParameterFetch switches off fetching URL parameters, which
// turns URL values into the contents of the page. Like the Bash version, it runs without
// --profile, so it writes the profile of AWS_PROFILE, which the aws project
// plugin exports before it authenticates, or [default] when that is unset,
// as for zones. AWS CLI v2 no longer follows URL parameters by default.
func (client Client) DisableURLParameterFetch(ctx context.Context) error {
	tool := client.Tool()
	tool.Args = nil

	return tool.Run(ctx, "configure", "set", "cli_follow_urlparam", "false")
}

// UpdateKubeconfig saves the credentials of an EKS cluster under its name.
func (client Client) UpdateKubeconfig(ctx context.Context, cluster string, log io.Writer) error {
	tool := client.Tool()

	if log != nil {
		tool.Streams.Stdout = log
	}

	if err := tool.Run(
		ctx, "eks", "update-kubeconfig", "--name", cluster, "--alias", cluster,
	); err != nil {
		fmt.Fprintln(
			client.Streams.Stdout,
			"\nTIP: If you got 'NoneType object is not iterable' error, try deleting ~/.kube/config.",
		)
		fmt.Fprintln(client.Streams.Stdout, "More info: https://github.com/aws/aws-cli/issues/4843")

		return err
	}

	return nil
}

// LoginToRegistry logs Docker in to the Elastic Container Registry of host.
func (client Client) LoginToRegistry(ctx context.Context, host string) error {
	password, err := client.output(ctx, "ecr", "get-login-password")

	if err != nil {
		return err
	}

	docker := process.Tool{
		Name:      "docker",
		Inherited: client.Inherited,
		Runner:    client.Runner,
		Streams:   client.Streams,
	}
	login := docker.Command("login", "--username", "AWS", "--password-stdin", host).
		WithSecretInput([]byte(password + "\n"))

	return docker.RunCommand(ctx, login)
}

// Copy copies files to S3.
func (client Client) Copy(ctx context.Context, source, destination string, recursive bool) error {
	args := []string{"s3", "cp", source, destination}

	if recursive {
		args = append(args, "--recursive")
	}

	return client.Tool().Run(ctx, args...)
}

// Distribution returns the CloudFront distribution that serves alias, or ""
// when no distribution does.
func (client Client) Distribution(ctx context.Context, alias string) (string, error) {
	if alias == "" {
		return "", nil
	}

	// Filter in Go: a JMESPath query would have to quote the alias.
	var list struct {
		DistributionList struct {
			Items []struct {
				ID      string `json:"Id"`
				Aliases struct{ Items []string }
			}
		}
	}

	if err := client.Tool().
		Decode(ctx, &list, "--output", "json", "cloudfront", "list-distributions"); err != nil {
		return "", err
	}

	for _, distribution := range list.DistributionList.Items {
		if slices.Contains(distribution.Aliases.Items, alias) {
			return distribution.ID, nil
		}
	}

	return "", nil
}

// Invalidate invalidates paths of a CloudFront distribution.
func (client Client) Invalidate(ctx context.Context, distribution string, paths []string) error {
	if len(paths) == 0 {
		return errors.New("specify the CDN paths to invalidate")
	}

	arguments := []string{
		"cloudfront", "create-invalidation", "--distribution-id", distribution, "--paths",
	}

	return client.Tool().Run(ctx, append(arguments, paths...)...)
}
