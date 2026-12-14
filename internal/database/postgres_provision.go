package database

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/workload"
)

type PostgresProvision struct {
	Connection
	MaintenanceDatabase string
	ProjectScripts      string
	PluginScripts       string
	Collation           string
	Template            string
	Master              string
	Manager             Credentials
	Application         Credentials
	Viewer              Credentials
	Runner              process.Runner
	Streams             process.IO
}

// sqlScripts resolves the same override and default file locations as the
// compatibility plugin. A missing optional file yields an empty path.
func sqlScripts(projectPath, pluginPath, name string) (string, error) {
	for _, directory := range []string{projectPath, pluginPath} {
		if directory == "" {
			continue
		}

		path := filepath.Join(directory, name)
		info, err := os.Stat(path)

		if errors.Is(err, os.ErrNotExist) {
			continue
		}

		if err != nil {
			return "", fmt.Errorf("inspect database script %s: %w", path, err)
		}

		if info.Mode().IsRegular() {
			return path, nil
		}
	}

	return "", nil
}

var legacyIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

// postgresMaintenance returns the maintenance database that the statements
// on database run in: configured, or postgres by default.
func postgresMaintenance(configured, database string) (string, error) {
	maintenance := configured

	if maintenance == "" {
		maintenance = "postgres"
	}

	if !legacyIdentifier.MatchString(maintenance) || maintenance == database {
		return "", fmt.Errorf(
			"choose a valid PostgreSQL maintenance database other than %q",
			database,
		)
	}

	return maintenance, nil
}

// Run runs the scripts of action, skipping create when the database
// exists.
func (request PostgresProvision) Run(ctx context.Context, action string) error {
	if request.Host == "" || request.User == "" {
		return errors.New("configure the PostgreSQL host and user for database management")
	}

	if _, err := workload.ParseTCPPort(request.Port); err != nil {
		return err
	}

	if !legacyIdentifier.MatchString(request.Name) || len(request.Name) > 63 {
		return fmt.Errorf(
			"invalid PostgreSQL database name %q for compatibility scripts",
			request.Name,
		)
	}

	maintenance, err := postgresMaintenance(request.MaintenanceDatabase, request.Name)

	if err != nil {
		return err
	}

	admin := request.Connection
	admin.Name = maintenance
	commands, err := request.commands(admin, action)

	if err != nil {
		return err
	}

	if ctx.Err() != nil {
		return context.Cause(ctx)
	}

	runner, streams := process.Use(request.Runner), request.Streams

	if action == "create" {
		query := "SELECT 1 FROM pg_database WHERE datname = '" + request.Name + "'"
		found, err := runner.Output(
			ctx,
			postgresScript(admin).With("-A", "-t", "-c", query),
			streams.Stderr,
		)

		if err != nil {
			return fmt.Errorf("check whether database %q exists: %w", request.Name, err)
		}

		if strings.TrimSpace(string(found)) == "1" {
			_, err := fmt.Fprintf(
				streams.Stdout,
				"SKIPPING: Database %s already exists\n",
				request.Name,
			)

			return err
		}
	}

	return process.RunAll(ctx, runner, commands, streams)
}

func (request PostgresProvision) commands(
	admin Connection,
	action string,
) ([]process.Command, error) {
	switch action {
	case "recreate":
		drop, err := request.commands(admin, "drop")

		if err != nil {
			return nil, err
		}

		create, err := request.commands(admin, "create")

		if err != nil {
			return nil, err
		}

		return append(drop, create...), nil
	case "drop":
		old := request.Name + "_old"

		if len(old) > 63 {
			return nil, errors.New("database name is too long to address the legacy _old database")
		}

		step, err := request.withScripts(postgresScript(admin).With(
			"-v", "database="+request.Name, "-v", "databaseold="+old,
		), "drop.sql")

		return []process.Command{step}, err
	case "create", "create-users", "drop-users":
		if err := request.validateRoles(); err != nil {
			return nil, err
		}

		if action == "create" {
			return request.createCommands(admin)
		}

		return request.roleCommands(admin, action)
	default:
		return nil, fmt.Errorf("unknown PostgreSQL management operation %q", action)
	}
}

