package bridge

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/database"
)

// The local database containers of the docker-compose plugin.

// recreateDatabases recreates the database containers of the target, or of
// all databases, in the local environment.
func (step nativeStep) recreateDatabases() error {
	if step.getenv("taito_env") != "local" {
		step.println("Skipping database create for remote environment")
		return nil
	}

	step.println("Recreating database(s) by cleaning database container(s)")

	for _, database := range targetDatabases(step.getenv) {
		service := composeService(step.getenv, database)

		if step.composeNative("clean", nil) {
			if err := step.runComposeAction(
				composeAction{Kind: "compose", Action: "clean", Service: service},
			); err != nil {
				return err
			}

			continue
		}

		file, err := step.composeFile(false)

		if err != nil {
			return err
		}

		if err := step.onHost(hostScript(recreateLines(file, service)...)); err != nil {
			return err
		}
	}

	return nil
}

// prepareDatabases recreates the local database containers on init
// --clean when the project has one database, and otherwise gives the
// databases time to start when init runs within another command.
func (step nativeStep) prepareDatabases() error {
	databases := strings.Fields(step.getenv("taito_databases"))
	log, done := step.verboseOutput()
	_, _ = fmt.Fprintf(log, "Number of databases: %d\n", len(databases))

	done()

	var hosts []string

	for _, database := range databases {
		if target := step.getenv("taito_target"); target == "" || database == target {
			if host := step.databaseSetting(
				database,
				"host",
			); host != "" &&
				!slices.Contains(hosts, host) {
				hosts = append(hosts, host)
			}
		}
	}

	if len(hosts) == 0 || step.getenv("taito_env") != "local" {
		return nil
	}

	switch {
	case step.hasArg("--clean") && len(databases) == 1:
		step.println("Cleaning database container(s)")
		file, err := step.composeFile(false)

		if err != nil {
			return err
		}

		for _, host := range hosts {
			// The host runs these while the command continues.
			script := hostScript(recreateLines(file, composeService(step.getenv, host))...)

			if err := step.bash(`taito::execute_on_host "$1"`, script); err != nil {
				return err
			}
		}

		return step.waitForDatabases(15*time.Second, 25*time.Second)
	case step.getenv("taito_command_root_context") != "init":
		// init runs within another command, such as start.
		return step.waitForDatabases(0, 15*time.Second)
	}

	step.println("Not cleaning database containers")

	return nil
}

func (step nativeStep) waitForDatabases(before, after time.Duration) error {
	if err := step.sleep(before); err != nil {
		return err
	}

	step.println("Waiting for databases to start...")

	if err := step.sleep(after); err != nil {
		return err
	}

	step.println("Done waiting")

	return nil
}

// printComposeDatabase prints the published port of the local database,
// which needs no proxy.
func (step nativeStep) printComposeDatabase() error {
	port := cmp.Or(step.getenv("taito_db_proxy_host_port"), step.getenv("database_external_port"),
		step.getenv("db_database_external_port"), step.getenv("database_port"))

	return database.PublishedEndpoint(port, step.getenv("database_name")).Write(step.streams.Stdout)
}
