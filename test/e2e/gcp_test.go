//go:build e2e

// Package e2e runs the taito binary against real cloud services: the
// example project examples/gcp-cloud-run in the Google Cloud sandbox
// project that CLAUDE.md names. Run it with "make test-e2e-gcp", after the
// shared infrastructure of the example exists; see its README.md.
//
// A run creates a pull request environment with a name of its own, deploys
// the server to it, and destroys it again with its database, users and
// secrets, also when a step fails.
package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	sandboxProject = "taito-teemu-sandbox"
	sandboxAccount = "taito-e2e@taito-teemu-sandbox.iam.gserviceaccount.com"
	sandboxRegion  = "europe-north1"
	// sandboxBucket holds the Terraform state, with object versions.
	sandboxBucket = "taito-teemu-sandbox-tfstate"
	// sandboxRegistry is the image repository of the shared module.
	sandboxRegistry = "europe-north1-docker.pkg.dev/taito-teemu-sandbox/taito-e2e"
)

// ansi matches the escape sequences that Terraform colours its output with.
var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// logTime is the time that a line of cloud-run logs starts with, logLine
// matches such a line, and emptyLogLine one without a message.
const logTime = "2006-01-02T15:04:05.000Z"

var (
	logLine      = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z`)
	emptyLogLine = regexp.MustCompile(`^\S+( [A-Z]+)?\s*$`)
)

type sandbox struct {
	t         *testing.T
	directory string
	binary    string
	env       []string
}

// newSandbox builds taito and checks that the gcloud directory of the
// sandbox is set up, and that it reaches the sandbox project as the test
// service account and nothing else.
func newSandbox(t *testing.T) *sandbox {
	t.Helper()

	home, err := os.UserHomeDir()

	if err != nil {
		t.Fatal(err)
	}

	gcloud := filepath.Join(home, ".config", "gcloud-taito-go")
	credentials := filepath.Join(gcloud, "application_default_credentials.json")

	if _, err := os.Stat(credentials); err != nil {
		t.Skipf("no sandbox credentials in %s; see examples/gcp-cloud-run/README.md", gcloud)
	}

	root, err := filepath.Abs(filepath.Join("..", ".."))

	if err != nil {
		t.Fatal(err)
	}

	binary := filepath.Join(t.TempDir(), "taito-go")
	build := exec.Command("go", "build", "-o", binary, "./cmd/taito")
	build.Dir = root

	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build taito: %v\n%s", err, out)
	}

	box := &sandbox{
		t:         t,
		directory: filepath.Join(root, "examples", "gcp-cloud-run"),
		binary:    binary,
		env: append(os.Environ(),
			"CLOUDSDK_CONFIG="+gcloud,
			"GOOGLE_APPLICATION_CREDENTIALS="+credentials,
			"TF_IN_AUTOMATION=1",
			// The suite may run in the shell of an AI agent, and is not one.
			"TAITO_AGENT=0",
			// libpq of Homebrew is not on PATH by default.
			"PATH=/opt/homebrew/opt/libpq/bin:"+os.Getenv("PATH"),
		),
	}

	if project := strings.TrimSpace(
		box.tool("gcloud", "config", "get-value", "project"),
	); project != sandboxProject {
		t.Fatalf(
			"the gcloud directory %s is set to project %q, not %s",
			gcloud,
			project,
			sandboxProject,
		)
	}

	account := strings.TrimSpace(
		box.tool("gcloud", "config", "get-value", "auth/impersonate_service_account"),
	)

	if account != sandboxAccount {
		t.Fatalf("the gcloud directory %s acts as %q, not as %s", gcloud, account, sandboxAccount)
	}

	return box
}

// run runs a program in the example project and returns its output and
// whether it succeeded.
func (box *sandbox) run(name string, args ...string) (string, error) {
	return box.runInput("", name, args...)
}

// runInput is run with input on stdin.
func (box *sandbox) runInput(input, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)

	defer cancel()

	var out bytes.Buffer

	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = box.directory, box.env

	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}

	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()

	return ansi.ReplaceAllString(out.String(), ""), err
}

// start starts taito with the arguments in the background, for a command
// that runs until Ctrl-C, such as a port forward. The function that it
// returns interrupts the command as Ctrl-C does, waits for it to end and
// returns its output.
func (box *sandbox) start(args ...string) func() string {
	box.t.Helper()

	var out syncBuffer

	cmd := exec.Command(box.binary, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = box.directory, box.env, &out, &out

	if err := cmd.Start(); err != nil {
		box.t.Fatalf("start %s: %v", strings.Join(args, " "), err)
	}

	done := make(chan struct{})

	go func() {
		_ = cmd.Wait()

		close(done)
	}()

	stopped := false
	stop := func() string {
		if !stopped {
			stopped = true
			_ = cmd.Process.Signal(os.Interrupt)

			select {
			case <-done:
			case <-time.After(30 * time.Second):
				box.t.Errorf("%s did not end on an interrupt", strings.Join(args, " "))

				_ = cmd.Process.Kill()

				<-done
			}
		}

		return ansi.ReplaceAllString(out.String(), "")
	}

	box.t.Cleanup(func() { stop() })

	return stop
}

// syncBuffer is a buffer that a running command writes while the test
// reads it.
type syncBuffer struct {
	mutex  sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(data []byte) (int, error) {
	b.mutex.Lock()
	defer b.mutex.Unlock()

	return b.buffer.Write(data)
}

func (b *syncBuffer) String() string {
	b.mutex.Lock()
	defer b.mutex.Unlock()

	return b.buffer.String()
}

// tool runs a program other than taito, and fails the test if it fails.
func (box *sandbox) tool(name string, args ...string) string {
	box.t.Helper()

	var stdout bytes.Buffer

	cmd := exec.Command(name, args...)
	cmd.Dir, cmd.Env, cmd.Stdout = box.directory, box.env, &stdout

	if err := cmd.Run(); err != nil {
		box.t.Fatalf("%s %s: %v", name, strings.Join(args, " "), err)
	}

	return stdout.String()
}

// taito runs taito and fails the test if it fails. It returns the output.
func (box *sandbox) taito(args ...string) string {
	box.t.Helper()

	return box.taitoInput("", args...)
}

// taitoInput is taito with input on stdin.
func (box *sandbox) taitoInput(input string, args ...string) string {
	box.t.Helper()

	out, err := box.runInput(input, box.binary, args...)

	if err != nil {
		box.t.Fatalf("taito-go %s: %v\n%s", strings.Join(args, " "), err, tail(out, 60))
	}

	return out
}

// removeState removes the Terraform state under prefix of the state
// bucket, with every old version of it, which a destroyed environment
// leaves behind: the state of nothing.
func (box *sandbox) removeState(prefix string) error {
	// stdout alone: gcloud warns about the impersonation on stderr.
	command := exec.Command("gcloud", "auth", "print-access-token")
	command.Dir, command.Env = box.directory, box.env
	token, err := command.Output()

	if err != nil {
		return fmt.Errorf("get an access token: %w", err)
	}

	request := func(method, url string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(context.Background(), method, url, nil)

		if err != nil {
			return nil, err
		}

		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(token)))

		return http.DefaultClient.Do(req)
	}

	objects := "https://storage.googleapis.com/storage/v1/b/" + sandboxBucket + "/o"
	response, err := request(
		http.MethodGet,
		objects+"?versions=true&prefix="+url.QueryEscape(prefix),
	)

	if err != nil {
		return err
	}

	var listed struct {
		Items []struct {
			Name       string `json:"name"`
			Generation string `json:"generation"`
		} `json:"items"`
	}

	err = json.NewDecoder(response.Body).Decode(&listed)
	_ = response.Body.Close()

	if err != nil {
		return fmt.Errorf("list the state under %s: %w", prefix, err)
	}

	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("list the state under %s: %s", prefix, response.Status)
	}

	for _, item := range listed.Items {
		response, err := request(http.MethodDelete,
			objects+"/"+url.PathEscape(item.Name)+"?generation="+item.Generation)

		if err != nil {
			return err
		}

		_ = response.Body.Close()

		if response.StatusCode != http.StatusNoContent &&
			response.StatusCode != http.StatusNotFound {
			return fmt.Errorf("delete %s: %d", item.Name, response.StatusCode)
		}
	}

	return nil
}

// removeImage removes the image with the tag of the sandbox registry, with
// its other tags, as a run pushes the image for itself alone.
func (box *sandbox) removeImage(image, tag string) error {
	out, err := box.run("gcloud", "artifacts", "docker", "images", "delete",
		sandboxRegistry+"/"+image+":"+tag, "--delete-tags", "--quiet")

	if err != nil && !strings.Contains(out, "NOT_FOUND") && !strings.Contains(out, "not found") {
		return fmt.Errorf("delete %s:%s: %w\n%s", image, tag, err, tail(out, 5))
	}

	return nil
}

func tail(text string, lines int) string {
	all := strings.Split(strings.TrimRight(text, "\n"), "\n")

	if len(all) > lines {
		all = all[len(all)-lines:]
	}

	return strings.Join(all, "\n")
}

// status is what the server of the example answers.
type status struct {
	Environment string `json:"environment"`
	Greeting    string `json:"greeting"`
	Secret      bool   `json:"secret"`
	Database    string `json:"database"`
	Error       string `json:"error"`
}

// fetch asks the server until it answers as want reports, since a new
// revision and its permissions take a moment to serve.
func fetch(t *testing.T, url string, want func(status) bool) status {
	t.Helper()

	var (
		last status
		note string
	)

	for deadline := time.Now().Add(3 * time.Minute); time.Now().Before(deadline); time.Sleep(5 * time.Second) {
		response, err := http.Get(url) //nolint:gosec // the URL of the test service

		if err != nil {
			note = err.Error()
			continue
		}

		body, _ := io.ReadAll(response.Body)
		_ = response.Body.Close()
		note = fmt.Sprintf("%d %s", response.StatusCode, body)

		if response.StatusCode == http.StatusOK && json.Unmarshal(body, &last) == nil &&
			want(last) {
			return last
		}
	}

	t.Fatalf("%s did not answer as expected; last: %s", url, note)

	return last
}

func TestPullRequestEnvironment(t *testing.T) {
	box := newSandbox(t)

	if out := box.tool(
		"gcloud",
		"sql",
		"instances",
		"list",
		"--format=value(name,state)",
	); !strings.Contains(
		out,
		"taito-e2e-pg\tRUNNABLE",
	) {
		t.Fatalf(
			"the shared database server is not running (%q); apply it with: taito-go deploy --env dev --yes shared",
			strings.TrimSpace(out),
		)
	}

	// A name of its own, so that runs do not meet, within what a service
	// account ID allows.
	env := fmt.Sprintf("pr-%d", time.Now().Unix()%100000)
	tag := "e2e-" + strings.TrimPrefix(env, "pr-")
	prefix := "taito-e2e-" + env

	t.Logf("environment %s, image tag %s", env, tag)

	// Whatever happens, nothing of the environment is left behind.
	t.Cleanup(func() {
		out, err := box.run(box.binary, "environment", "destroy", "--env", env, "--yes",
			"--databases", "--database-users", "--secrets")

		if err != nil {
			t.Errorf("destroy %s: %v\n%s", env, err, tail(out, 60))
		} else if err := box.removeState("taito-e2e/" + env + "/"); err != nil {
			// The state of a failed destroy stays, for a destroy by hand.
			t.Errorf("the state of %s is left behind: %v", env, err)
		}

		if err := box.removeImage("server", tag); err != nil {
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
				if strings.Contains(line, prefix) ||
					strings.Contains(line, strings.ReplaceAll(prefix, "-", "_")) ||
					strings.Contains(line, "taito_e2e_"+env) {
					t.Errorf("destroy left %s behind: %s", what, line)
				}
			}
		}
	})

	t.Run("the plan changes nothing", func(t *testing.T) {
		out := box.taito("environment", "apply", "--env", env, "--plan")

		for _, want := range []string{"db-app-password", "taito_e2e_" + env, "terraform apply"} {
			if !strings.Contains(out, want) {
				t.Errorf("the plan does not mention %q:\n%s", want, tail(out, 30))
			}
		}

		if secrets := box.tool(
			"gcloud",
			"secrets",
			"list",
			"--format=value(name)",
		); strings.Contains(
			secrets,
			prefix,
		) {
			t.Fatalf("the plan created secrets: %s", secrets)
		}
	})

	var url string

	t.Run("apply creates the secrets, the database and the service", func(t *testing.T) {
		out := box.taito("environment", "apply", "--env", env, "--yes")

		// The steps share the proxy that the run started, without a note
		// about an open port.
		if strings.Contains(out, "is open already") {
			t.Errorf("apply warned about its own proxy:\n%s", tail(out, 40))
		}

		for _, want := range []string{
			`Stored a new value of secret "db-app-password"`,
			`Created database "taito_e2e_` + env + `"`,
			"Apply complete!",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("apply did not print %q:\n%s", want, tail(out, 40))
			}
		}

		match := regexp.MustCompile(`url = "(https://[^"]+)"`).FindStringSubmatch(out)

		if match == nil {
			t.Fatalf("apply printed no url:\n%s", tail(out, 20))
		}

		url = match[1]
	})

	t.Run("a second apply keeps the secrets and the database", func(t *testing.T) {
		before := box.taito("secret", "read", "--env", env, "session-secret")
		out := box.taito("environment", "apply", "--env", env, "--yes")

		if strings.Contains(out, "Stored a new value") ||
			strings.Contains(out, "Created database") {
			t.Errorf("the second apply created something again:\n%s", tail(out, 40))
		}

		if after := box.taito(
			"secret",
			"read",
			"--env",
			env,
			"session-secret",
		); after != before ||
			len(strings.TrimSpace(after)) != 48 {
			t.Errorf("the secret changed, or is not 48 characters long")
		}
	})

	t.Run("the image is built and pushed", func(_ *testing.T) {
		box.taito("image", "bake", "--image-tag", tag, "server")
	})

	t.Run("the migration runs through the Cloud SQL proxy", func(t *testing.T) {
		out := box.taito("db-deploy:" + env)

		if !strings.Contains(out, "INSERT 0 1") {
			t.Errorf("the migration did not insert its row:\n%s", tail(out, 20))
		}
	})

	t.Run("deploy serves the image with its variable, secret and database", func(t *testing.T) {
		box.taito("deploy:"+env, tag, "--yes")

		got := fetch(
			t,
			url,
			func(s status) bool { return s.Environment == env && s.Database != "" },
		)

		if got.Greeting != "hello from "+env || !got.Secret ||
			got.Database != "stored in the database" {
			t.Errorf("the server answered %+v", got)
		}
	})

	t.Run("status and restart reach the service", func(t *testing.T) {
		if out := box.taito("status:" + env); !strings.Contains(out, prefix+"-server\tTrue") &&
			!regexp.MustCompile(prefix+`-server\s+True`).MatchString(out) {
			t.Errorf("status does not show the service as ready:\n%s", out)
		}

		if out := box.taito(
			"restart:server:" + env,
		); !strings.Contains(
			out,
			"Ready: "+prefix+"-server",
		) {
			t.Errorf("restart did not report the service as ready:\n%s", out)
		}

		fetch(t, url, func(s status) bool { return s.Environment == env })
	})

	t.Run("dump, import, connect and status go through the Cloud SQL proxy", func(t *testing.T) {
		dump := filepath.Join(t.TempDir(), "dump.sql")

		box.taito("db", "dump:"+env, dump)

		data, err := os.ReadFile(dump)

		if err != nil || !strings.Contains(string(data), "stored in the database") {
			t.Fatalf("the dump lacks the row of the migration: %v", err)
		}

		// A statement of its own, since the dump would create the table
		// again.
		change := filepath.Join(t.TempDir(), "change.sql")
		statement := "UPDATE greeting SET text = 'imported' WHERE id = 1;\n"

		if err := os.WriteFile(change, []byte(statement), 0o600); err != nil {
			t.Fatal(err)
		}

		if out := box.taito("db", "import:"+env, change, "--yes"); !strings.Contains(
			out, "UPDATE 1",
		) {
			t.Errorf("the import did not update the row:\n%s", tail(out, 20))
		}

		got := fetch(t, url, func(s status) bool { return s.Database == "imported" })

		if got.Environment != env {
			t.Errorf("the server answered %+v", got)
		}

		// connect with a statement, which needs no terminal.
		query := "SELECT 'text=' || text FROM greeting WHERE id = 1"

		if out := box.taito("db", "connect:"+env, "--", "-c", query); !strings.Contains(
			out, "text=imported",
		) {
			t.Errorf("connect did not read the row:\n%s", tail(out, 20))
		}

		if out := box.taito("db", "status:"+env); !strings.Contains(out, "taito_e2e_"+env) {
			t.Errorf("status does not list a session of the database:\n%s", tail(out, 20))
		}
	})

	// ask makes one request to the path of the server, which logs it.
	ask := func(t *testing.T, path string) {
		t.Helper()

		response, err := http.Get(url + "/" + path)

		if err != nil {
			t.Fatal(err)
		}

		_ = response.Body.Close()
	}

	t.Run("logs shows structured and plain entries, oldest first", func(t *testing.T) {
		ask(t, "marker-past")

		var (
			out   string
			lines []string
		)

		// An entry takes a moment to reach Cloud Logging.
		for deadline := time.Now().Add(2 * time.Minute); time.Now().Before(deadline); {
			out = box.taito(
				"cloud-run", "logs", "--env", env, "--since", "10m", "--no-follow", "server",
			)

			if strings.Contains(out, " INFO answered /marker-past\n") {
				break
			}

			time.Sleep(5 * time.Second)
		}

		for _, line := range strings.Split(out, "\n") {
			if logLine.MatchString(line) {
				lines = append(lines, line)
			}
		}

		// The server writes the first as plain text and the second as JSON.
		plain := strings.Index(out, " listening on port 8080\n")
		structured := strings.Index(out, " INFO answered /marker-past\n")

		if plain < 0 || structured < 0 || plain > structured {
			t.Errorf("the plain entry is at %d and the structured one at %d:\n%s",
				plain, structured, tail(out, 40))
		}

		// The lines start with their time.
		if !slices.IsSortedFunc(lines, func(a, b string) int {
			return strings.Compare(a[:len(logTime)], b[:len(logTime)])
		}) {
			t.Errorf("the entries are not in order:\n%s", tail(out, 40))
		}

		for _, line := range lines {
			if emptyLogLine.MatchString(line) {
				t.Errorf("an entry without a message: %q", line)
			}
		}
	})

	t.Run("logs follows the service until it is stopped", func(t *testing.T) {
		var out syncBuffer

		cmd := exec.Command(box.binary, "logs:server:"+env)
		cmd.Dir, cmd.Env = box.directory, box.env
		cmd.Stdout, cmd.Stderr = &out, &out

		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}

		done := make(chan struct{})

		go func() {
			_ = cmd.Wait()

			close(done)
		}()

		t.Cleanup(func() {
			_ = cmd.Process.Kill()

			<-done
		})

		waitFor := func(text string) {
			t.Helper()

			for deadline := time.Now().Add(2 * time.Minute); !strings.Contains(out.String(), text); {
				select {
				case <-done:
					t.Fatalf("logs ended by itself:\n%s", tail(out.String(), 20))
				case <-time.After(time.Second):
				}

				if time.Now().After(deadline) {
					t.Fatalf("logs did not print %q:\n%s", text, tail(out.String(), 20))
				}
			}
		}

		waitFor("SERVICE: " + prefix + "-server\n")
		waitFor(" INFO answered /marker-past\n")
		ask(t, "marker-followed")
		waitFor(" INFO answered /marker-followed\n")

		// The next reads get the entry again, and do not print it.
		time.Sleep(15 * time.Second)

		if err := cmd.Process.Signal(os.Interrupt); err != nil {
			t.Fatal(err)
		}

		select {
		case <-done:
		case <-time.After(30 * time.Second):
			t.Fatal("logs did not end on an interrupt")
		}

		if code := cmd.ProcessState.ExitCode(); code != 130 {
			t.Errorf("exit status %d:\n%s", code, tail(out.String(), 10))
		}

		for _, marker := range []string{"marker-past", "marker-followed"} {
			if count := strings.Count(out.String(), " answered /"+marker+"\n"); count != 1 {
				t.Errorf("%s is there %d times:\n%s", marker, count, tail(out.String(), 40))
			}
		}

		if text := out.String(); strings.Contains(text, "rror") {
			t.Errorf("logs ended with an error:\n%s", tail(text, 10))
		}
	})

	t.Run("down removes the service and keeps the database and secrets", func(t *testing.T) {
		box.taito("down:"+env, "--yes")

		if services := box.tool(
			"gcloud",
			"run",
			"services",
			"list",
			"--region",
			sandboxRegion,
			"--format=value(name)",
		); strings.Contains(
			services,
			prefix,
		) {
			t.Errorf("down left the service: %s", services)
		}

		if secrets := box.tool(
			"gcloud",
			"secrets",
			"list",
			"--format=value(name)",
		); !strings.Contains(
			secrets,
			prefix+"-session-secret",
		) {
			t.Errorf("down removed the secrets")
		}

		if databases := box.tool(
			"gcloud",
			"sql",
			"databases",
			"list",
			"--instance",
			"taito-e2e-pg",
			"--format=value(name)",
		); !strings.Contains(
			databases,
			"taito_e2e_"+env,
		) {
			t.Errorf("down removed the database")
		}
	})
}
