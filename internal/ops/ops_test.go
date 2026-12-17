package ops

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/database"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
	"github.com/TaitoUnited/taito-go/internal/project"
)

func fixture() project.Effective {
	return project.Effective{
		Path:      "/p/taito.yaml",
		Directory: "/p",
		Kubernetes: &project.Kubernetes{
			Context:   "ctx",
			Namespace: "ns",
			Targets: map[string]project.KubernetesTarget{
				"db": {Selector: "app=db"},
			},
		},
		Deployments: project.Deployments{
			Terraform: map[string]project.TerraformModule{
				"infra": {Directory: "tf", ImageTagVariable: "image_tag"},
			},
			Helm: map[string]project.HelmRelease{
				"app": {Name: "demo", Chart: "chart", Install: true, Values: []string{"v.yaml"}},
			},
			Workflows: map[string][]project.DeploymentStep{
				"all": {{Terraform: "infra"}, {Helm: "app"}},
			},
		},
		Secrets: map[string]project.Secret{
			"token": {Kubernetes: &project.KubernetesSecret{Name: "s", Key: "k"}},
		},
		Databases: map[string]project.Database{
			"main": {
				Dialect:     "postgres",
				Host:        "h",
				Name:        "n",
				User:        "u",
				PasswordEnv: "DB_PASSWORD",
				Proxy: &project.DatabaseProxy{
					Kubernetes: &project.KubernetesProxy{Target: "db", Port: 5432},
				},
			},
		},
	}
}

func text(commands []process.Command) string {
	var lines []string

	for _, command := range commands {
		lines = append(lines, command.String())
	}

	return strings.Join(lines, "\n")
}

func TestWorkflowDryRun(t *testing.T) {
	plan, err := Workflow(fixture(), "all", true, "v1")

	if err != nil {
		t.Fatal(err)
	}

	want := `cd /p/tf && TF_DATA_DIR=.terraform/taito-go/default terraform init -reconfigure
cd /p/tf && TF_DATA_DIR=.terraform/taito-go/default terraform plan -var=image_tag=v1
cd /p && helm --kube-context ctx --namespace ns upgrade --dry-run=client --hide-secret --install --values /p/v.yaml demo /p/chart`

	if len(plan.Steps) != 2 {
		t.Fatalf("plan contains %d steps", len(plan.Steps))
	}

	if got := text(slices.Concat(plan.Steps[0].Commands, plan.Steps[1].Commands)); got != want {
		t.Fatalf("commands:\n%s", got)
	}
}

func TestWorkflowRejectsUnboundImageTag(t *testing.T) {
	config := fixture()
	config.Deployments.Workflows["helm"] = []project.DeploymentStep{{Helm: "app"}}

	if _, err := Workflow(
		config, "helm", false, "v1",
	); err == nil || !strings.Contains(err.Error(), "imageTagValue") {
		t.Fatalf("err = %v", err)
	}

	if _, err := Workflow(config, "missing", false, ""); err == nil {
		t.Fatal("unknown workflow accepted")
	}
}

func TestHelmRollbackValidatesRevision(t *testing.T) {
	if _, err := HelmRollback(fixture(), "app", "0"); err == nil {
		t.Fatal("revision 0 accepted")
	}

	commands, err := HelmRollback(fixture(), "app", "3")

	if err != nil ||
		text(commands) != "cd /p && helm --kube-context ctx --namespace ns rollback demo 3" {
		t.Fatalf("%s, %v", text(commands), err)
	}
}

