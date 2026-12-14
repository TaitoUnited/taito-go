// Package azure drives the az command-line client.
package azure

import (
	"context"
	"io"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Client runs az and the Kubernetes tools that use its credentials.
type Client struct {
	Runner  process.Runner
	Streams process.IO
	// Inherited is added to every command as the environment taken over
	// from the caller, which traces leave out.
	Inherited []string
}

// tool returns a program that uses the credentials of az.
func (client Client) tool(name string) process.Tool {
	return process.Tool{
		Name:      name,
		Inherited: client.Inherited,
		Runner:    client.Runner,
		Streams:   client.Streams,
	}
}

func (client Client) az() process.Tool {
	return client.tool("az")
}

// LoggedIn reports whether az has an active account.
func (client Client) LoggedIn(ctx context.Context) bool {
	return client.az().Succeeds(ctx, "account", "show")
}

// Login logs in interactively to tenant and selects subscription.
func (client Client) Login(ctx context.Context, tenant, subscription string) error {
	if err := client.az().Run(ctx, "login", "--tenant", tenant); err != nil {
		return err
	}

	return client.az().Run(ctx, "account", "set", "--subscription", subscription)
}

// ServicePrincipalLogin logs in a CI/CD service principal with a federated
// token, or else with a client secret, and selects subscription.
func (client Client) ServicePrincipalLogin(
	ctx context.Context,
	id, secret, token, tenant, subscription string,
) error {
	args := []string{"login", "-u", id}

	if token != "" {
		args = append(args, "--federated-token", token)
	} else if secret != "" {
		args = append(args, "-p", secret)
	}

	// az takes the credentials only as arguments; keep them out of traces.
	login := client.az().Command(append(args, "--tenant", tenant, "--service-principal")...)
	login.Redact = []string{token, secret}

	if err := client.az().RunCommand(ctx, login); err != nil {
		return err
	}

	return client.az().Run(ctx, "account", "set", "--subscription", subscription)
}

// LoginToRegistry logs Docker in to an Azure Container Registry.
func (client Client) LoginToRegistry(ctx context.Context, registry string, log io.Writer) error {
	az := client.az()
	az.Streams.Stdout = log

	return az.Run(ctx, "acr", "login", "--name", registry)
}

// Cluster selects the AKS credentials to fetch.
type Cluster struct {
	Name, ResourceGroup string
	// Admin fetches the cluster admin credentials.
	Admin bool
	// Overwrite replaces existing kubeconfig entries.
	Overwrite bool
	// ServicePrincipal converts the kubeconfig for non-interactive CI/CD
	// logins.
	ServicePrincipal bool
}

// ClusterCredentials saves the AKS credentials to the kubeconfig and runs
// kubectl once to trigger the login. The output of az goes to log, and its
// diagnostics also to the error when it fails.
func (client Client) ClusterCredentials(ctx context.Context, cluster Cluster, log io.Writer) error {
	args := []string{"aks", "get-credentials"}

	if cluster.Overwrite {
		args = append(args, "--overwrite-existing")
	}

	if cluster.Admin {
		args = append(args, "--admin")
	}

	az := client.az()
	command := az.Command(
		append(args, "--name", cluster.Name, "--resource-group", cluster.ResourceGroup)...)
	// Decline every overwrite question.
	command.Stdin = strings.NewReader(strings.Repeat("n\n", 20))

	if err := az.RunLogged(ctx, command, log); err != nil {
		return err
	}

	if cluster.ServicePrincipal {
		if err := client.tool("kubelogin").Run(ctx, "convert-kubeconfig", "-l", "spn"); err != nil {
			return err
		}
	}

	return client.tool("kubectl").Run(ctx, "version")
}

// EnsureResourceGroup creates a resource group unless it exists.
func (client Client) EnsureResourceGroup(
	ctx context.Context,
	name, region, subscription string,
) (bool, error) {
	exists, err := client.az().
		Output(ctx, "group", "exists", "--name", name, "--subscription", subscription)

	if err != nil {
		return false, err
	}

	if strings.TrimSpace(string(exists)) == "true" {
		return false, nil
	}

	return true, client.az().Run(
		ctx, "group", "create", "--name", name, "--location", region, "--subscription",
		subscription,
	)
}

// RegisterProvider registers a resource provider namespace.
func (client Client) RegisterProvider(ctx context.Context, namespace string) error {
	return client.az().Run(ctx, "provider", "register", "--namespace", namespace)
}

// PrivateAPIServer returns the private IP address and DNS name of the API
// server of a private AKS cluster.
func (client Client) PrivateAPIServer(
	ctx context.Context,
	zone, cluster string,
) (address, fqdn string, err error) {
	var nics []struct {
		IPConfigurations []struct {
			PrivateIPAddress string `json:"privateIpAddress"`
		} `json:"ipConfigurations"`
	}

	if err := client.az().Decode(
		ctx, &nics, "network", "nic", "list", "--resource-group", zone+"-"+cluster,
	); err != nil {
		return "", "", err
	}

	if len(nics) > 0 && len(nics[0].IPConfigurations) > 0 {
		address = nics[0].IPConfigurations[0].PrivateIPAddress
	}

	var aks struct {
		PrivateFQDN string `json:"privateFqdn"`
	}

	if err := client.az().
		Decode(ctx, &aks, "aks", "show", "--resource-group", zone, "--name", cluster); err != nil {
		return "", "", err
	}

	return address, aks.PrivateFQDN, nil
}

// DatabaseAccessToken returns an access token for Azure Database for
// PostgreSQL and MySQL.
func (client Client) DatabaseAccessToken(ctx context.Context) (string, error) {
	var token struct{ AccessToken string }

	if err := client.az().Decode(
		ctx, &token, "account", "get-access-token", "--resource-type", "oss-rdbms",
	); err != nil {
		return "", err
	}

	return token.AccessToken, nil
}