func (request PostgresProvision) createCommands(admin Connection) ([]process.Command, error) {
	if !legacyIdentifier.MatchString(request.Template) ||
		!legacyIdentifier.MatchString(request.Collation) {
		return nil, errors.New("invalid PostgreSQL database template or collation")
	}

	create, err := request.withRoleScripts(request.roleVariables(postgresScript(admin)).With(
		"-v", "collate='"+request.Collation+"'", "-v", "collation="+request.Collation,
		"-v", "template="+request.Template,
	), "create")

	if err != nil {
		return nil, err
	}

	script, err := sqlScripts(request.ProjectScripts, request.PluginScripts, "db.sql")

	if err != nil {
		return nil, err
	}

	steps := []process.Command{create}
	target := postgresScript(request.Connection)

	if script != "" {
		steps = append(steps, target.With("-f", script))
	}

	grant, err := request.withRoleScripts(request.roleVariables(target), "grant-users")

	if err != nil {
		return nil, err
	}

	return append(steps, grant), nil
}

func (request PostgresProvision) roleCommands(
	admin Connection,
	action string,
) ([]process.Command, error) {
	step := request.roleVariables(postgresScript(admin))

	if action == "create-users" {
		var script strings.Builder

		for _, field := range []struct {
			name, password string
			required       bool
		}{
			{"passwordapp", request.Application.Password, true},
			{"passwordbuild", request.Manager.Password, true},
			{"passwordviewer", request.Viewer.Password, request.Viewer.User != ""},
		} {
			if field.required && len(field.password) < 20 {
				return nil, fmt.Errorf("%s is missing or shorter than 20 characters", field.name)
			}

			if strings.ContainsRune(field.password, 0) {
				return nil, fmt.Errorf("%s contains a NUL byte", field.name)
			}

			script.WriteString("\\set " + field.name + " " + psqlQuoted(field.password) + "\n")

			step = step.WithSecretValues([]byte(field.password))
		}

		step.Stdin = strings.NewReader(script.String())
		step = step.With("-f", "-")
	}

	step, err := request.withRoleScripts(step, action)

	return []process.Command{step}, err
}

func (request PostgresProvision) validateRoles() error {
	names := []string{request.Master, request.Manager.User, request.Application.User}

	if request.Viewer.User != "" {
		names = append(names, request.Viewer.User)
	}

	for _, name := range names {
		if !legacyIdentifier.MatchString(name) || len(name) > 63 {
			return fmt.Errorf("invalid PostgreSQL role %q for compatibility scripts", name)
		}
	}

	return nil
}

func (request PostgresProvision) roleVariables(command process.Command) process.Command {
	return command.With("-v", "database="+request.Name, "-v", "dbusermaster="+request.Master,
		"-v", "dbusermgr="+request.Manager.User, "-v", "dbuserapp="+request.Application.User,
		"-v", "dbuserviewer="+request.Viewer.User)
}

func (request PostgresProvision) withRoleScripts(
	command process.Command,
	base string,
) (process.Command, error) {
	if request.Viewer.User != "" {
		return request.withScripts(command, base+".sql", base+"-viewer.sql")
	}

	return request.withScripts(command, base+".sql")
}

func (request PostgresProvision) withScripts(
	command process.Command,
	names ...string,
) (process.Command, error) {
	for _, name := range names {
		script, err := sqlScripts(request.ProjectScripts, request.PluginScripts, name)

		if err != nil {
			return process.Command{}, err
		}

		if script == "" {
			return process.Command{}, fmt.Errorf("missing required database script %s", name)
		}

		command = command.With("-f", script)
	}

	return command, nil
}

var psqlEscaper = strings.NewReplacer("\\", "\\\\", "'", "\\'", "\n", "\\n", "\r", "\\r")

func psqlQuoted(value string) string { return "'" + psqlEscaper.Replace(value) + "'" }
