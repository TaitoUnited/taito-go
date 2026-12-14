package bridge

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cloudrun"
	"github.com/TaitoUnited/taito-go/internal/gcloud"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/workflow"
)

// gcpRunKill is the reference of the kill step of gcp-run, which needs no
// Google Cloud authentication.
const gcpRunKill = workflow.RefPrefix + "gcp-run/kill.unsupported"

// gcpRunSteps are the steps of the gcp-run plugin. The services are in
// taito_zone and taito_provider_region, named by gcpRunService.
func gcpRunSteps() []commandStep {
	return []commandStep{
		newStep("kill", "gcp-run", "kill.unsupported", 40,
			"Explain that Cloud Run instances cannot be killed", (nativeStep).cloudRunKill),
		newStep("logs", "gcp-run", "service.logs", 40,
			"Follow the logs of the Cloud Run service", cloudRunOperation("logs")),
		newStep(
			"restart",
			"gcp-run",
			"services.restart",
			40,
			"Replace the revisions of the Cloud Run services with the deployed images, setting a new TAITO_RESTART_NONCE",
			cloudRunOperation("restart"),
		),
		newStep("shell", "gcp-run", "service.shell", 40,
			"Connect to the Cloud Run service with SSH", cloudRunOperation("shell")),
		newStep("status", "gcp-run", "services.status", 40,
			"Show the readiness and revisions of the Cloud Run services",
			cloudRunOperation("status")),
	}
}

// cloudRunOperation runs a Cloud Run operation on the selected services.
func cloudRunOperation(operation string) nativeHandler {
	return func(step nativeStep) error {
		services, err := step.cloudRunServices(operation)

		if err != nil {
			return err
		}

		client := cloudrun.Client{
			Client:  gcloud.Client{Runner: step.runner, Streams: step.interactiveStreams()},
			Project: step.getenv("taito_zone"), Region: step.getenv("taito_provider_region"),
		}

		return step.cloudRunFailure(client.Run(step.ctx, operation, services))
	}
}

// cloudRunKill only tells to restart instead. It needs no configuration and
// succeeds, so that the kill handlers of other plugins still run.
func (step nativeStep) cloudRunKill() error {
	restart := commandName() + " restart"

	for _, part := range []string{step.getenv("taito_target"), step.getenv("taito_target_env")} {
		if part != "" {
			restart += ":" + part
		}
	}

	step.note(
		"NOTE: Cloud Run service instances cannot be killed.",
		"Use '"+restart+"' to replace the service revision instead.",
	)

	return nil
}

// cloudRunServices checks the arguments of operation and returns the
// services of the target, or of every container without a target.
func (step nativeStep) cloudRunServices(operation string) ([]string, error) {
	target := step.getenv("taito_target")

	if err := step.cloudRunArguments(operation, target); err != nil {
		return nil, err
	}

	if err := step.require(
		"taito_zone", "taito_provider_region", "taito_project", "taito_target_env",
	); err != nil {
		return nil, err
	}

	steps, _ := step.applicableHandlers()

	if slices.ContainsFunc(
		steps,
		func(other goStep) bool { return other.Plugin == "kubectl" || other.Plugin == "docker-compose" },
	) {
		return nil, step.fail("Enable only one runtime plugin per environment.")
	}

	if target != "" && !step.targetOfType("container") &&
		step.getenv(project.CloudRunServiceVariable(target)) == "" {
		return nil, step.cloudRunTargetError(target)
	}

	targets := strings.Fields(cmp.Or(target, step.getenv("taito_containers")))
	services := make([]string, len(targets))

	for i, name := range targets {
		services[i] = step.gcpRunService(name)
	}

	if len(services) == 0 {
		return nil, step.fail("No Cloud Run containers configured.")
	}

	return services, nil
}

// cloudRunArguments rejects the arguments of operation, which takes none,
// and a missing target of logs and shell.
func (step nativeStep) cloudRunArguments(operation, target string) error {
	instances := map[string]string{
		"logs":    "the logs cover every instance",
		"restart": "it replaces every instance",
		"shell":   "Cloud Run selects the instance",
	}

	switch {
	case (operation == "logs" || operation == "shell") && target == "":
		return step.fail("Select a target: 'taito " + operation + ":TARGET:ENV'.")
	case len(step.args) == 0:
		return nil
	case instances[operation] != "" && step.args[0] != "" && strings.Trim(step.args[0], "0123456789") == "":
		return step.fail(
			"Cloud Run " + operation + " does not support instance indexes; " + instances[operation] + ".",
		)
	default:
		return step.fail("Cloud Run " + operation + " does not accept arguments.")
	}
}

// cloudRunTargetError rejects a target that is not a container. Functions
// are Cloud Functions, and Taito has no Cloud Run job targets.
func (step nativeStep) cloudRunTargetError(target string) error {
	for _, kind := range []string{"function", "static_content", "database"} {
		if step.isTargetOfType(target, kind) {
			return step.fail("Target '" + target + "' is a " + strings.ReplaceAll(kind, "_", " ") +
				"; Cloud Run commands support containers only.")
		}
	}

	return step.fail("Unknown Cloud Run container '" + target + "'.")
}

// gcpRunService is the Cloud Run service of target: its
// gcp_run_service_TARGET setting, or TAITO_PROJECT-ENV-TARGET as the Google
// Terraform project resources module names it.
func (step nativeStep) gcpRunService(target string) string {
	return cmp.Or(step.getenv(project.CloudRunServiceVariable(target)),
		step.getenv("taito_project")+"-"+step.getenv("taito_target_env")+"-"+target)
}

// cloudRunFailure reports a failed operation with its exit status. Logs
// and shell stream the diagnostics of gcloud, so their own failures only
// keep the status.
func (step nativeStep) cloudRunFailure(err error) error {
	if err == nil || process.IsInterrupted(step.ctx, err) {
		return statusOf(err)
	}

	//nolint:errorlint // Only an unwrapped command failure streamed its stderr.
	if failure, ok := err.(*process.Error); ok && len(failure.Stderr) == 0 {
		return statusOf(err)
	}

	var hints []string

	if errors.Is(err, cloudrun.ErrNotRestartable) {
		hints = append(
			hints,
			"Check '"+commandName()+" status:"+step.getenv(
				"taito_target_env",
			)+"' and Cloud Run traffic settings.",
		)
	}

	code := ExitStatus(1)
	_ = errors.As(statusOf(err), &code)
	_ = step.fail(sentence(err.Error()), hints...)

	return code
}

// sentence formats a Go error message like the other errors of the step:
// it starts with a capital letter, unless it starts with the name of a
// service or revision ("NAME: ..."), and one line ends with a period.
func sentence(message string) string {
	if first, _, _ := strings.Cut(message, " "); message != "" && !strings.HasSuffix(first, ":") {
		message = strings.ToUpper(message[:1]) + message[1:]
	}

	if !strings.Contains(message, "\n") && !strings.HasSuffix(message, ".") {
		message += "."
	}

	return message
}