func TestDatabaseConnectionReadsPasswordVariable(t *testing.T) {
	providers := Providers{
		LookupEnv: func(name string) (string, bool) { return "secret", name == "DB_PASSWORD" },
	}
	connection, err := providers.DatabaseConnection(context.Background(), fixture(), "main", true)

	if err != nil || connection.Password != "secret" || connection.Port != "5432" ||
		connection.Directory != "/p" {
		t.Fatalf("connection = %+v, %v", connection, err)
	}

	providers.LookupEnv = func(string) (string, bool) { return "", false }

	if _, err := providers.DatabaseConnection(
		context.Background(),
		fixture(),
		"main",
		true,
	); err == nil {
		t.Fatal("missing password variable accepted")
	}

	// A plan leaves the password out, but knows that one is configured.
	if connection, err := providers.DatabaseConnection(
		context.Background(),
		fixture(),
		"main",
		false,
	); err != nil ||
		connection.Password != "" ||
		!connection.PasswordConfigured {
		t.Fatalf("plan connection = %+v, %v", connection, err)
	}

	config := fixture()
	db := config.Databases["main"]
	db.PasswordEnv = ""
	config.Databases["main"] = db

	if connection, err := providers.DatabaseConnection(
		context.Background(),
		config,
		"main",
		true,
	); err != nil ||
		connection.PasswordConfigured {
		t.Fatalf("connection without a password = %+v, %v", connection, err)
	}
}

// A MySQL plan shows the client that runs: with a configured password it
// does not ask for one.
func TestMySQLConnectPlanMatchesTheRun(t *testing.T) {
	config := fixture()
	config.Databases["shop"] = project.Database{
		Dialect:     "mysql",
		Host:        "h",
		Name:        "shop",
		User:        "u",
		PasswordEnv: "DB_PASSWORD",
	}
	providers := Providers{
		LookupEnv: func(name string) (string, bool) { return "secret", name == "DB_PASSWORD" },
	}
	request := database.Request{Dialect: "mysql", Operation: "connect"}

	var lines []string

	for _, credentials := range []bool{false, true} {
		connection, err := providers.DatabaseConnection(
			context.Background(),
			config,
			"shop",
			credentials,
		)

		if err != nil {
			t.Fatal(err)
		}

		lines = append(lines, process.QuoteArgs(request.Command(connection).Arguments))
	}

	if lines[0] != lines[1] || slices.Contains(strings.Fields(lines[0]), "-p") {
		t.Fatalf("plan %q, run %q", lines[0], lines[1])
	}
}

// A secret target without a provider fails the same way everywhere.
func TestSecretsWithoutProvider(t *testing.T) {
	config := fixture()
	config.Secrets["none"] = project.Secret{}
	providers := Providers{Runner: &processtest.Runner{}}

	if _, _, err := providers.FindSecret(
		context.Background(),
		config,
		"none",
	); err == nil ||
		!strings.Contains(err.Error(), "has no provider") {
		t.Errorf("find: %v", err)
	}

	if err := providers.WriteSecret(
		context.Background(),
		config,
		"none",
		[]byte("v"),
		true,
	); err == nil ||
		!strings.Contains(err.Error(), "has no provider") {
		t.Errorf("write: %v", err)
	}

	if _, err := providers.SecretCommand(
		config,
		"none",
		false,
	); err == nil ||
		!strings.Contains(err.Error(), "has no provider") {
		t.Errorf("command: %v", err)
	}
}

// TestDatabaseConnectionUser connects as user, and without one like the
// legacy plugins as the default user, then the manager, then the database.
func TestDatabaseConnectionUser(t *testing.T) {
	for _, test := range []struct {
		roles project.DatabaseRoles
		user  string
		want  string
	}{
		{project.DatabaseRoles{Default: project.DatabaseRole{User: "default"}}, "u", "u"},
		{project.DatabaseRoles{Default: project.DatabaseRole{User: "default"}, Manager: project.DatabaseRole{User: "mgr"}}, "", "default"},
		{project.DatabaseRoles{Manager: project.DatabaseRole{User: "mgr"}}, "", "mgr"},
		{project.DatabaseRoles{}, "", "n"},
	} {
		config := fixture()
		db := config.Databases["main"]
		db.User, db.Roles = test.user, test.roles
		config.Databases["main"] = db

		if connection, err := (Providers{}).DatabaseConnection(
			context.Background(),
			config,
			"main",
			false,
		); err != nil ||
			connection.User != test.want {
			t.Errorf("%+v: connection = %+v, %v", test, connection, err)
		}
	}
}

