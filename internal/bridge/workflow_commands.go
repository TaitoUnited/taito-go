package bridge

import "github.com/TaitoUnited/taito-go/internal/workflow"

// commandSteps are the steps of the commands that one or a few plugins
// implement on their own.
func commandSteps() []commandStep {
	var steps []commandStep

	for _, kind := range []string{"string", "uuid", "words"} {
		steps = append(
			steps,
			newStep("random-"+kind, "basic", "random", 50,
				"Print a random "+kind, randomValue(kind)),
		)
	}

	for _, plugin := range []string{"aws-ci", "azure-ci", "bitbucket-ci", "gcp-ci"} {
		steps = append(
			steps,
			newStep("deployment-start", plugin, "ci.unsupported", 50,
				"Explain that deployments start from CI/CD", (nativeStep).ciDeploymentNotSupported),
		)

		if plugin != "gcp-ci" {
			steps = append(
				steps,
				newStep("deployment-cancel", plugin, "ci.unsupported", 50,
					"Explain that deployments are cancelled in CI/CD",
					(nativeStep).ciDeploymentNotSupported),
			)
		}
	}

	steps = append(steps, databaseSteps()...)
	steps = append(steps, sqitchSteps()...)
	steps = append(steps, terraformSteps()...)
	steps = append(steps, helmSteps()...)
	steps = append(steps, dockerSteps()...)
	steps = append(steps, gcpSteps()...)
	steps = append(steps, gcpRunSteps()...)

	return append(
		steps,
		// google-global
		commandStep{
			"",
			goStep{
				Plugin:      "google-global",
				Name:        "links.authuser",
				Phase:       workflow.Before,
				Order:       50,
				Description: "Add taito_google_authuser to google.com links",
				When:        googleAuthUserApplies,
				Run:         (nativeStep).googleAuthUser,
			},
		},
		// git-global
		newStep("conventions", "git-global", "conventions", 50,
			"Print the version control conventions", (nativeStep).printGitConventions),
		newStep("env", "git-global", "branch", 50,
			"Switch to the branch of the environment", (nativeStep).switchEnvironmentBranch),
		newStep("env-list", "git-global", "branches", 50,
			"List the environment branches", (nativeStep).listEnvironmentBranches),
		newStep("env-merge", "git-global", "merge", 50,
			"Merge the environment branches", (nativeStep).mergeEnvironmentBranches),
		// template-global
		newStep("zone-create", "template-global", "zone.create", 50,
			"Copy a zone template to a new directory", (nativeStep).createZone),
		newStep("zone-apply-continue", "template-global", "zone.ready", 99,
			"Tell what to do next", (nativeStep).zoneReadyTip),
		// basic
		newStep("__help", "basic", "help", 50,
			"Print the help of a command", (nativeStep).printHelp),
		newStep("ci-run", "basic", "ci.run", 50,
			"Run the CI/CD pipeline locally", (nativeStep).runCI),
		newStep("ci-run-continue", "basic", "ci.continue", 50,
			"Continue a local CI/CD run", (nativeStep).continueCI),
		newStep("config", "basic", "config", 50,
			"Print the configuration", (nativeStep).printConfiguration),
		newStep("db-details", "basic", "db.details", 50,
			"Print the database details", (nativeStep).printDatabaseDetails),
		newStep("deployment-verify", "basic", "deployment.verify", 50,
			"Verify the deployment", (nativeStep).verifyDeployment),
		newStep("deployment-wait", "basic", "deployment.wait", 20,
			"Wait for the deployment", (nativeStep).waitForDeployment),
		newStep("env-info", "basic", "env.info", 80,
			"Print the environment details", (nativeStep).printEnvironmentInfo),
		newStep("readme", "basic", "readme", 50,
			"Print the README of Taito CLI", (nativeStep).printReadme),
		newStep("trouble", "basic", "trouble", 50,
			"Print the troubleshooting guide", (nativeStep).printTroubleshooting),
		newStep("version", "basic", "version", 50, "Print the version", (nativeStep).printVersion),
		// CI/CD
		newStep("build-prepare", "aws-ci", "ci.docker", 10,
			"Start Docker in CodeBuild", (nativeStep).startCodeBuildDocker),
		newStep("deployment-cancel", "gcp-ci", "ci.cancel", 50,
			"Cancel the running Cloud Build builds", (nativeStep).cancelCloudBuilds),
		newStep("deployment-deploy", "gcp-ci", "ci.image", 20,
			"Select the built image to deploy", (nativeStep).selectBuiltImage),
		// AWS
		newStep("artifact-build", "aws", "assets.location", 20,
			"Set the location of the static assets", (nativeStep).awsAssetsLocation),
		newStep("artifact-prepare", "aws", "assets.location", 20,
			"Set the location of the static assets", (nativeStep).awsAssetsLocation),
		newStep("artifact-prepare", "aws", "assets.publish", 70,
			"Publish the static assets", (nativeStep).awsPublishAssets),
		newStep("cdn-invalidate", "aws", "cdn.invalidate", 50,
			"Invalidate the CDN cache", (nativeStep).awsInvalidateCDN),
		newStep("deployment-deploy", "aws", "cdn.invalidate", 95,
			"Invalidate the CDN cache after the deployment", (nativeStep).awsInvalidateDeployedCDN),
		newStep("logs", "aws", "functions.logs", 50,
			"Show the function logs", (nativeStep).awsFunctionLogs),
		// Google Cloud
		newStep("env-info", "gcp-monitoring", "monitoring.channels", 50,
			"List the monitoring notification channels", (nativeStep).listMonitoringChannels),
		newStep("storage-mount", "gcp-storage", "storage.mount", 50,
			"Mount a storage bucket", (nativeStep).mountBucket),
		// npm
		newStep("build-prepare", "npm", "install", 20,
			"Install the npm libraries", (nativeStep).npmInstall),
		newStep("clean", "npm", "clean", 50, "Delete the npm libraries", (nativeStep).npmClean),
		newStep("install", "npm", "install", 50,
			"Install the npm libraries", (nativeStep).npmInstall),
		// docker-compose
		newStep("clean", "docker-compose", "containers.clean", 50,
			"Remove the images and volumes, or recreate the container of the target",
			(nativeStep).composeClean).when(composeCleanApplies),
		newStep("copy-from", "docker-compose", "container.copy-from", 50,
			"Copy a file from a container", composeCopy("copy-from")).when(ofType("container")),
		newStep("copy-to", "docker-compose", "container.copy-to", 50,
			"Copy a file to a container", composeCopy("copy-to")).when(ofType("container")),
		newStep("db-proxy", "docker-compose", "db.endpoint", 50,
			"Print the published port of the local database", (nativeStep).printComposeDatabase).
			when(func(step nativeStep) bool { return step.getenv("taito_target_env") == "local" }),
		newStep("db-recreate", "docker-compose", "databases.recreate", 50,
			"Recreate the local database containers", (nativeStep).recreateDatabases),
		newStep("down", "docker-compose", "containers.down", 50,
			"Remove the containers and their volumes", (nativeStep).composeDown),
		newStep("env-apply", "docker-compose", "restart.tip", 80,
			"Tell how to restart the containers", (nativeStep).printEnvRestartTip),
		newStep("exec", "docker-compose", "container.exec", 50,
			"Run a command in a container", (nativeStep).composeExec).when(ofType("container")),
		newStep("init", "docker-compose", "databases.prepare", 20,
			"Recreate the database containers with --clean, or wait for them to start",
			(nativeStep).prepareDatabases),
		newStep("kill", "docker-compose", "container.kill", 50,
			"Kill a container", (nativeStep).composeKill).when(ofType("container")),
		newStep("logs", "docker-compose", "container.logs", 50,
			"Follow the logs of a container", (nativeStep).composeLogs).when(ofType("container")),
		newStep("restart", "docker-compose", "containers.restart", 50,
			"Restart the containers, or the container of the target",
			(nativeStep).composeRestart).when(noTargetOrOfType("container")),
		newStep("run", "docker-compose", "container.run", 50,
			"Run a command in a new container", (nativeStep).composeRun).when(ofType("container")),
		newStep("secret-rotate", "docker-compose", "restart.tip", 80,
			"Tell how to restart the containers", (nativeStep).printRestartTip),
		newStep("shell", "docker-compose", "container.shell", 50,
			"Open a shell in a container", (nativeStep).composeShell).when(ofType("container")),
		newStep("start", "docker-compose", "containers.start", 50,
			"Start the containers, or the container of the target", (nativeStep).composeStart),
		newStep("status", "docker-compose", "containers.status", 50,
			"Show the status of the containers", (nativeStep).composeStatus),
		newStep("stop", "docker-compose", "containers.stop", 50,
			"Stop the containers, or the container of the target",
			(nativeStep).composeStop).when(noTargetOrOfType("container")),
		// kubectl
		newStep("auth", "kubectl", "kubernetes.context", 50,
			"Set the default Kubernetes context", (nativeStep).kubeAuth),
		kubeTargetStep(
			"copy-from",
			"pod.copy-from",
			"Copy a file from a pod",
			kubeWorkload("copy-from"),
			"container",
			"storage",
		),
		kubeTargetStep(
			"copy-to",
			"pod.copy-to",
			"Copy a file to a pod",
			kubeWorkload("copy-to"),
			"container",
			"storage",
		),
		newStep("dash", "kubectl", "dashboard", 50,
			"Open the k9s dashboard", (nativeStep).kubeDashboard),
		newStep("db-proxy", "kubectl", "db.proxy", 50,
			"Forward the database port until interrupted", (nativeStep).kubeDatabaseProxy).
			when(kubeProxyEnabled),
		newStep("deployment-wait", "kubectl", "pods.wait", 50,
			"Wait until the containers are ready", (nativeStep).waitForPods),
		newStep("down", "kubectl", "resources.delete", 80,
			"Delete the resources of the environment", (nativeStep).deleteProjectResources),
		kubeTargetStep(
			"edit",
			"deployment.edit",
			"Edit the deployment",
			kubeWorkload("edit"),
			"container",
		),
		newStep("env-apply", "kubectl", "kubernetes.context", 17,
			"Set the Kubernetes context", (nativeStep).useKubeContext),
		newStep("env-apply", "kubectl", "pods.restart", 80,
			"Restart the pods of the namespace", (nativeStep).restartNamespacePods),
		newStep("env-destroy", "kubectl", "namespace.delete", 51,
			"Delete the namespace", (nativeStep).deleteNamespace),
		kubeTargetStep(
			"exec",
			"pod.exec",
			"Run a command in a pod",
			kubeWorkload("exec"),
			"container",
			"storage",
		),
		kubeTargetStep(
			"forward",
			"pod.forward",
			"Forward a local port to a pod",
			(nativeStep).kubeForward,
			"container",
		),
		kubeTargetStep(
			"kill",
			"pods.kill",
			"Delete the pods of the target",
			(nativeStep).killPods,
			"container",
			"storage",
		),
		kubeTargetStep(
			"logs",
			"pod.logs",
			"Follow the logs of a pod",
			kubeWorkload("logs"),
			"container",
			"storage",
		),
		newStep("restart", "kubectl", "pods.restart", 50,
			"Delete the pods of the target, or of the environment", kubeWorkload("restart")).
			when(kubeRestartApplies),
		kubeTargetStep(
			"scale",
			"deployment.scale",
			"Scale the deployment",
			kubeWorkload("scale"),
			"container",
			"storage",
		),
		newStep("secret-delete", "kubectl", "certificates.delete", 50,
			"Delete certificate secrets for renewal", (nativeStep).deleteCertificateSecrets),
		newStep("secret-rotate", "kubectl", "kubernetes.context", 11,
			"Set the Kubernetes context", (nativeStep).useKubeContext),
		newStep("secret-rotate", "kubectl", "pods.restart", 80,
			"Restart the pods of the namespace", (nativeStep).restartNamespacePods),
		kubeTargetStep(
			"shell",
			"pod.shell",
			"Open a shell in a pod",
			kubeWorkload("shell"),
			"container",
			"storage",
		),
		kubeTargetStep(
			"show",
			"deployment.show",
			"Show the deployment",
			kubeWorkload("show"),
			"container",
		),
		newStep("status", "kubectl", "kubernetes.status", 50,
			"Show the status of the environment", kubeWorkload("status")),
		newStep("top", "kubectl", "pods.top", 50,
			"List the resource usage of the pods", (nativeStep).kubeTop),
		// ssh
		newStep("db-proxy", "ssh", "db.proxy", 20,
			"Forward the database port through SSH", (nativeStep).sshDatabaseProxy),
		newStep("shell", "ssh", "shell", 50, "Open a shell on the host", (nativeStep).sshShell),
		newStep("ssh-run", "ssh", "run", 50, "Run a command on the host", (nativeStep).sshRun),
	)
}

// kubeTargetStep is a main step of kubectl, number 50, that applies only to
// targets of types.
func kubeTargetStep(
	command, name, description string,
	run nativeHandler,
	types ...string,
) commandStep {
	return newStep(command, "kubectl", name, 50, description, run).when(ofType(types...))
}
