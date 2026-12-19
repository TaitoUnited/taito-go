package cli

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/process/processtest"
)

// databaseTLSConfig has a PostgreSQL database whose TLS files come from
// secrets: the CA and the certificate from files, and the key from a
// Kubernetes secret of another namespace.
const databaseTLSConfig = `version: 1
kubernetes:
  context: ctx
  namespace: ns
  targets:
    proxy: {selector: app=db-proxy}
secrets:
  db-ca: {file: {path: secrets/ca.pem}}
  db-cert: {file: {path: secrets/cert.pem}}
  db-key: {kubernetes: {name: common-db-ssl, key: key, namespace: db-proxy}}
databases:
  app:
    dialect: postgres
    host: 127.0.0.1
    port: 5433
    name: demo
    migrate: {deploy: db-migrate}
    postgresTLS:
      mode: verify-ca
      caSecret: db-ca
      certificateSecret: db-cert
      keySecret: db-key
tasks:
  db-migrate:
    command: [./migrate]
`

// databaseTLSProject writes databaseTLSConfig and its file secrets, and
// points the temporary directory of the test process at a directory of
// its own, which it returns, so that a test sees what Taito writes there.
func databaseTLSProject(t *testing.T) (project, temporary string) {
	t.Helper()
	t.Setenv("taito_mode", "")

	project = t.TempDir()
	temporary = t.TempDir()
	t.Setenv("TMPDIR", temporary)

	writeFile(t, filepath.Join(project, "taito.yaml"), databaseTLSConfig)
	writeFile(t, filepath.Join(project, "secrets", "ca.pem"), "CA")
	writeFile(t, filepath.Join(project, "secrets", "cert.pem"), "CERT")

	return project, temporary
}

// keySecret answers the read of the Kubernetes secret of the key, in its
// own namespace.
func keySecret(runner *processtest.Runner) {
	runner.On("kubectl", "--context", "ctx", "--namespace", "db-proxy", "get", "secret").
		Returns(`{"data": {"key": "` + base64.StdEncoding.EncodeToString([]byte("KEY")) + `"}}`)
}

// tlsFilesSeen records, when a command runs, the TLS files that its
// PostgreSQL variables name: their content and mode, and the mode of
// their directory.
func tlsFilesSeen(seen map[string]string) func(process.Command) string {
	return func(command process.Command) string {
		for _, name := range []string{"PGSSLROOTCERT", "PGSSLCERT", "PGSSLKEY"} {
			path, _ := environmentOf(command, name)
			seen[name] = path

			if data, err := os.ReadFile(path); err == nil {
				seen[name+" content"] = string(data)
			}

			if info, err := os.Stat(path); err == nil {
				seen[name+" mode"] = info.Mode().Perm().String()
			}
		}

		if info, err := os.Stat(filepath.Dir(seen["PGSSLKEY"])); err == nil {
			seen["directory mode"] = info.Mode().Perm().String()
		}

		seen["PGSSLMODE"], _ = environmentOf(command, "PGSSLMODE")

		return ""
	}
}

// checkTLSFiles checks what tlsFilesSeen recorded, and that the files are
// gone once the command has ended.
func checkTLSFiles(t *testing.T, seen map[string]string, temporary string) {
	t.Helper()

	want := map[string]string{
		"PGSSLMODE":             "verify-ca",
		"PGSSLROOTCERT content": "CA",
		"PGSSLCERT content":     "CERT",
		"PGSSLKEY content":      "KEY",
		"PGSSLROOTCERT mode":    "-rw-------",
		"PGSSLCERT mode":        "-rw-------",
		"PGSSLKEY mode":         "-rw-------",
		"directory mode":        "-rwx------",
	}

	for key, value := range want {
		if seen[key] != value {
			t.Errorf("%s = %q, want %q (seen %q)", key, seen[key], value, seen)
		}
	}

	resolved, _ := filepath.EvalSymlinks(temporary)

	if !strings.HasPrefix(seen["PGSSLKEY"], resolved+string(filepath.Separator)) ||
		filepath.Base(seen["PGSSLKEY"]) != "local-app-key.pem" {
		t.Errorf(
			"key file %q, want local-app-key.pem in a directory in %s",
			seen["PGSSLKEY"],
			resolved,
		)
	}

	if entries, _ := os.ReadDir(temporary); len(entries) != 0 {
		t.Errorf("left behind in the temporary directory: %v", entries)
	}
}