// TestDatabaseLifecycleUser runs create, drop, recreate and kill on
// PostgreSQL as the manager, like Taito CLI (Bash), even when the manager has
// no password setting, outside local; an explicit user comes first. The password settings
// of the database belong to its user, so the manager gets none and psql
// asks for it. MySQL keeps the user of the other commands.
func TestDatabaseLifecycleUser(t *testing.T) {
	providers := Providers{
		LookupEnv: func(name string) (string, bool) { return "secret", name == "DB_PASSWORD" },
	}

	for _, test := range []struct {
		dialect, user string
		roles         project.DatabaseRoles
		want          string
		password      string
	}{
		{"postgres", "", project.DatabaseRoles{Default: project.DatabaseRole{User: "app"}, Manager: project.DatabaseRole{User: "mgr"}}, "mgr", ""},
		{"postgres", "u", project.DatabaseRoles{Default: project.DatabaseRole{User: "app"}, Manager: project.DatabaseRole{User: "mgr"}}, "u", "secret"},
		{"postgres", "", project.DatabaseRoles{Manager: project.DatabaseRole{User: "mgr"}}, "mgr", "secret"},
		{"postgres", "", project.DatabaseRoles{Default: project.DatabaseRole{User: "app"}}, "app", "secret"},
		{"mysql", "", project.DatabaseRoles{Default: project.DatabaseRole{User: "app"}, Manager: project.DatabaseRole{User: "mgr"}}, "app", "secret"},
	} {
		for _, operation := range []string{"create", "drop", "recreate", "kill"} {
			if operation == "kill" && test.dialect == "mysql" {
				continue
			}

			config := fixture()
			db := config.Databases["main"]
			db.Dialect, db.User, db.Roles, db.Proxy = test.dialect, test.user, test.roles, nil
			config.Databases["main"] = db

			steps, err := providers.DatabaseLifecycle(
				context.Background(),
				config,
				"main",
				operation,
				true,
			)

			if err != nil || len(steps) == 0 {
				t.Fatalf("%s %+v: %v", operation, test, err)
			}

			for _, step := range steps {
				line := process.QuoteArgs(step.Arguments)
				password := ""

				for _, variable := range step.Secrets {
					if value, ok := strings.CutPrefix(variable, "PGPASSWORD="); ok {
						password = value
					}

					if value, ok := strings.CutPrefix(variable, "MYSQL_PWD="); ok {
						password = value
					}
				}

				user := "-U " + test.want

				if test.dialect == "mysql" {
					user = "-u " + test.want
				}

				if !strings.Contains(line, user) || password != test.password {
					t.Errorf("%s %+v: %s, password %q", operation, test, line, password)
				}
			}
		}
	}
}

