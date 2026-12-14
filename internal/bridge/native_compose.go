package bridge

import (
	"errors"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// The steps of the docker-compose plugin, which runs the project with
// Docker Compose. The Go Compose client runs the operations where it can:
// in CI/CD directly, otherwise queued for the host. Remote Docker hosts,
// local service overrides and the options that the client does not support
// run host scripts instead, as the Bash plugin did.

// composeNative reports whether the Go Compose client runs operation with
// args.
func (step nativeStep) composeNative(operation string, args []string) bool {
	if step.getenv("docker_compose_local_services") != "" ||
		step.getenv("taito_host") != "" && step.getenv("taito_env") != "local" ||
		!step.ci() &&
			(step.getenv("taito_go_host_executable") == "" || step.getenv("taito_run_fg") == "") {
		return false
	}

	switch operation {
	case "start":
		for _, option := range args {
			switch option {
			case "--prod":
			case "--clean", "-b", "--background":
				if step.getenv("taito_target") != "" {
					return false
				}
			default:
				return false
			}
		}

		return true
	case "exec", "shell", "logs":
		return step.getenv("docker_run") == ""
	case "copy-to", "copy-from", "run":
		return true
	}

	return len(args) == 0
}

// runComposeAction runs action in CI/CD and queues it for the host
// otherwise.
func (step nativeStep) runComposeAction(action composeAction) error {
	request := action.request()
	plan, err := request.Plan(process.Interactive(step.streams.Stdout))

	if err != nil {
		return err
	}

	if !step.ci() {
		return queueHostAction(step.getenv, action)
	}

	for _, command := range plan {
		if err := step.run(command); err != nil {
			return err
		}
	}

	return nil
}

// compose runs operation with args through the Go Compose client, or runs
// the host script that script returns for the Compose file, which is
// prepared, or created when create is set.
func (step nativeStep) compose(
	operation string,
	args []string,
	create bool,
	script func(file string) string,
) error {
	if step.composeNative(operation, args) {
		action, err := composeActionFromEnv(step.getenv, append([]string{operation}, args...))

		if err != nil {
			return err
		}

		return step.runComposeAction(action)
	}

	file, err := step.composeFile(create)

	if err != nil {
		return err
	}

	return step.onHost(script(file))
}

// service is the Compose service of the target.
func (step nativeStep) service() string {
	return composeService(step.getenv, step.getenv("taito_target"))
}

// hostScript joins the lines of a host script like the Bash handlers
// indented them.
func hostScript(lines ...string) string {
	return "\n  " + strings.Join(lines, "\n  ") + "\n"
}

// composeLine is a docker compose command of file.
func composeLine(file string, args ...string) string {
	return "docker compose -f " + process.Quote(file) + " " + process.QuoteArgs(args)
}

// recreateLines stop, remove, rebuild and start the container of service.
func recreateLines(file, service string) []string {
	return []string{
		composeLine(file, "stop", service),
		composeLine(file, "rm", "--force", service),
		composeLine(file, "up", "--force-recreate", "--build", "--no-start", service),
		composeLine(file, "start", service),
	}
}

// podName is the container that podLine finds, failing with a clear message
// when no container matches.
const podName = `"${pod:?container of the target is not running}"`

// podLine sets pod to the name of the first container of service whose
// name contains -index.
func podLine(service, index string) string {
	return `pod=$(docker container ls --format "table {{.Names}}" | grep -F -e ` + process.Quote(
		service,
	) +
		` | grep -F -e ` + process.Quote(
		"-"+index,
	) + ` | head -n1)`
}

// takeIndex splits a leading instance index from args, like the Bash
// handlers.
func takeIndex(args []string) (string, []string) {
	if len(args) > 0 && args[0] != "" && strings.Trim(args[0], "0123456789") == "" {
		return args[0], args[1:]
	}

	return "", args
}

// composeFile prepares the Compose file and returns its name:
// docker-compose.yaml, or docker-compose.yaml.tmp with the services of
// docker_compose_local_services (NAME:PORT) removed and served from the
// host through a copy of docker-nginx.conf. An existing copy is kept
// unless create is set.
func (step nativeStep) composeFile(create bool) (string, error) {
	services := strings.Fields(step.getenv("docker_compose_local_services"))

	if len(services) == 0 {
		return "docker-compose.yaml", nil
	}

	const file = "docker-compose.yaml.tmp"

	if !create && fileExists(file) {
		return file, nil
	}

	yaml, err := os.ReadFile("docker-compose.yaml")

	if err != nil {
		return "", err
	}

	// Bash ignored a missing nginx configuration.
	nginx, nginxErr := os.ReadFile("docker-nginx.conf")
	lines := strings.SplitAfter(string(yaml), "\n")

	for i, line := range lines {
		lines[i] = strings.Replace(line, "docker-nginx.conf:", "docker-nginx.conf.tmp:", 1)
	}

	for _, service := range services {
		name, port := service, service

		if i := strings.LastIndex(service, ":"); i >= 0 {
			name, port = service[:i], service[i+1:]
		}

		lines = removeService(lines, name)
		nginx = regexp.MustCompile(regexp.QuoteMeta(name)+":.*;").
			ReplaceAllLiteral(nginx, []byte("host.docker.internal:"+port+";"))
	}

	write := func(path, content string) error {
		return fsutil.WriteAtomic(path, 0o644, func(w io.Writer) error {
			_, err := io.WriteString(w, content)
			return err
		})
	}

	if nginxErr == nil {
		if err := write("docker-nginx.conf.tmp", string(nginx)); err != nil {
			return "", err
		}
	}

	return file, write(file, strings.Join(lines, ""))
}

// removeService removes the lines from "  NAME:" to the next empty line,
// like sed "/^  NAME:\r*$/,/^\r*$/d".
func removeService(lines []string, name string) []string {
	start := regexp.MustCompile(`^  ` + regexp.QuoteMeta(name) + `:\r*$`)
	removing := false

	return slices.DeleteFunc(lines, func(line string) bool {
		line = strings.TrimSuffix(line, "\n")

		switch {
		case removing:
			removing = strings.Trim(line, "\r") != ""
			return true
		case start.MatchString(line):
			removing = true
			return true
		}

		return false
	})
}

// composeStart starts the containers, or the container of the target.
func (step nativeStep) composeStart() error {
	return step.compose(
		"start",
		step.args,
		false,
		func(file string) string { return step.startScript(file, step.args) },
	)
}

// startScript is the host script that starts the containers.
func (step nativeStep) startScript(file string, args []string) string {
	options := " " + strings.Join(args, " ") + " "
	dockerfile := "Dockerfile"

	if strings.Contains(options, " --prod ") {
		dockerfile = "Dockerfile.build"
	}

	command := []string{"up"}

	if step.getenv("taito_target") != "" {
		command = []string{"start", step.service()}
	}

	if strings.Contains(options, " --clean ") {
		command = append(
			command,
			"--force-recreate",
			"--build",
			"--remove-orphans",
			"--renew-anon-volumes",
		)
	}

	if slices.Contains(args, "-b") || slices.Contains(args, "--background") ||
		step.getenv("taito_target_env") != "local" {
		command = append(command, "--detach")
	}

	var lines []string

	if strings.Contains(options, " --restart ") {
		lines = append(lines, composeLine(file, "stop"))
	}

	if strings.Contains(options, " --init ") &&
		listed(step.getenv("taito_containers"), "database") {
		// Run 'taito init' once the database container runs. It has no
		// health check, hence the sleeps.
		init := step.taitoCommand([]string{"-q"}, "init")
		lines = append(lines, `function init() {
    count=0
    sleep 5
    while [ $count -lt 3000 ] && \
          [ -z "$(docker ps -q --filter 'status=running' --filter `+process.Quote("name="+step.getenv("taito_project")+"-database")+`)" ]
    do
      sleep 2
      count=$((${count}+1))
    done
    sleep 10
    export taito_command_root_context=`+process.Quote(step.getenv("taito_command_root_context"))+`
    export taito_command_context='init'
    `+process.QuoteArgs(init.Arguments)+` | cat
  }
  init &`)
	}

	return hostScript(append(lines, "dockerfile="+dockerfile+" "+composeLine(file, command...))...)
}

// composeRestart restarts the container of the target, or stops and starts
// all containers.
func (step nativeStep) composeRestart() error {
	if step.getenv("taito_target") != "" {
		return step.compose("restart", step.args, true, func(file string) string {
			return hostScript(composeLine(file, "restart", step.service()))
		})
	}

	args := append(slices.Clone(step.args), "--restart")

	return step.compose(
		"restart",
		step.args,
		false,
		func(file string) string { return step.startScript(file, args) },
	)
}

func (step nativeStep) composeStop() error {
	if step.hasArg("--down") {
		step.println(
			"ERROR: '" + commandName() + " stop --down' is deprecated. Run '" + commandName() + " down' instead.",
		)

		return ExitStatus(1)
	}

	return step.compose("stop", step.args, false, func(file string) string {
		if step.getenv("taito_target") == "" {
			return hostScript(composeLine(file, "stop"))
		}

		return hostScript(composeLine(file, "stop", step.service()))
	})
}

func (step nativeStep) composeStatus() error {
	return step.compose(
		"status",
		step.args,
		false,
		func(file string) string { return hostScript(composeLine(file, "ps")) },
	)
}

func (step nativeStep) composeDown() error {
	return step.compose(
		"down",
		step.args,
		false,
		func(file string) string { return hostScript(composeLine(file, "down", "-v")) },
	)
}

// composeCleanApplies cleans all containers, or the container of a
// container target that is one of taito_targets.
func composeCleanApplies(step nativeStep) bool {
	target := step.getenv("taito_target")
	return target == "" || step.inTargets(target) && step.targetOfType("container")
}

// composeClean removes the images and volumes, or recreates the container
// of the target.
func (step nativeStep) composeClean() error {
	if step.getenv("taito_target") != "" {
		return step.compose("clean", step.args, false, func(file string) string {
			return hostScript(recreateLines(file, step.service())...)
		})
	}

	step.println("Docker will remove images and volumes after taito-cli has exited")

	return step.compose("clean", step.args, false, func(file string) string {
		return hostScript(
			composeLine(file, "down", "--rmi", "local", "--volumes", "--remove-orphans"),
		)
	})
}

// composeExec runs a command in the container of the target.
func (step nativeStep) composeExec() error {
	_, command := takeIndex(step.args)
	return step.execIn("exec", command)
}

// composeShell opens a shell in the container of the target.
func (step nativeStep) composeShell() error {
	return step.execIn("shell", []string{"/bin/sh"})
}

// execIn runs command in the container of the target, or in a new
// container when docker_run is set.
func (step nativeStep) execIn(operation string, command []string) error {
	if step.getenv("docker_run") != "" {
		return step.runIn(command)
	}

	index, _ := takeIndex(step.args)

	return step.compose(operation, step.args, false, func(string) string {
		return hostScript(`exec_opts=
  if [ -t 1 ]; then
    exec_opts="-it"
  fi`, podLine(step.service(), index), "docker exec ${exec_opts} "+podName+" "+process.QuoteArgs(command))
	})
}

// composeRun runs the command of the arguments, after an optional instance
// index, in a new container of the target.
func (step nativeStep) composeRun() error {
	_, command := takeIndex(step.args)
	return step.runIn(command)
}

// runIn runs command in a new container of the target, without its
// dependencies.
func (step nativeStep) runIn(command []string) error {
	if len(command) == 0 {
		return errors.New("a command is required for Compose run")
	}

	if step.composeNative("run", nil) {
		return step.runComposeAction(
			composeAction{
				Kind:    "compose",
				Action:  "run",
				Service: step.service(),
				Command: command,
			},
		)
	}

	file, err := step.composeFile(true)

	if err != nil {
		return err
	}

	args := append(
		[]string{"run", "--no-deps", "--entrypoint", command[0], step.service()},
		command[1:]...)

	return step.onHost(hostScript(composeLine(file, args...)))
}

// composeLogs follows the logs of the container of the target.
func (step nativeStep) composeLogs() error {
	return step.compose("logs", step.args, false, func(string) string {
		return hostScript(
			podLine(step.service(), step.first()),
			"docker logs -f --tail 400 "+podName,
		)
	})
}

// composeCopy copies a file to or from the container of the target.
func composeCopy(operation string) nativeHandler {
	return func(step nativeStep) error {
		index, paths := takeIndex(step.args)

		if err := workload.ValidateCopyPaths(paths); err != nil {
			return err
		}

		return step.compose(operation, step.args, false, func(string) string {
			source, destination := process.Quote(paths[0]), process.Quote(paths[1])

			if operation == "copy-from" {
				source = podName + ":" + source
			} else {
				destination = podName + ":" + destination
			}

			return hostScript(podLine(step.service(), index), "docker cp "+source+" "+destination)
		})
	}
}

// composeKill kills the container of the target. Remote environments are
// restarted instead, so the step only tells so.
func (step nativeStep) composeKill() error {
	if step.getenv("taito_env") != "local" {
		step.println("Please use restart instead of kill")
		return nil
	}

	return step.onHost(hostScript(podLine(step.service(), step.first()), "docker kill "+podName))
}

// printEnvRestartTip tells how to restart the containers of a remote
// environment after env apply.
func (step nativeStep) printEnvRestartTip() error {
	if step.getenv("taito_env") == "local" {
		step.println("Restart not required for local environment")
		return nil
	}

	return step.printRestartTip()
}

// printRestartTip tells how to restart the containers for new secrets.
func (step nativeStep) printRestartTip() error {
	step.println(
		"",
		"You may need to restart at least some of the containers to deploy the",
		"new secrets. For example:",
		"",
		"$ "+commandName()+" restart:server",
		"$ "+commandName()+" restart",
		"",
	)

	return nil
}
