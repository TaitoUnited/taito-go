//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// handEdits are the changes that the checklist of the migration leaves to
// a person, as the migration guide describes them: the users of the
// database become users that Taito creates, as the master user whose
// password is in a secret, and the Cloud Run section tells where the
// containers run.
var handEdits = [][2]string{
	{
		"    passwordSecret: db-mgr.password\n",
		"    masterPasswordSecret: pg-master\n",
	},
	{
		"        connectPasswordSecret: db-app.password\n",
		"        passwordSecret: db-app.password\n",
	},
	{
		"      manager:\n        user: e2e_bash_dev\n",
		"      manager:\n        passwordSecret: db-mgr.password\n        user: e2e_bash_dev\n",
	},
	{
		"\nimages:\n",
		"  pg-master:\n    google:\n      name: taito-e2e-pg-master\n" +
			"      project: " + sandboxProject + "\n\nimages:\n",
	},
	{
		"\nenvironments:\n",
		"\ncloudRun:\n  project: " + sandboxProject + "\n  region: " + sandboxRegion +
			"\n  targets:\n    server: e2e-bash-${env.name}-server\n\nenvironments:\n",
	},
}

// TestMigratedProject migrates a project of Taito CLI (Bash), the fixture
// testdata/bash-gcp, and runs the result in the sandbox without the
// configuration of the Bash version: the proof that a migrated project
// works, from config migrate --write to environment destroy.
func TestMigratedProject(t *testing.T) {
	box := newSandbox(t)

	if _, err := box.run("npm", "--version"); err != nil {
		t.Skip("the migrated tasks run package.json scripts, which need npm")
	}

	fixture, err := filepath.Abs(filepath.Join("testdata", "bash-gcp"))

	if err != nil {
		t.Fatal(err)
	}

	box.directory = t.TempDir()

	if err := os.CopyFS(box.directory, os.DirFS(fixture)); err != nil {
		t.Fatal(err)
	}

	git := func(args ...string) {
		t.Helper()
		box.tool("git", append([]string{
			"-c", "user.name=taito-e2e", "-c", "user.email=taito-e2e@example.com",
			"-c", "commit.gpgsign=false",
		}, args...)...)
	}

	// config migrate --write wants a repository without changes.
	git("init", "--quiet")
	git("add", "--all")
	git("commit", "--quiet", "--message", "A project of the Bash version")

	const (
		env      = "dev"
		prefix   = "e2e-bash-dev"
		database = "e2e_bash_dev"
		tag      = "migrated"
	)

	target := filepath.Join(box.directory, "taito.yaml")

	t.Run("the migration writes taito.yaml and the check finds no difference", func(t *testing.T) {
		out := box.taito("config", "migrate", "--no-user-config", "--write")

		if !strings.Contains(out, "Compare with the Bash version") {
			t.Errorf("the migration did not print its next steps:\n%s", tail(out, 20))
		}

		if out := box.taito("config", "migrate", "--no-user-config", "--check"); !strings.Contains(
			out, "No differences.",
		) {
			t.Errorf("the check found differences:\n%s", tail(out, 40))
		}

		checklist, err := os.ReadFile(
			filepath.Join(box.directory, ".taito", "tmp", "migration-checklist.md"),
		)

		if err != nil {
			t.Fatal(err)
		}

		for _, want := range []string{
			"Decide who creates the users of the database database in a new environment",
			"Add the section of the platform that runs the containers",
			"Delete the configuration of the Bash version",
		} {
			if !strings.Contains(string(checklist), want) {
				t.Errorf("the checklist lacks %q", want)
			}
		}
	})

	t.Run("the checklist is done by hand and the Bash configuration deleted", func(t *testing.T) {
		data, err := os.ReadFile(target)

		if err != nil {
			t.Fatal(err)
		}

		config := string(data)

		for _, edit := range handEdits {
			if strings.Count(config, edit[0]) != 1 {
				t.Fatalf("taito.yaml does not have %q once:\n%s", edit[0], config)
			}

			config = strings.Replace(config, edit[0], edit[1], 1)
		}

		if err := os.WriteFile(target, []byte(config), 0o600); err != nil {
			t.Fatal(err)
		}

		// A rendered file that reads the image tag, which a destroy has
		// none of.
		rendered := filepath.Join(box.directory, "scripts", "terraform.yaml")
		values, err := os.ReadFile(rendered)

		if err != nil {
			t.Fatal(err)
		}

		values = []byte(strings.Replace(
			string(values), "settings:\n", "settings:\n  release: ${TAITO_IMAGE_TAG}\n", 1,
		))

		if err := os.WriteFile(rendered, values, 0o600); err != nil {
			t.Fatal(err)
		}

		git("rm", "-r", "--quiet", "scripts/taito",
			"scripts/terraform/gcp-deploy/templates/backend.tfvars", "taito-config.sh")

		if out := box.taito("config", "validate"); !strings.Contains(out, "Valid configuration") {
			t.Errorf("the configuration is not valid:\n%s", out)
		}
	})

	if t.Failed() {
		t.FailNow()
	}

	// Whatever happens, nothing of the environment is left behind.
	t.Cleanup(func() {
		out, err := box.run(box.binary, "env", "destroy:"+env, "--yes",
			"--databases", "--database-users", "--secrets")

		if err != nil {
			t.Errorf("destroy %s: %v\n%s", env, err, tail(out, 60))
		} else if err := box.removeState("e2e-bash/" + env + "/"); err != nil {
			t.Errorf("the state of %s is left behind: %v", env, err)
		}

		if err := box.removeImage("e2e-bash-server", tag); err != nil {
			t.Errorf("the image is left behind: %v", err)
		}

		for what, list := range map[string][]string{
			"Cloud Run services": {"run", "services", "list", "--region", sandboxRegion, "--format=value(name)"},
			"secrets":            {"secrets", "list", "--format=value(name)"},
			"service accounts":   {"iam", "service-accounts", "list", "--format=value(email)"},
			"databases":          {"sql", "databases", "list", "--instance", "taito-e2e-pg", "--format=value(name)"},
			"database users":     {"sql", "users", "list", "--instance", "taito-e2e-pg", "--format=value(name)"},
		} {
			left, _ := box.run("gcloud", list...)

			for _, line := range strings.Split(left, "\n") {
				if strings.Contains(line, prefix) || strings.Contains(line, database) {
					t.Errorf("destroy left %s behind: %s", what, line)
				}
			}
		}
	})

	t.Run("apply creates the secrets, the database and its users", func(t *testing.T) {
		out := box.taito("env", "apply:"+env, "--yes")

		for _, want := range []string{
			`Stored a new value of secret "db-app.password"`,
			`Created database "` + database + `"`,
		} {
			if !strings.Contains(out, want) {
				t.Errorf("apply did not print %q:\n%s", want, tail(out, 40))
			}
		}

		// The names are those of the gcp-secrets plugin of the Bash version.
		if secrets := box.tool(
			"gcloud",
			"secrets",
			"list",
			"--format=value(name)",
		); !strings.Contains(
			secrets,
			prefix+"_"+prefix+"-db-app_password",
		) {
			t.Errorf("the secret does not have the name of the Bash version:\n%s", secrets)
		}

		if out := box.taito("env", "apply:"+env, "--yes"); strings.Contains(
			out, "Stored a new value",
		) || strings.Contains(out, "Created database") {
			t.Errorf("the second apply created something again:\n%s", tail(out, 40))
		}
	})

	t.Run("the image is built and pushed", func(_ *testing.T) {
		box.taito("image", "bake", "--image-tag", tag, "server")
	})

	t.Run("db deploy runs the package.json script through the proxy", func(t *testing.T) {
		if out := box.taito("db", "deploy:"+env); !strings.Contains(out, "INSERT 0 1") {
			t.Errorf("the migration did not insert its row:\n%s", tail(out, 20))
		}
	})

	t.Run("deploy applies the Terraform module with its rendered values", func(t *testing.T) {
		out := box.taito("deploy:"+env, tag, "--yes")

		match := regexp.MustCompile(`url = "(https://[^"]+)"`).FindStringSubmatch(out)

		if match == nil {
			t.Fatalf("deploy printed no url:\n%s", tail(out, 20))
		}

		got := fetch(
			t,
			match[1],
			func(s status) bool { return s.Environment == env && s.Database != "" },
		)

		if got.Greeting != "hello from "+env || !got.Secret ||
			got.Database != "stored in the database" {
			t.Errorf("the server answered %+v", got)
		}

		if _, err := os.Stat(
			filepath.Join(box.directory, "scripts", "terraform-merged.json.tmp"),
		); err == nil {
			t.Errorf("deploy left the rendered values file")
		}
	})

	t.Run("status reaches the service", func(t *testing.T) {
		if out := box.taito("status:" + env); !regexp.MustCompile(
			prefix + `-server\s+True`,
		).MatchString(out) {
			t.Errorf("status does not show the service as ready:\n%s", out)
		}
	})

	t.Run("down removes the service and keeps the database and secrets", func(t *testing.T) {
		// The rendered values read the image tag, which a destroy without
		// --image-tag gets as a placeholder.
		if out := box.taito("down:"+env, "--plan"); !strings.Contains(
			out, "TAITO_IMAGE_TAG=none",
		) {
			t.Errorf("the plan does not show the placeholder:\n%s", tail(out, 20))
		}

		box.taito("down:"+env, "--yes")

		if services := box.tool("gcloud", "run", "services", "list", "--region", sandboxRegion,
			"--format=value(name)"); strings.Contains(services, prefix) {
			t.Errorf("down left the service: %s", services)
		}

		if databases := box.tool("gcloud", "sql", "databases", "list", "--instance",
			"taito-e2e-pg", "--format=value(name)"); !strings.Contains(databases, database) {
			t.Errorf("down removed the database")
		}
	})
}
