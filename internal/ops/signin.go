package ops

import (
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// SignInStep is one thing that a person signs in to for an environment,
// with the commands of the provider's own tool. Taito keeps no
// credentials: each tool stores its own.
type SignInStep struct {
	// Title names what the step gives access to.
	Title string
	// Check succeeds when the step is done already, so that Run is
	// skipped. A step without it always runs: its credentials expire in
	// hours.
	Check []string
	// Run signs in. A step without it is one that Taito cannot do: Manual
	// tells the person what to run.
	Run []string
	// Password is a command whose output is the password that Run reads
	// on stdin, as docker login does.
	Password []string
	// Then are commands that follow a Run that succeeded. A failure of
	// one is a warning.
	Then [][]string
	// Manual tells what to do when Check fails and there is no Run.
	Manual string
}

// SignInOptions tell how the steps of SignIn are made.
type SignInOptions struct {
	// Container tells that the cloud CLIs run in the tools image: they
	// cannot open a browser, and docker on this computer cannot use them
	// as credential helpers.
	Container bool
}

var (
	artifactRegistry  = regexp.MustCompile(`^([a-z0-9-]+-docker\.pkg\.dev|([a-z0-9-]+\.)?gcr\.io)$`)
	elasticRegistry   = regexp.MustCompile(`^[0-9]+\.dkr\.ecr\.([a-z0-9-]+)\.amazonaws\.com$`)
	containerRegistry = regexp.MustCompile(`^([a-z0-9]+)\.azurecr\.io$`)
	eksContext        = regexp.MustCompile(`^arn:aws[a-z-]*:eks:([a-z0-9-]+):[0-9]+:cluster/(.+)$`)
	googleName        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]*$`)
)

// registryHosts returns the registries of the image references of
// config, sorted: the hosts of images.NAME.promote.
func registryHosts(config project.Effective) []string {
	var hosts []string

	for _, image := range config.Images {
		if image.Promote == nil {
			continue
		}

		for _, reference := range []string{image.Promote.From, image.Promote.To} {
			host, _, path := strings.Cut(reference, "/")

			// A reference without a host, such as library/alpine, is of
			// Docker Hub.
			if path && strings.ContainsAny(host, ".:") {
				hosts = append(hosts, host)
			}
		}
	}

	slices.Sort(hosts)

	return slices.Compact(hosts)
}

// googleProject returns the Google Cloud project that the application
// default credentials of the environment bill their requests to: the one
// of Cloud Run, of the GKE context, of a Cloud SQL proxy, of a secret or
// of the zone, in this order.
func googleProject(config project.Effective) string {
	if config.CloudRun != nil && config.CloudRun.Project != "" {
		return config.CloudRun.Project
	}

	if config.Kubernetes != nil {
		if parts := strings.Split(config.Kubernetes.Context, "_"); len(parts) == 4 &&
			parts[0] == "gke" {
			return parts[1]
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
		if proxy := config.Databases[alias].Proxy; proxy != nil && proxy.CloudSQL != nil {
			return proxy.CloudSQL.Project
		}
	}

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		if store := config.Secrets[alias].Google; store != nil && store.Project != "" {
			return store.Project
		}
	}

	if config.Zone != nil && config.Zone.Provider == project.ToolsGCP {
		return config.Zone.Name
	}

	return ""
}

// applicationDefault tells whether a tool of the environment signs in
// with the application default credentials of gcloud: Terraform, and a
// Cloud SQL proxy without a credentials file.
func applicationDefault(config project.Effective) bool {
	if len(config.Deployments.Terraform) != 0 || config.Zone != nil {
		return true
	}

	for _, database := range config.Databases {
		if proxy := database.Proxy; proxy != nil && proxy.CloudSQL != nil &&
			proxy.CloudSQL.CredentialsFile == "" {
			return true
		}
	}

	return false
}

// awsProfile returns the option of the profile that the aws commands of
// the environment use: the one of a secret. Without one aws finds the
// profile itself, as from AWS_PROFILE.
func awsProfile(config project.Effective) []string {
	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		if store := config.Secrets[alias].AWS; store != nil && store.Profile != "" {
			return []string{"--profile", store.Profile}
		}
	}

	return nil
}

// signInClouds returns the clouds that the environment signs in to: the
// ones whose CLI its settings need, the one of tools.variant, and the
// ones of its registries.
func signInClouds(config project.Effective, registries []string) map[string]bool {
	clouds := map[string]bool{}

	for _, use := range config.Clouds() {
		clouds[use.Cloud] = true
	}

	if config.Tools != nil && config.Tools.Variant != project.ToolsAll &&
		config.Tools.Variant != project.ToolsBase && config.Tools.Variant != "" {
		clouds[config.Tools.Variant] = true
	}

	for _, host := range registries {
		switch {
		case artifactRegistry.MatchString(host):
			clouds[project.ToolsGCP] = true
		case elasticRegistry.MatchString(host):
			clouds[project.ToolsAWS] = true
		case containerRegistry.MatchString(host):
			clouds[project.ToolsAzure] = true
		}
	}

	return clouds
}

// SignIn returns the steps that sign a person in for the environment of
// config, in the order to run them: the cloud, the credentials of its
// tools, the cluster and the registries. It returns no steps for an
// environment that names no cloud, cluster or registry.
func SignIn(config project.Effective, options SignInOptions) []SignInStep {
	registries := registryHosts(config)
	clouds := signInClouds(config, registries)

	var steps []SignInStep

	if clouds[project.ToolsGCP] {
		steps = append(steps, googleSignIn(config, registries, options)...)
	}

	if clouds[project.ToolsAWS] {
		steps = append(steps, awsSignIn(config, registries, options)...)
	}

	if clouds[project.ToolsAzure] {
		steps = append(steps, azureSignIn(registries, options)...)
	}

	if step, other := otherCluster(config, clouds); other {
		steps = append(steps, step)
	}

	return steps
}

func googleSignIn(
	config project.Effective,
	registries []string,
	options SignInOptions,
) []SignInStep {
	// gcloud in a container prints a URL instead of opening a browser.
	browser := []string{}

	if options.Container {
		browser = []string{"--no-launch-browser"}
	}

	steps := []SignInStep{{
		Title: "Google Cloud",
		Check: []string{"gcloud", "auth", "print-access-token", "--quiet"},
		Run:   slices.Concat([]string{"gcloud", "auth", "login"}, browser),
	}}

	if applicationDefault(config) {
		step := SignInStep{
			Title: "Google Cloud application default credentials",
			Check: []string{
				"gcloud",
				"auth",
				"application-default",
				"print-access-token",
				"--quiet",
			},
			Run: slices.Concat(
				[]string{"gcloud", "auth", "application-default", "login"},
				browser,
			),
		}

		if name := googleProject(config); googleName.MatchString(name) {
			step.Then = [][]string{
				{"gcloud", "auth", "application-default", "set-quota-project", name},
			}
		}

		steps = append(steps, step)
	}

	// gcloud names the context of a GKE cluster gke_PROJECT_LOCATION_CLUSTER.
	if config.Kubernetes != nil {
		parts := strings.Split(config.Kubernetes.Context, "_")

		if len(parts) == 4 && parts[0] == "gke" && googleName.MatchString(parts[1]) &&
			googleName.MatchString(parts[2]) && googleName.MatchString(parts[3]) {
			steps = append(steps, SignInStep{
				Title: "Kubernetes context " + config.Kubernetes.Context,
				Check: contextCheck(config.Kubernetes.Context),
				Run: []string{
					"gcloud", "container", "clusters", "get-credentials", parts[3],
					"--project", parts[1], "--location", parts[2],
				},
			})
		}
	}

	var hosts []string

	for _, host := range registries {
		if artifactRegistry.MatchString(host) {
			hosts = append(hosts, host)
		}
	}

	switch {
	case len(hosts) == 0:
	case options.Container:
		// docker on this computer cannot call a gcloud that is in the
		// image, so it gets a token, which is valid for an hour.
		for _, host := range hosts {
			steps = append(steps, SignInStep{
				Title:    "Registry " + host,
				Password: []string{"gcloud", "auth", "print-access-token", "--quiet"},
				Run: []string{
					"docker", "login", "--username", "oauth2accesstoken", "--password-stdin",
					"https://" + host,
				},
			})
		}
	default:
		steps = append(steps, SignInStep{
			Title: "Registry " + strings.Join(hosts, ", "),
			Run: []string{
				"gcloud", "auth", "configure-docker", strings.Join(hosts, ","), "--quiet",
			},
		})
	}

	return steps
}

func awsSignIn(
	config project.Effective,
	registries []string,
	options SignInOptions,
) []SignInStep {
	profile := awsProfile(config)
	login := slices.Concat([]string{"aws", "sso", "login"}, profile)

	if options.Container {
		login = append(login, "--use-device-code")
	}

	steps := []SignInStep{{
		Title: "AWS",
		Check: slices.Concat([]string{"aws", "sts", "get-caller-identity"}, profile),
		Run:   login,
	}}

	if config.Kubernetes != nil {
		if match := eksContext.FindStringSubmatch(config.Kubernetes.Context); match != nil {
			steps = append(steps, SignInStep{
				Title: "Kubernetes context " + config.Kubernetes.Context,
				Check: contextCheck(config.Kubernetes.Context),
				Run: slices.Concat(
					[]string{
						"aws",
						"eks",
						"update-kubeconfig",
						"--name",
						match[2],
						"--region",
						match[1],
					},
					profile,
				),
			})
		}
	}

	// The password of an ECR registry is valid for 12 hours.
	for _, host := range registries {
		if match := elasticRegistry.FindStringSubmatch(host); match != nil {
			steps = append(steps, SignInStep{
				Title: "Registry " + host,
				Password: slices.Concat(
					[]string{"aws", "ecr", "get-login-password", "--region", match[1]},
					profile,
				),
				Run: []string{"docker", "login", "--username", "AWS", "--password-stdin", host},
			})
		}
	}

	return steps
}

// acrUser is the user name that an Azure Container Registry takes with an
// access token as the password.
const acrUser = "00000000-0000-0000-0000-000000000000"

func azureSignIn(registries []string, options SignInOptions) []SignInStep {
	login := []string{"az", "login"}

	if options.Container {
		login = append(login, "--use-device-code")
	}

	steps := []SignInStep{{
		Title: "Azure",
		Check: []string{"az", "account", "show", "--output", "none"},
		Run:   login,
	}}

	// The token of a container registry is valid for 3 hours.
	for _, host := range registries {
		match := containerRegistry.FindStringSubmatch(host)

		switch {
		case match == nil:
		case options.Container:
			steps = append(steps, SignInStep{
				Title: "Registry " + host,
				Password: []string{
					"az", "acr", "login", "--name", match[1], "--expose-token",
					"--query", "accessToken", "--output", "tsv",
				},
				Run: []string{
					"docker", "login", "--username", acrUser, "--password-stdin", host,
				},
			})
		default:
			steps = append(steps, SignInStep{
				Title: "Registry " + host,
				Run:   []string{"az", "acr", "login", "--name", match[1]},
			})
		}
	}

	return steps
}

func contextCheck(context string) []string {
	return []string{"kubectl", "config", "get-contexts", context}
}

// otherCluster returns the step of a Kubernetes context that no step of a
// cloud adds to the kubeconfig: its name does not tell the cluster, so
// the person adds it.
func otherCluster(config project.Effective, clouds map[string]bool) (SignInStep, bool) {
	if config.Kubernetes == nil || config.Kubernetes.Context == "" {
		return SignInStep{}, false
	}

	context := config.Kubernetes.Context

	if strings.HasPrefix(context, "gke_") && len(strings.Split(context, "_")) == 4 ||
		eksContext.MatchString(context) {
		return SignInStep{}, false
	}

	manual := "add the context to your kubeconfig with the tool of the provider of the cluster"

	if clouds[project.ToolsAzure] {
		manual = "run az aks get-credentials --resource-group GROUP --name CLUSTER --context " +
			context
	}

	return SignInStep{
		Title:  "Kubernetes context " + context,
		Check:  contextCheck(context),
		Manual: manual,
	}, true
}
