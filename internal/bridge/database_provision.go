package bridge

import (
	"cmp"
	"path/filepath"

	"github.com/TaitoUnited/taito-go/internal/database"
)

// mysqlProvision manages the MySQL database of step as database_username,
// with the password in MYSQL_PWD.
func (step nativeStep) mysqlProvision() database.MySQLProvision {
	getenv := step.getenv
	name := getenv("database_name")

	return database.MySQLProvision{
		Connection: database.Connection{
			Name: name, Host: getenv("database_host"), Port: getenv("database_port"),
			Credentials: database.Credentials{
				User: cmp.Or(
					getenv("database_username"),
					getenv("database_master_username"),
					"root",
				),
				Password: getenv("MYSQL_PWD"),
			},
		},
		ProjectScripts: getenv("taito_target"),
		Manager: database.Credentials{
			User:     cmp.Or(getenv("database_mgr_username_internal"), name),
			Password: getenv("database_build_password"),
		},
		Application: database.Credentials{
			User:     cmp.Or(getenv("database_app_username_internal"), name+"a"),
			Password: getenv("database_app_password"),
		},
		Viewer: database.Credentials{
			User:     cmp.Or(getenv("database_viewer_username_internal"), name+"v"),
			Password: getenv("database_viewer_password"),
		},
	}
}

// postgresProvision manages the PostgreSQL database of step: as the manager
// for the database actions, otherwise as database_username.
func (step nativeStep) postgresProvision(action string) database.PostgresProvision {
	getenv := step.getenv
	name := getenv("database_name")
	owner := cmp.Or(getenv("database_master_username_internal"), "postgres")
	manager := cmp.Or(getenv("database_mgr_username_internal"), name)
	app := cmp.Or(getenv("database_app_username_internal"), name+"_app")
	credentials := database.Credentials{User: cmp.Or(getenv("database_username"), owner)}

	if action == "create" || action == "drop" || action == "recreate" {
		credentials.User = cmp.Or(getenv("database_build_username"), manager)
		credentials.Password = getenv("database_build_password")
	}

	connection := database.Connection{
		Host: getenv(
			"database_host",
		),
		Port:        getenv("database_port"),
		Name:        name,
		Credentials: credentials,
	}

	return database.PostgresProvision{
		Connection:          connection,
		MaintenanceDatabase: getenv("database_master_database"),
		ProjectScripts:      cmp.Or(getenv("taito_target"), "database"),
		PluginScripts:       filepath.Join(getenv("taito_plugin_path"), "resources"),
		Collation:           cmp.Or(getenv("database_collate"), "fi_FI.UTF-8"),
		Template:            cmp.Or(getenv("database_template"), "template0"),
		Master:              owner,
		Manager: database.Credentials{
			User:     manager,
			Password: getenv("database_build_password"),
		},
		Application: database.Credentials{User: app, Password: getenv("database_app_password")},
		Viewer: database.Credentials{
			User:     getenv("database_viewer_username_internal"),
			Password: getenv("database_viewer_password"),
		},
	}
}
