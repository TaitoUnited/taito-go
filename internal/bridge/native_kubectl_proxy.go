package bridge

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

// The database proxies forward a local port to a database through
// kubectl port-forward: to the pods of a container target, or to the proxy
// pods of a database instance in the db-proxy namespace.

// dbProxyDetails describes the database that a proxy forwards on port.
func (step nativeStep) dbProxyDetails(port string) []string {
	return []string{
		"- host: 127.0.0.1",
		"- port: " + cmp.Or(
			step.getenv("taito_db_proxy_host_port"),
			step.getenv("database_external_port"),
			step.getenv("db_database_external_port"),
			port,
		),
		"- database: " + step.getenv("database_name"),
	}
}

// dbProxyTarget is the container that serves the database, or "" when a
// proxy instance does.
func (step nativeStep) dbProxyTarget() string {
	if target := cmp.Or(
		step.getenv("taito_target"),
		"database",
	); step.isTargetOfType(
		target,
		"container",
	) {
		return target
	}

	return ""
}

// kubeDatabaseForward selects the pod that serves a database and returns
// the port-forward command from port to its realPort, 5432 by default.
func (step nativeStep) kubeDatabaseForward(
	target, instance, port, realPort string,
) (process.Command, error) {
	local, err := workload.ParseTCPPort(port)

	if err != nil {
		return process.Command{}, err
	}

	remote, err := workload.ParseTCPPort(cmp.Or(realPort, "5432"))

	if err != nil {
		return process.Command{}, err
	}

	project, err := step.kubeProject()

	if err != nil {
		return process.Command{}, err
	}

	project.target = target

	return project.databaseForward(
		step.ctx,
		instance,
		local+":"+remote,
		portForwardBindAddress(step.getenv),
	)
}

// projectDatabaseForward is the port-forward to the database of the
// command.
func (step nativeStep) projectDatabaseForward(port string) (process.Command, error) {
	if err := step.useProjectKubeContext(); err != nil {
		return process.Command{}, err
	}

	return step.kubeDatabaseForward(
		step.dbProxyTarget(),
		step.getenv("database_instance"),
		port,
		step.getenv("database_real_port"),
	)
}

// announceDBProxy prints the connection details of a database proxy in the
// foreground and returns its local port: the first argument unless it is
// an option, or database_port.
func (step nativeStep) announceDBProxy() string {
	port := step.getenv("database_port")

	if arg := step.first(); !strings.HasPrefix(arg, "-") {
		port = cmp.Or(arg, port)
	}

	step.println("Database connection details:")
	step.println(step.dbProxyDetails(port)...)
	step.println("")

	return port
}

// kubeDatabaseProxy forwards the database port in the foreground until it
// is interrupted. The first argument can set the local port.
func (step nativeStep) kubeDatabaseProxy() error {
	command, err := step.projectDatabaseForward(step.announceDBProxy())

	if err != nil {
		return err
	}

	return step.run(command)
}

// kubeProxyApplies starts a database proxy for commands that need one,
// unless a proxy already serves the command.
func kubeProxyApplies(step nativeStep) bool {
	return kubeProxyEnabled(step) && step.getenv("taito_command_requires_db_proxy") == "true" &&
		step.getenv(database.ProxyActive) != "true"
}

// startProjectProxy runs the rest of the command while a proxy forwards
// its database.
func (step nativeStep) startProjectProxy() error {
	step.title()
	step.println("Starting Kubernetes database proxy")
	command, err := step.projectDatabaseForward(step.getenv("database_port"))

	if err != nil {
		return err
	}

	return step.aroundProxies(kubeForwardReady, command)
}

// kubeForwardReady is the output of kubectl port-forward once it accepts
// connections.
const kubeForwardReady = "Forwarding from "

// aroundProxies runs the rest of the chain while the proxies run in the
// background, and stops them afterwards. Each proxy prints ready once it
// accepts connections.
func (step nativeStep) aroundProxies(ready string, proxies ...process.Command) error {
	run := func(context.Context) error {
		step.set(database.ProxyActive, "true")

		defer step.set(database.ProxyActive, "")

		return step.continueWith(step.args, nil)
	}

	for _, command := range slices.Backward(proxies) {
		inner := run
		run = func(ctx context.Context) error {
			// The runner of the step traces the proxy and, in container
			// mode, runs it in the tools container.
			proxy := database.Proxy{Command: command, Ready: ready, Runner: step.runner}

			if process.Verbose() || step.ci() {
				proxy.Log = step.stderr()
			}

			return proxy.Around(ctx, inner)
		}
	}

	return run(step.ctx)
}

// proxyCredentialsSaved reports whether CI/CD tests saved the credentials
// of the database proxy, see saveProxySecret.
func proxyCredentialsSaved(step nativeStep) bool {
	file := step.getenv("taito_proxy_credentials_local_file")
	return commandIs(step, "test") && step.ci() && file != "" && fileExists(file)
}

func (step nativeStep) deleteProxyCredentials() error {
	step.title()
	step.println("Deleting proxy credentials from disk")

	return os.Remove(step.getenv("taito_proxy_credentials_local_file"))
}

// zoneDatabaseForward is the port-forward to a database of a zone, or false
// with a warning when the database cannot be forwarded.
func (step nativeStep) zoneDatabaseForward(
	target, instance, port, realPort string,
) (process.Command, bool) {
	kind := "container"

	if !step.isTargetOfType(target, "container") {
		if instance == "" {
			step.println("Database details not known. Skipping database proxy.")
			return process.Command{}, false
		}

		kind, target = "pod", ""
	}

	command, err := step.kubeDatabaseForward(target, instance, port, realPort)

	if err != nil {
		log, done := step.verboseOutput()
		_, _ = fmt.Fprintln(log, err)

		done()
		step.println("WARNING: Database proxy was not started. Database " + kind + " not found.")

		return process.Command{}, false
	}

	return command, true
}

// databaseSetting returns setting NAME of a database, from db_TARGET_NAME
// or db_database_NAME when the database is configured, like
// taito::export_database_config.
func (step nativeStep) databaseSetting(target, name string) string {
	if step.getenv("db_"+target+"_name") == "" {
		return step.getenv("database_" + name)
	}

	return cmp.Or(step.getenv("db_"+target+"_"+name), step.getenv("db_database_"+name))
}

// portForwardBindAddress is the address that port forwards listen on: all
// interfaces inside the Taito container, so that the host can reach them.
func portForwardBindAddress(getenv func(string) string) string {
	if getenv("taito_docker") == "true" {
		return "0.0.0.0"
	}

	return "127.0.0.1"
}