// TestDatabaseLifecycleUserInLocal runs create, drop, recreate and kill
// in local as the user of the other commands, with its password, when the
// manager has no password setting: a local database container has only the
// user it was created with. A managed manager still runs them.
func TestDatabaseLifecycleUserInLocal(t *testing.T) {
	providers := Providers{LookupEnv: func(name string) (string, bool) {
		return map[string]string{"DB_PASSWORD": "app-secret", "MGR_PASSWORD": "mgr-secret"}[name], strings.HasSuffix(
			name,
			"_PASSWORD",
		)
	}}

	for _, test := range []struct {
		manager        project.DatabaseRole
		user, password string
	}{
		{project.DatabaseRole{User: "mgr"}, "app", "app-secret"},
		{project.DatabaseRole{User: "mgr", PasswordEnv: "MGR_PASSWORD"}, "mgr", "mgr-secret"},
	} {
		for _, operation := range []string{"create", "drop", "recreate", "kill"} {
			config := fixture()
			config.Environment = project.LocalEnvironment
			db := config.Databases["main"]
			db.User, db.Proxy = "", &project.DatabaseProxy{Local: &project.LocalProxy{Port: 7680}}
			db.Roles = project.DatabaseRoles{
				Default: project.DatabaseRole{User: "app"},
				Manager: test.manager,
			}
			config.Databases["main"] = db

			steps, err := providers.DatabaseLifecycle(
				context.Background(),
				config,
				"main",
				operation,
				true,
			)

			if err != nil || len(steps) == 0 {
				t.Fatalf("%s %+v: %v", operation, test.manager, err)
			}

			// The last step creates, drops or kills; with a managed
			// manager, create first creates the users as the user of the
			// database.
			step := steps[len(steps)-1]

			if line := process.QuoteArgs(
				step.Arguments,
			); !strings.Contains(
				line,
				"-U "+test.user+" ",
			) ||
				!slices.Contains(step.Secrets, "PGPASSWORD="+test.password) {
				t.Errorf("%s %+v: %s, secrets %d", operation, test.manager, line, len(step.Secrets))
			}
		}
	}
}

func TestSecretVariableRejectsNullBytes(t *testing.T) {
	runner := &processtest.Runner{}
	encoded := base64.StdEncoding.EncodeToString([]byte("a\x00b"))
	runner.On("kubectl").Returns(`{"data": {"k": "` + encoded + `"}}`)
	providers := Providers{Runner: runner}

	if _, err := providers.SecretVariable(
		context.Background(),
		fixture(),
		"token",
	); err == nil ||
		!strings.Contains(err.Error(), "null byte") {
		t.Fatalf("err = %v", err)
	}

	value, err := providers.ReadSecret(context.Background(), fixture(), "token")

	if err != nil || string(value) != "a\x00b" {
		t.Fatalf("ReadSecret = %q, %v", value, err)
	}
}

func TestDatabaseProxyForwardsKubernetesTarget(t *testing.T) {
	runner := &processtest.Runner{}
	runner.On("kubectl", "--context", "ctx", "--namespace", "ns", "get", "pods").
		Returns(`{"items": [{"metadata": {"name": "db-0"}, "spec": {"containers": [{"name": "postgres"}]}, "status": {"phase": "Running"}}]}`)
	command, ready, err := Providers{
		Runner: runner,
	}.DatabaseProxy(
		context.Background(),
		fixture(),
		"main",
		"15432",
	)

	if err != nil {
		t.Fatalf("%v (ran %s)", err, runner.Text())
	}

	if ready != "Forwarding from " || !slices.Contains(command.Arguments, "15432:5432") {
		t.Fatalf("proxy = %s, %q", command, ready)
	}
}

func TestWorkflowApprovesTerraform(t *testing.T) {
	config := fixture()

	for _, test := range []struct {
		name    string
		approve bool
		options []string
		want    string
	}{
		{"asks", false, nil, "terraform apply -var=image_tag=v1"},
		{"approved", true, nil, "terraform apply -auto-approve -var=image_tag=v1"},
		{
			"approved in the configuration",
			true,
			[]string{"-auto-approve"},
			"terraform apply -auto-approve -var=image_tag=v1",
		},
	} {
		module := config.Deployments.Terraform["app"]
		module.ApplyOptions = test.options
		config.Deployments.Terraform["app"] = module

		plan, err := WorkflowWith(
			config,
			"all",
			WorkflowOptions{ImageTag: "v1", Approve: test.approve},
		)

		if err != nil {
			t.Fatal(err)
		}

		if got := text(plan.Steps[0].Commands); !strings.HasSuffix(got, " "+test.want) {
			t.Errorf("%s: commands:\n%s\nwant the last to be %s", test.name, got, test.want)
		}
	}
}