func TestDatabaseTLSFilesFromSecrets(t *testing.T) {
	for name, args := range map[string][]string{
		"connect": {"database", "connect", "--env", "local", "app"},
		// Another user gets the files too, without the password.
		"user":    {"database", "connect", "--env", "local", "--user", "reader", "app"},
		"import":  {"database", "import", "--env", "local", "--yes", "app", "data.sql"},
		"migrate": {"database", "migrate", "deploy", "--env", "local", "app"},
	} {
		t.Run(name, func(t *testing.T) {
			directory, temporary := databaseTLSProject(t)
			writeFile(t, filepath.Join(directory, "data.sql"), "select 1;\n")
			t.Chdir(directory)

			seen := map[string]string{}
			program := "psql"

			if name == "migrate" {
				program = "./migrate"
			}

			out := runIn(t, directory, "", func(runner *processtest.Runner) {
				keySecret(runner)
				runner.On(program).Respond = tlsFilesSeen(seen)
			}, args...)

			if out.err != nil {
				t.Fatal(out.err, out.stderr)
			}

			checkTLSFiles(t, seen, temporary)

			if strings.Contains(out.stdout+out.stderr, "KEY") {
				t.Errorf("the key is printed:\n%s%s", out.stdout, out.stderr)
			}
		})
	}
}

// A command that fails or that Ctrl-C ends removes the files too.
func TestDatabaseTLSFilesRemovedOnFailure(t *testing.T) {
	for name, fail := range map[string]func(*processtest.Response){
		"failure":   func(response *processtest.Response) { response.Fails(2, "connection refused") },
		"interrupt": func(response *processtest.Response) { response.Interrupts() },
	} {
		t.Run(name, func(t *testing.T) {
			directory, temporary := databaseTLSProject(t)
			seen := map[string]string{}

			out := runIn(t, directory, "", func(runner *processtest.Runner) {
				keySecret(runner)
				response := runner.On("psql")
				fail(response)
				response.Respond = tlsFilesSeen(seen)
			}, "database", "connect", "--env", "local", "app")

			if out.err == nil {
				t.Fatal("psql failed, the command did not")
			}

			checkTLSFiles(t, seen, temporary)
		})
	}
}

// A plan reads no secret and writes no file: it names the files in a
// placeholder directory.
func TestDatabaseTLSPlanReadsNoSecret(t *testing.T) {
	directory, temporary := databaseTLSProject(t)

	out := runIn(t, directory, "", nil, "database", "connect", "--env", "local", "--plan", "app")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	if len(out.runner.Calls) != 0 {
		t.Errorf("a plan ran %q", out.runner.Lines())
	}

	// The plan hides the value of PGSSLKEY, as that of every variable
	// whose name says KEY.
	for _, file := range []string{"local-app-ca.pem", "local-app-certificate.pem"} {
		if want := filepath.Join(
			secretFilesPlaceholder,
			file,
		); !strings.Contains(
			out.stdout,
			want,
		) {
			t.Errorf("plan does not name %s:\n%s", want, out.stdout)
		}
	}

	if entries, _ := os.ReadDir(temporary); len(entries) != 0 {
		t.Errorf("a plan wrote %v", entries)
	}
}

// A plan of a migrate task names the placeholder too.
func TestDatabaseTLSPlanOfMigrateTask(t *testing.T) {
	directory, _ := databaseTLSProject(t)

	out := runIn(t, directory, "", nil,
		"database", "migrate", "deploy", "--env", "local", "--plan", "app")

	if out.err != nil {
		t.Fatal(out.err, out.stderr)
	}

	if want := "PGSSLCERT=" + filepath.Join(
		secretFilesPlaceholder,
		"local-app-certificate.pem",
	); !strings.Contains(
		out.stdout,
		want,
	) {
		t.Errorf("plan does not show %s:\n%s", want, out.stdout)
	}

	if len(out.runner.Calls) != 0 {
		t.Errorf("a plan ran %q", out.runner.Lines())
	}
}

// The key in a Kubernetes secret of another namespace is only read:
// writing or deleting it fails before any kubectl runs.
func TestKubernetesSecretOfAnotherNamespaceIsReadOnly(t *testing.T) {
	directory, _ := databaseTLSProject(t)

	for _, args := range [][]string{
		{"secret", "write", "--env", "local", "db-key"},
		{"secret", "remove", "--env", "local", "--yes", "db-key"},
		{"secret", "generate", "--env", "local", "db-key"},
	} {
		out := runIn(t, directory, "value\n", nil, args...)

		if out.err == nil ||
			!strings.Contains(
				out.err.Error(),
				`Kubernetes namespace "db-proxy", which Taito only reads`,
			) {
			t.Errorf("%v: %v", args, out.err)
		}

		if len(out.runner.Calls) != 0 {
			t.Errorf("%v ran %q", args, out.runner.Lines())
		}
	}
}
