package bridge

import (
	"strings"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// gcpSteps are the steps of the gcp plugin, other than authentication,
// which cloudPlugins adds.
func gcpSteps() []commandStep {
	return []commandStep{
		newStep("artifact-prepare", "gcp", "assets.publish", 70,
			"Copy the function package or static assets to their storage bucket",
			(nativeStep).gcpPublishAssets).when(ofType("function", "static_content")),
		newStep("db-proxy", "gcp", "db.proxy", 50,
			"Run the Cloud SQL proxy until interrupted", (nativeStep).gcpDatabaseProxy).
			when(gcpProxyEnabled),
		newStep("env-apply", "gcp", "projects.check", 5,
			"Check that the Google Cloud projects of Terraform exist",
			(nativeStep).gcpCheckProjects).
			when(func(step nativeStep) bool {
				return step.chainHasPlugin("terraform")
			}),
		newStep(
			"env-destroy",
			"gcp",
			"cleanup.note",
			50,
			"Remind about the manual cleanup of a production-like environment",
			func(step nativeStep) error {
				step.title()
				step.note(
					"Review the project's DNS records and custom log alert rules for manual cleanup.",
				)

				return nil
			},
		).when(func(step nativeStep) bool { return productionLike(step.getenv("taito_target_env")) }),
		{"", goStep{Plugin: "gcp", Name: "db.proxy.start", Phase: workflow.Before, Order: 30,
			Description: "Run the Cloud SQL proxy while the command runs",
			When: func(step nativeStep) bool {
				return gcpProxyEnabled(step) &&
					step.getenv("taito_command_requires_db_proxy") == "true" &&
					step.getenv(database.ProxyActive) != "true"
			},
			Run: (nativeStep).gcpStartProxy}},
	}
}

// gcpPrepareApplies authenticates once per command. Cloud Run kill only
// tells to restart, so kill skips authentication when the gcp-run step is
// the only handler that applies: any other, such as kubectl or an extension
// handler, may need Google Cloud.
func gcpPrepareApplies(step nativeStep) bool {
	if commandIs(step, "kill") {
		if steps, others := step.applicableHandlers(); len(others) == 0 && len(steps) == 1 &&
			steps[0].Ref() == gcpRunKill {
			return false
		}
	}

	return step.getenv("gcp_auth_already_done") != "true"
}

// gcpPrepare authenticates gcloud: interactively before env apply, with the
// GOOGLE_APPLICATION_CREDENTIALS key when gcloud has no usable account, and
// to the Kubernetes cluster in CI/CD without its credentials. Only a gcp
// provider is prepared.
func (step nativeStep) gcpPrepare() error {
	step.set("gcp_auth_already_done", "true")

	gcp := step.getenv("taito_provider") == "gcp"
	title := sync.OnceFunc(step.title)

	if commandIs(step, "env-apply") && !step.ci() {
		title()
		step.println("Authenticating")

		if gcp {
			if err := step.gcpDisableUsageReporting(); err != nil {
				return err
			}
		}

		// Prints why it skips other providers.
		if err := step.gcloudAuthenticate(""); err != nil {
			return err
		}
	}

	// CI/CD runs without an environment need no credentials.
	if !gcp || step.ci() && step.getenv("taito_ci_no_env") == "true" {
		return nil
	}

	if key := step.getenv("GOOGLE_APPLICATION_CREDENTIALS"); key != "" {
		if err := step.gcpActivateKey(key, title); err != nil {
			return err
		}
	}

	return step.gcpClusterCredentials(title)
}

// gcpDisableUsageReporting turns off the gcloud usage reporting once per
// command. A failure only warns.
func (step nativeStep) gcpDisableUsageReporting() error {
	if step.getenv("gcp_usage_reporting_disabled") == "true" {
		return nil
	}

	step.set("gcp_usage_reporting_disabled", "true")

	_, err := step.gcloudClient().
		Tool().
		Output(step.ctx, "config", "set", "disable_usage_reporting", "True")

	if process.IsInterrupted(step.ctx, err) {
		return err
	}

	if err != nil {
		step.println("WARNING: Disabling gcloud usage reporting failed: " + err.Error())
	}

	return nil
}

// gcpAccount is the active gcloud account, or "" when there is none or it
// cannot be read.
func (step nativeStep) gcpAccount() (string, error) {
	account, err := step.gcloudClient().Account(step.ctx)

	if process.IsInterrupted(step.ctx, err) {
		return "", err
	}

	// A failed query reads as no account.
	if err != nil {
		account = ""
	}

	if step.verbose() {
		step.println("gcloud account: " + account)
	}

	return account, nil
}

// gcpActivateKey activates the service account key unless gcloud already
// has an account. A workload identity (*.svc.id.goog), such as that of a
// GitHub Actions runner on GKE, is kept only when it can read the zone
// project; runners whose identity has no access to it use the key.
func (step nativeStep) gcpActivateKey(key string, title func()) error {
	if step.verbose() {
		step.println("GOOGLE_APPLICATION_CREDENTIALS: " + key)
	}

	if err := step.gcpDisableUsageReporting(); err != nil {
		return err
	}

	account, err := step.gcpAccount()

	if err != nil {
		return err
	}

	if account != "" && !strings.HasSuffix(account, ".svc.id.goog") {
		return nil
	}

	if account != "" {
		works, err := step.gcpWorkloadIdentityWorks()

		if err != nil || works {
			return err
		}
	}

	title()
	step.println("Authenticating with key " + key)

	if err := step.gcloud("auth", "activate-service-account", "--key-file="+key); err != nil {
		return err
	}

	step.println("Authenticated")

	if registry := step.getenv("taito_container_registry"); strings.Contains(registry, ".pkg.dev") {
		host, _, _ := strings.Cut(registry, "/")
		step.println("Configure docker for GCP: " + host)

		return step.gcloud("auth", "configure-docker", host, "--quiet")
	}

	return nil
}

// gcpWorkloadIdentityWorks reports whether the active workload identity can
// read the zone project.
func (step nativeStep) gcpWorkloadIdentityWorks() (bool, error) {
	zone := step.getenv("taito_zone")

	if zone == "" {
		return false, nil
	}

	_, err := step.gcloudClient().
		Tool().
		Output(step.ctx, "projects", "describe", zone, "--format=value(projectId)", "--quiet")

	if process.IsInterrupted(step.ctx, err) {
		return false, err
	}

	return err == nil, nil
}

// gcpClusterCredentials fetches the Kubernetes credentials in CI/CD when
// the kubeconfig has no user for the cluster. GOOGLE_SQL_PROXY_CREDENTIALS
// skips them: such jobs reach the database through the Cloud SQL proxy
// with their own key, and skipping gcloud avoids its IPv6 connection
// problems.
func (step nativeStep) gcpClusterCredentials(title func()) error {
	cluster := step.getenv("kubernetes_name")

	if !step.ci() || cluster == "" || step.getenv("gcp_kubernetes_enabled") == "false" ||
		step.getenv("GOOGLE_SQL_PROXY_CREDENTIALS") != "" ||
		step.kubeconfigHasUser(step.kubeUser()) {
		return nil
	}

	account, err := step.gcpAccount()

	if err != nil {
		return err
	}

	title()

	if account == "" {
		step.println(
			"WARNING: gcloud has no account, so the credentials of Kubernetes cluster "+cluster+" were not fetched.",
			"Set GOOGLE_APPLICATION_CREDENTIALS to a service account key in the CI/CD settings.",
		)

		return nil
	}

	step.println("Getting GCP credentials for Kubernetes access")

	return step.gcloudClient().ClusterCredentials(
		step.ctx, gcloudAuth(step.ctx, step.getenv, "", step.stdin(), step.streams.Stdout),
	)
}

// gcpProxyEnabled reports whether the Cloud SQL proxy serves the database:
// the provider is gcp, the database is a Cloud SQL instance rather than a
// container, and the opt-in Kubernetes proxy of kubectl is not enabled, so
// only one of the two proxies applies.
func gcpProxyEnabled(step nativeStep) bool {
	return step.getenv("taito_provider") == "gcp" &&
		step.getenv("gcp_db_proxy_enabled") != "false" &&
		!kubeProxyEnabled(step) &&
		step.getenv("database_instance") != "" &&
		step.dbProxyTarget() == ""
}

// cloudSQLProxy is the Cloud SQL proxy of the database instance on port.
func (step nativeStep) cloudSQLProxy(port string) (process.Command, error) {
	return database.CloudSQLProxy{
		Project: step.getenv("taito_zone"),
		Region:  step.getenv("taito_provider_region"),
		Instance: step.getenv(
			"database_instance",
		),
		Port:    port,
		Address: portForwardBindAddress(step.getenv),
		CredentialsFile: step.getenv(
			"GOOGLE_SQL_PROXY_CREDENTIALS",
		),
		Options: strings.Fields(step.getenv("gcp_db_proxy_opts")),
	}.Command()
}

// gcpDatabaseProxy runs the Cloud SQL proxy in the foreground until it is
// interrupted. The only argument can set the local port; it has no options.
func (step nativeStep) gcpDatabaseProxy() error {
	if len(step.args) > 1 || strings.HasPrefix(step.first(), "-") {
		return step.usageError("db proxy[:TARGET][:ENV] [PORT]", step.args)
	}

	command, err := step.cloudSQLProxy(step.announceDBProxy())

	if err != nil {
		return err
	}

	return step.run(command)
}

// gcpStartProxy runs the rest of the command while the Cloud SQL proxy
// serves its database.
func (step nativeStep) gcpStartProxy() error {
	step.title()
	step.println("Starting Cloud SQL database proxy")
	command, err := step.cloudSQLProxy(step.getenv("database_port"))

	if err != nil {
		return err
	}

	return step.aroundProxies(database.CloudSQLReadyMessage, command)
}

// gcpCheckProjects checks that the Google Cloud projects of the environment
// and of uptime monitoring exist before Terraform applies them, as Terraform
// does not create them. An organization id marks a project of its own;
// without one, the resources live in an existing project, such as the zone.
func (step nativeStep) gcpCheckProjects() error {
	var projects []string

	if step.getenv("taito_provider") == "gcp" && step.getenv("taito_provider_org_id") != "" {
		if err := step.require("taito_resource_namespace_id"); err != nil {
			return err
		}

		projects = append(projects, step.getenv("taito_resource_namespace_id"))
	}

	if step.getenv("taito_uptime_provider") == "gcp" &&
		step.getenv("taito_uptime_provider_org_id") != "" {
		if namespace := step.getenv("taito_uptime_namespace_id"); namespace != "" {
			projects = append(projects, namespace)
		} else {
			step.note(
				"Skipping the uptime monitoring project check: taito_uptime_namespace_id is not set",
			)
		}
	}

	if len(projects) == 0 {
		return nil
	}

	step.println("Ensuring required GCP projects exist: " + strings.Join(projects, " "))

	// taito_state_bucket can name the variable that holds the bucket.
	bucket := step.getenv("taito_state_bucket")

	if bucket == "taito_resource_namespace_prefix_sha1sum" {
		bucket = step.getenv(bucket)
	}

	for _, project := range projects {
		if err := step.gcloudClient().CheckProject(step.ctx, project, bucket); err != nil {
			return err
		}
	}

	return nil
}

// gcpPublishAssets copies the function package or the static assets of the
// target to their storage bucket, with the image tag in the path, unless
// the images were not built. A target that is both a function and static
// content is published as a function, like Bash did.
func (step nativeStep) gcpPublishAssets() error {
	if err := step.require("taito_target", "taito_project", "taito_zone"); err != nil {
		return err
	}

	switch {
	case imagesExist():
		step.note("Skipping asset publishing: the images already exist (taitoflag_images_exist)")
		return nil
	case step.ciSkipsBuild():
		step.note("Skipping asset publishing: CI/CD does not build (ci_exec_build=false)")
		return nil
	}

	// The Terraform deployment of CI/CD uses the -untested tag, as images do.
	tag := step.first()
	assets := gcloud.Assets{
		Target:      step.getenv("taito_target"),
		ImageTag:    tag,
		UntestedTag: step.untestedImage(tag) != tag,
	}

	switch cdn := step.getenv("taito_cdn_project_path"); {
	case step.targetOfType("function"):
		assets.Type, assets.Bucket, assets.Prefix = "function", step.getenv(
			"taito_functions_bucket",
		), step.getenv(
			"taito_functions_path",
		)
	case cdn == "" || cdn == "-":
		step.note("No need for copying assets to storage bucket: taito_cdn_project_path is not set")
		return nil
	default:
		assets.Type, assets.Bucket, assets.Prefix = "static_content", step.getenv(
			"taito_static_assets_bucket",
		), step.getenv(
			"taito_static_assets_path",
		)
	}

	commands, err := assets.Commands("")

	if err != nil {
		return err
	}

	for _, command := range commands {
		step.println(
			"Copying " + assets.Target + " assets to " + command.Arguments[len(command.Arguments)-1],
		)

		if err := step.run(command); err != nil {
			return err
		}
	}

	return nil
}
