package bridge

import (
	"cmp"
	"os"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/workload"
)

// publishPorts publishes the host port of a database proxy or port forward.
func (launch *host) publishPorts(pipeToLess bool) error {
	setenv("taito_db_proxy_host_port", "")

	if pipeToLess || slices.Contains(launch.commandArgs(), "--help") {
		return nil
	}

	switch launch.commandName() {
	case "db-proxy":
		if os.Getenv("taito_target_env") == "local" {
			return nil
		}

		port := ""

		if args := launch.commandArgs(); len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			port = args[0]
		}

		proxyPort := cmp.Or(port, os.Getenv("database_proxy_port"), os.Getenv("database_port"))

		if proxyPort == "" {
			return nil
		}

		hostPort, err := workload.ParseTCPPort(proxyPort)

		if err != nil {
			return launch.fail("ERROR: Database proxy ports must be between 1 and 65535.")
		}

		containerPort, err := workload.ParseTCPPort(
			cmp.Or(port, os.Getenv("database_port"), proxyPort),
		)

		if err != nil {
			return launch.fail("ERROR: Database proxy ports must be between 1 and 65535.")
		}

		launch.publish = "127.0.0.1:" + hostPort + ":" + containerPort
		setenv("taito_db_proxy_host_port", hostPort)
		launch.printf("Exposing database proxy port: %s\n", hostPort)
	case "forward":
		local, problem := forwardLocalPort(launch.commandArgs())

		if problem != "" {
			return launch.fail("ERROR: %s", problem)
		}

		launch.publish = "127.0.0.1:" + local + ":" + local
		launch.printf("Forwarding localhost:%s\n", local)
	}

	return nil
}

// forwardLocalPort validates forward:TARGET[:ENV] [INDEX] LOCAL_PORT
// [REMOTE_PORT] and returns the local port, or a problem to show.
func forwardLocalPort(args []string) (port, problem string) {
	_, local, _, err := workload.ParseForward(args)

	if err != nil {
		message := err.Error()
		return "", strings.ToUpper(message[:1]) + message[1:] + "."
	}

	return local, ""
}
