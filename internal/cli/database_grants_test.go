package cli

import (
	"strings"
	"testing"
)

// The users of the roles exist already: Taito creates none of them.
const existingUsersConfig = `version: 1
databases:
  app:
    dialect: postgres
    host: db
    name: demo
    passwordEnv: TAITO_TEST_MANAGER_PASSWORD
    roles:
      manager: {user: demo}
      app: {user: demo_app, connectPasswordEnv: TAITO_TEST_APP_PASSWORD}
      viewer: {user: demo_viewer}
environments:
  dev: {}
`

func TestDatabaseGrantsForUsersThatExist(t *testing.T) {
	// Only the password of the manager is there.
	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "manager-password")

	for _, operation := range []string{"create", "recreate", "users"} {
		out := invoke(t, existingUsersConfig, "database", operation, "--env", "dev", "--yes", "app")

		if out.err != nil || len(out.runner.Calls) != 1 {
			t.Fatalf("%s: %v: %s", operation, out.err, out.runner.Text())
		}

		line := out.runner.Lines()[0]

		for _, want := range []string{
			"-U demo ",
			`GRANT CONNECT, TEMPORARY ON DATABASE "demo" TO "demo_app"`,
			`GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO "demo_app"`,
			`GRANT SELECT ON TABLES TO "demo_viewer"`,
			"is not on the server: skipped its privileges",
		} {
			if !strings.Contains(line, want) {
				t.Errorf("%s lacks %s: %s", operation, want, line)
			}
		}

		for _, unwanted := range []string{"REVOKE", "ALTER ROLE", "statement_timeout"} {
			if strings.Contains(line, unwanted) {
				t.Errorf("%s has %s: %s", operation, unwanted, line)
			}
		}

		plan := invoke(
			t,
			existingUsersConfig,
			"database",
			operation,
			"--env",
			"dev",
			"--plan",
			"app",
		)

		if plan.err != nil || !strings.Contains(plan.stdout, `ON TABLES TO "demo_app"`) {
			t.Errorf("%s --plan: %v: %s", operation, plan.err, plan.stdout)
		}
	}

	out := invoke(
		t,
		existingUsersConfig,
		"database",
		"users",
		"--drop",
		"--env",
		"dev",
		"--yes",
		"app",
	)

	if out.err == nil || !strings.Contains(out.err.Error(), "has no users that Taito created") {
		t.Errorf("users --drop: %v", out.err)
	}
}

// TestDatabaseConnectPrivilegeOfUsersThatTaitoDoesNotManage: when only the
// manager is managed, everyone else loses the right to connect, and the
// users of the other roles keep it.
func TestDatabaseConnectPrivilegeOfUsersThatTaitoDoesNotManage(t *testing.T) {
	config := strings.Replace(existingUsersConfig, "manager: {user: demo}",
		"manager: {user: demo, passwordEnv: TAITO_TEST_MANAGER_PASSWORD}", 1)

	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "manager-password-of-twenty")

	for _, operation := range []string{"create", "recreate", "users"} {
		out := invoke(t, config, "database", operation, "--env", "dev", "--yes", "app")

		if out.err != nil {
			t.Fatalf("%s: %v", operation, out.err)
		}

		lines := out.runner.Lines()
		line := lines[len(lines)-1]
		revoke := strings.Index(line, `REVOKE CONNECT ON DATABASE "demo" FROM PUBLIC`)

		for _, user := range []string{"demo_app", "demo_viewer"} {
			grant := strings.Index(
				line,
				`GRANT CONNECT, TEMPORARY ON DATABASE "demo" TO "`+user+`"`,
			)

			if grant < 0 || revoke < grant {
				t.Errorf("%s: %s may not connect: %s", operation, user, line)
			}
		}
	}
}

// TestDatabaseCommandsReadOnlyTheirPasswords runs each command with only
// the passwords that it needs.
func TestDatabaseCommandsReadOnlyTheirPasswords(t *testing.T) {
	const config = `version: 1
databases:
  app: &app
    dialect: postgres
    host: db
    name: demo
    user: demo_app
    passwordEnv: TAITO_TEST_APP_PASSWORD
    masterUser: root
    masterPasswordEnv: TAITO_TEST_MASTER_PASSWORD
    roles:
      manager: {user: demo, passwordEnv: TAITO_TEST_MANAGER_PASSWORD}
      app: {user: demo_app, passwordEnv: TAITO_TEST_APP_PASSWORD}
      viewer: {user: demo_viewer, passwordEnv: TAITO_TEST_VIEWER_PASSWORD}
  shop:
    <<: *app
    dialect: mysql
environments:
  dev: {}
`

	const master, manager, app, viewer = "MASTER", "MANAGER", "APP", "VIEWER"

	all := []string{master, manager, app, viewer}

	for _, test := range []struct {
		args  []string
		needs []string
	}{
		{[]string{"drop", "app"}, []string{manager}},
		{[]string{"kill", "app"}, []string{manager}},
		{[]string{"recreate", "app"}, []string{manager}},
		{[]string{"users", "--drop", "app"}, []string{master}},
		{[]string{"create", "app"}, all},
		{[]string{"users", "app"}, all},
		{[]string{"drop", "shop"}, []string{master}},
		{[]string{"kill", "shop"}, []string{master}},
		{[]string{"recreate", "shop"}, []string{master}},
		{[]string{"users", "--drop", "shop"}, []string{master}},
		{[]string{"create", "shop"}, all},
		{[]string{"users", "shop"}, all},
	} {
		args := append(
			[]string{"database", test.args[0], "--env", "dev", "--yes"},
			test.args[1:]...)

		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			for _, name := range test.needs {
				t.Setenv("TAITO_TEST_"+name+"_PASSWORD", "password-of-twenty-characters")
			}

			if out := invoke(t, config, args...); out.err != nil {
				t.Errorf("with %v: %v", test.needs, out.err)
			}
		})

		for _, missing := range test.needs {
			t.Run(strings.Join(test.args, " ")+" without "+missing, func(t *testing.T) {
				for _, name := range test.needs {
					if name != missing {
						t.Setenv("TAITO_TEST_"+name+"_PASSWORD", "password-of-twenty-characters")
					}
				}

				out := invoke(t, config, args...)

				if out.err == nil || !strings.Contains(
					out.err.Error(),
					"requires environment variable TAITO_TEST_"+missing+"_PASSWORD",
				) {
					t.Errorf("without %s: %v", missing, out.err)
				}
			})
		}
	}
}
