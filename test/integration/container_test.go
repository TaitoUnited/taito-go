//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestContainerMode runs taito in container mode: the project has no tool
// on its PATH but docker, and taito runs the tools in the taito-tools image
// itself. It needs that image; build it with "make tools-image", or name
// another one in TAITO_TOOLS_IMAGE.
func TestContainerMode(t *testing.T) {
	t.Parallel()

	image := toolsImage()

	if exec.Command("docker", "image", "inspect", image).Run() != nil {
		t.Skipf("no %s image; build it with make tools-image", image)
	}

	// The database is also published at a port of this computer, as a
	// database of Docker Compose is.
	network, server := startBackend(
		t,
		postgresImage,
		[]string{
			"--env",
			"POSTGRES_PASSWORD=" + databasePassword,
			"--publish",
			"127.0.0.1::5432",
		},
		nil,
		"pg_isready",
		"--host",
		"127.0.0.1",
		"--username",
		"postgres",
	)

	p := newProject(t, `version: 1
tools:
  image: `+image+`
databases:
  app:
    dialect: postgres
    host: backend
    name: demo
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
    migrationsDirectory: migrations
  local:
    dialect: postgres
    host: 127.0.0.1
    port: `+publishedPort(t, server, "5432")+`
    name: demo
    user: postgres
    passwordEnv: DEMO_DATABASE_PASSWORD
deployments:
  terraform:
    infra:
      directory: infra
`)
	hostNetwork, reason := p.containerMode(image)

	// The tool containers join the network of the database.
	p.setenv("TAITO_TOOLS_NETWORK", network)
	p.setenv("DEMO_DATABASE_PASSWORD", databasePassword)

	t.Run("database commands", func(t *testing.T) {
		p.ok("", "database", "create", "--yes", "app")
		p.write(
			"seed.sql",
			"CREATE TABLE notes (id integer PRIMARY KEY, body text);\nINSERT INTO notes VALUES (1, 'first'), (2, 'second');\n",
		)
		p.ok("", "database", "import", "app", "seed.sql")

		// The query reaches psql in the container through stdin.
		got := p.ok("SELECT 'notes=' || count(*) FROM notes;", "database", "connect", "app")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes after import: %q", got)
		}

		// The dump is a file of the project, written by the user of taito.
		p.ok("", "database", "dump", "app", "dump.sql")

		if dump := p.read("dump.sql"); !strings.Contains(dump, "CREATE TABLE public.notes") {
			t.Fatalf("dump: %s", dump)
		}

		info, err := os.Stat(p.root + "/dump.sql")

		if err != nil || !ownedByUser(info) {
			t.Fatalf("dump.sql is not a file of the user: %v", err)
		}
	})

	t.Run("migrations", func(t *testing.T) {
		sqitchProject(p, "pg")
		// Sqitch writes the migration files into the project.
		p.ok("", "database", "migrate", "add", "app", "users", "-n", "Add users")
		p.write(
			"migrations/deploy/users.sql",
			"BEGIN;\nCREATE TABLE users (id integer PRIMARY KEY);\nCOMMIT;\n",
		)
		p.write("migrations/revert/users.sql", "BEGIN;\nDROP TABLE users;\nCOMMIT;\n")
		p.write("migrations/verify/users.sql", "SELECT id FROM users WHERE false;\n")
		p.ok("", "database", "migrate", "deploy", "app", "--verify")

		got := p.ok("SELECT 'users=' || count(*) FROM users;", "database", "connect", "app")

		if !strings.Contains(got, "users=0") {
			t.Fatalf("users after deploy: %q", got)
		}
	})

	t.Run("terraform with piped approval", func(t *testing.T) {
		p.write("infra/main.tf", "output \"greeting\" {\n  value = \"from the container\"\n}\n")

		// terraform init runs first and must leave the answer for apply.
		out := p.ok("yes\n", "terraform", "module", "apply", "--env", "local", "infra")

		if !strings.Contains(out, "from the container") {
			t.Fatalf("apply: %s", out)
		}
	})

	t.Run("a local port through the host network", func(t *testing.T) {
		if !hostNetwork {
			t.Skip(reason)
		}

		p.setenv("TAITO_TOOLS_NETWORK", "auto")

		got := p.ok("SELECT 'notes=' || count(*) FROM notes;", "database", "connect", "local")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes through the published port: %q", got)
		}
	})

	// Without the host network, the loopback address of the configuration
	// is that of the tool container, so taito names the host instead.
	t.Run("a local port without the host network", func(t *testing.T) {
		// On Linux the name of the host is the gateway of the Docker
		// network, where a port published at 127.0.0.1 does not listen;
		// see "Tools in a container or on the host" in REMAINING-WORK.md.
		if runtime.GOOS == "linux" {
			t.Skip("a bridge network on Linux does not reach ports published at 127.0.0.1")
		}

		p.setenv("TAITO_TOOLS_NETWORK", "bridge")

		got := p.ok("SELECT 'notes=' || count(*) FROM notes;", "database", "connect", "local")

		if !strings.Contains(got, "notes=2") {
			t.Fatalf("notes through the published port: %q", got)
		}
	})

	// Nobody chose a mode: the tools image is used because one is set, and
	// the user settings choose the tools of PATH, where only docker is.
	t.Run("the default mode and the user settings", func(t *testing.T) {
		p.setenv("TAITO_TOOLS", "")
		p.setenv("TAITO_TOOLS_NETWORK", network)

		got := p.ok("SELECT 'default=' || 6 * 7;", "database", "connect", "app")

		if !strings.Contains(got, "default=42") {
			t.Fatalf("query in the default mode: %q", got)
		}

		settings := filepath.Join(filepath.Dir(p.root), ".taito", "settings.yaml")

		if err := os.MkdirAll(filepath.Dir(settings), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(settings, []byte("tools:\n  mode: host\n"), 0o600); err != nil {
			t.Fatal(err)
		}

		out := p.taito("SELECT 1;", "database", "connect", "app")

		if out.code == 0 || !strings.Contains(out.stderr, "psql") {
			t.Fatalf("host mode from the user settings: exit status %d\n%s", out.code, out.stderr)
		}

		if err := os.Remove(settings); err != nil {
			t.Fatal(err)
		}

		p.setenv("TAITO_TOOLS", "container")
	})

	t.Run("a missing image is reported", func(t *testing.T) {
		p.setenv("TAITO_TOOLS_IMAGE", "taito-tools-missing:none")

		out := p.taito("", "database", "connect", "app")

		// Taito says that it pulls the image, and the pull fails before
		// any tool runs.
		if out.code != 1 ||
			!strings.Contains(
				out.stderr,
				"taito-go: Pulling the tools image taito-tools-missing:none",
			) ||
			!strings.Contains(
				out.stderr,
				`taito-go: tools image "taito-tools-missing:none" is not available: `,
			) {
			t.Fatalf("missing image: exit status %d\n%s", out.code, out.stderr)
		}

		// doctor never pulls it, and says what to do.
		out = p.taito("", "doctor")

		if !strings.Contains(
			out.stdout,
			`tools image "taito-tools-missing:none" is not on this computer`,
		) ||
			strings.Contains(out.stderr, "Pulling") {
			t.Fatalf(
				"doctor without the image: exit status %d\n%s\n%s",
				out.code,
				out.stdout,
				out.stderr,
			)
		}
	})
}
