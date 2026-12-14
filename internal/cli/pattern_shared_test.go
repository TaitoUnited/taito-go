package cli

import (
	"strings"
	"testing"
)

// patternSharedFixture has a pattern environment that extends dev: it
// keeps the shared secret and the database instance of dev, and has a
// secret and a database of its own, named after the environment.
var patternSharedFixture = strings.Replace(environmentFixture, "environments:\n", `secrets:
  shared: {google: {project: demo-dev, name: shared-token}}
  own: {google: {project: demo-dev, name: dev-own}}
environments:
  local:
    secrets:
      shared: {google: null, file: {path: secrets/local/shared}}
      own: {google: null, file: {path: secrets/local/own}}
  pr-*:
    extends: dev
    kubernetes:
      namespace: ${env.name}-demo
    secrets:
      own: {google: {project: demo-dev, name: "${env.name}-own"}}
`, 1)

func TestDestroySecretsOfAPatternEnvironmentKeepsWhatDevUses(t *testing.T) {
	out := invoke(
		t,
		patternSharedFixture,
		"environment",
		"destroy",
		"--env",
		"pr-123",
		"--secrets",
		"--plan",
	)

	if out.err != nil || !strings.Contains(out.stdout, "secrets delete pr-123-own") ||
		strings.Contains(out.stdout, "shared-token") ||
		!strings.Contains(
			out.stderr,
			`Kept secret "shared", which dev, pr-* has in the same store.`,
		) {
		t.Errorf("pr-123: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}

	// Destroying dev names the pattern environments that use its secret.
	out = invoke(
		t,
		patternSharedFixture,
		"environment",
		"destroy",
		"--env",
		"dev",
		"--secrets",
		"--plan",
	)

	if out.err != nil || !strings.Contains(out.stdout, "secrets delete dev-own") ||
		strings.Contains(out.stdout, "shared-token") ||
		!strings.Contains(out.stderr, `Kept secret "shared", which pr-* has in the same store.`) {
		t.Errorf("dev: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}
}

func TestGenerateAllReplaceKeepsTheSecretsThatAnotherEnvironmentShares(t *testing.T) {
	out := invoke(
		t,
		strings.ReplaceAll(
			patternSharedFixture,
			"name: shared-token}",
			"name: shared-token}, generate: {type: string}",
		),
		"secret",
		"generate",
		"--env",
		"pr-7",
		"--all",
		"--replace",
		"--plan",
	)

	if out.err != nil || strings.Contains(out.stdout, "shared") ||
		!strings.Contains(
			out.stderr,
			`Kept secret "shared", which dev, pr-* has in the same store; name it to replace its value there too.`,
		) {
		t.Errorf("--all --replace: %v\n%s\n%s", out.err, out.stdout, out.stderr)
	}
}

func TestLocalRefusesWhatOnlyAPatternEnvironmentShares(t *testing.T) {
	// Only pr-* shares the secret of the base that local inherits.
	config := `version: 1
secrets:
  token: {google: {project: demo, name: token}}
environments:
  local: {}
  pr-*: {}
`
	out := invoke(t, config, "secret", "read", "--env", "local", "--plan", "token")

	if out.err == nil ||
		!strings.Contains(
			out.err.Error(),
			"which local inherits from the base settings like pr-* does",
		) ||
		!strings.Contains(out.err.Error(), "pass --env with a name that pr-* matches to read it") {
		t.Errorf("local: %v", out.err)
	}

	// A pattern environment is not local: it reads the secret it shares.
	if out = invoke(
		t, config, "secret", "read", "--env", "pr-1", "--plan", "token",
	); out.err != nil {
		t.Errorf("pr-1: %v", out.err)
	}

	// A pattern that names its own secret shares nothing with local.
	config = strings.Replace(
		config,
		"pr-*: {}",
		"pr-*: {secrets: {token: {google: {project: demo, name: \"${env.name}-token\"}}}}",
		1,
	)

	if out = invoke(
		t, config, "secret", "read", "--env", "local", "--plan", "token",
	); out.err != nil {
		t.Errorf("local without a sharer: %v", out.err)
	}
}

func TestComposeNamesThePatternOfAnEnvironmentWithoutAHost(t *testing.T) {
	out := invoke(
		t,
		"version: 1\ncompose: {files: [compose.yaml]}\nenvironments:\n  pr-*: {}\n",
		"compose",
		"start",
		"--env",
		"pr-4",
		"--plan",
	)

	if out.err == nil ||
		!strings.Contains(
			out.err.Error(),
			"leave out --env pr-4, set environments.pr-*.compose.host",
		) {
		t.Errorf("compose: %v", out.err)
	}
}

func TestDatabaseUsersOfAPatternEnvironment(t *testing.T) {
	t.Setenv("TAITO_TEST_MASTER_PASSWORD", "master-password")
	t.Setenv("TAITO_TEST_MANAGER_PASSWORD", "short")
	t.Setenv("TAITO_TEST_APP_PASSWORD", "app-password-of-twenty-chars")

	config := usersConfig + `  pr-*:
    extends: dev
    databases:
      app:
        name: "demo_${env.name}"
        user: "${env.name}_app"
        roles:
          manager: {user: "${env.name}"}
          app: {user: "${env.name}_app"}
          viewer: null
`
	// The users and the database are named after the environment, and
	// quoted; the 20-character minimum applies as outside local.
	out := invoke(t, config, "database", "users", "--env", "pr-a.1", "--plan", "app")

	if out.err != nil ||
		!strings.Contains(out.stdout, `GRANT CONNECT, TEMPORARY ON DATABASE "demo_pr-a.1"`) {
		t.Errorf("plan: %v\n%s", out.err, out.stdout)
	}

	if out := invoke(
		t, config, "database", "users", "--env", "pr-a.1", "--yes", "app",
	); out.err == nil ||
		!strings.Contains(
			out.err.Error(),
			`the password of database user "pr-a.1" has 5 characters; give it at least 20`,
		) {
		t.Errorf("short password: %v", out.err)
	}
}
