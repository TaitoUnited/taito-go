// Package process describes and runs external programs. Every external tool
// call in taito-go goes through a Runner so that commands can be traced,
// interrupted cleanly and replaced in tests.
//
// # Signals
//
// Children of the Exec runner share the process group of taito, so that
// Ctrl-C and job control in the terminal reach them directly. While a child
// runs, its runner catches SIGINT, SIGTERM and SIGHUP:
//
//   - A SIGINT that the terminal delivered, because taito is in the
//     foreground of its terminal, is the child's business, as it is in a
//     shell: interactive programs such as psql or ssh cancel a query or a
//     line and keep running, and tools such as Terraform shut down cleanly,
//     which a second copy would break. Neither the runner nor WithSignals
//     acts on it or counts it. Only if the child dies of SIGINT is the
//     command interrupted, and the contexts of WithSignals are cancelled;
//     a child that exits by itself, with any status, is not.
//   - Any other signal, such as SIGTERM or a SIGINT that reached taito
//     alone, is passed on to the child, which may take as long as it needs
//     to shut down. A second one sends SIGTERM, and SIGKILL after the grace
//     period; a third one kills the child at once.
//   - An interrupted command fails with an Interrupted error, whose exit
//     code is 128 plus the signal number; IsInterrupted tells it from a
//     child that merely exited with that status.
//
// Cancelling the context of a command for another reason, such as a
// timeout, sends SIGTERM and SIGKILL after the grace period. A context
// cancelled by WithSignals is treated as the signal itself. A command
// whose context is already done does not start.
//
// Only the child is signalled, not processes that it left behind. Once the
// child has exited, its runner waits up to the grace period for such
// processes to close the output pipes, and then closes them.
//
// Background commands (Start) run in process groups of their own, so that
// Ctrl-C reaches only the foreground command; their owners stop them, which
// WithSignals gives the chance to do.
package process

import (
	"encoding/json"
	"io"
	"os/exec"
	"slices"
	"strings"
)

// Command describes an external program invocation without starting it.
//
// The environment of the process is the environment of taito, then
// Inherited, Environment and Secrets; a later entry wins. Traces and
// plans print only Environment, so route every value by who may see it:
//
//   - Inherited: bulk variables the command takes over from its caller,
//     such as the taito_* chain state. Never printed or serialized.
//   - Environment: the few settings that the command itself adds. Printed,
//     except values whose names look secret (see SecretName) and values
//     listed in Secrets or Redact, which print as ***.
//   - Secrets: credentials. Printed as NAME=*** and never serialized.
type Command struct {
	Directory   string   `json:"directory,omitempty"`
	Arguments   []string `json:"arguments"`
	Environment []string `json:"environment,omitempty"`
	// Inherited are NAME=value environment entries that the command takes
	// over from its caller, such as the chain state of a step. They are
	// never printed or serialized: they may hold secret values and would
	// drown the trace.
	Inherited []string `json:"-"`
	// Secrets are extra NAME=value environment entries that are never
	// printed or serialized, such as database passwords.
	Secrets []string `json:"-"`
	// SecretRefs are NAME=SECRET entries: environment variables whose
	// values the caller reads from the secret named SECRET just before
	// the command runs, and adds to Secrets. String prints them as ***.
	SecretRefs []string `json:"-"`
	// Files are files that exist only while the command runs, such as a
	// rendered values file: RunEach writes them before the command and
	// removes them after it.
	Files []File `json:"-"`
	// Redact lists values, such as a password that a program only accepts
	// as an argument, that String prints as *** wherever they appear in
	// the arguments. Prefer Secrets or Stdin, which keep values out of the
	// process list too.
	Redact []string `json:"-"`
	// Unset names variables of the environment of taito that the program
	// must not see, such as DOCKER_TLS_VERIFY for a docker call that
	// selects its engine with --host. Entries of Inherited, Environment and
	// Secrets still apply.
	Unset []string `json:"-"`
	// Stdin overrides the input stream given to the runner.
	Stdin io.Reader `json:"-"`
	// Label names the command in step summaries, such as "kubectl get
	// pods". Without it, summaries use the program and its leading words.
	Label string `json:"-"`
	// containerName is the name of the container of a background command
	// that a Container runner wrapped.
	containerName string
}

// File is a file that exists only while a command runs.
type File struct {
	// Path is the absolute path of the file, which only the user can
	// read.
	Path string
	Data []byte
	// Sources are the files that Data was made from, for plans.
	Sources []string
	// Parents is the number of directories above the file that are
	// removed with it when they are empty.
	Parents int
}

// New returns a command for argv in directory.
func New(directory string, argv ...string) Command {
	return Command{Directory: directory, Arguments: argv}
}

// Bash returns a command that runs script with /bin/bash. The arguments
// are the positional parameters of the script, so that values reach it
// without being parsed as shell code.
func Bash(script string, args ...string) Command {
	return New("", "/bin/bash", "-c", script, "--").With(args...)
}

// With returns a copy of command with args appended.
func (command Command) With(args ...string) Command {
	command.Arguments = slices.Concat(command.Arguments, args)
	return command
}

// cmd builds the *exec.Cmd of command for the runners and Start, which
// supervise the processes they start.
func (command Command) cmd() *exec.Cmd {
	if len(command.Arguments) == 0 {
		// exec.Command with an empty name fails with a clear error on Start.
		return exec.Command("")
	}

	cmd := exec.Command(command.Arguments[0], command.Arguments[1:]...)
	cmd.Dir = command.Directory

	if len(command.Inherited) != 0 || len(command.Environment) != 0 || len(command.Secrets) != 0 ||
		len(command.Unset) != 0 {
		cmd.Env = slices.Concat(
			command.environ(cmd.Environ()),
			command.Inherited,
			command.Environment,
			command.Secrets,
		)
	}

	if command.Stdin != nil {
		cmd.Stdin = command.Stdin
	}

	return cmd
}

// environ returns the entries of environ, the environment of taito, that
// command passes on: those whose names Unset does not list.
func (command Command) environ(environ []string) []string {
	if len(command.Unset) == 0 {
		return environ
	}

	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(command.Unset, name)
	})
}

// String renders command as a shell-quoted line. It leaves Inherited out
// and prints Secrets, Environment values whose names look secret, and the
// values in Secrets and Redact as ***.
func (command Command) String() string {
	var line strings.Builder

	if command.Directory != "" {
		line.WriteString("cd " + Quote(command.Directory) + " && ")
	}

	hidden := command.hiddenValues()

	for _, entry := range command.Environment {
		name, value, _ := strings.Cut(entry, "=")
		shown := Quote(value)

		if masked(name, value, hidden) {
			shown = "***"
		}

		line.WriteString(name + "=" + shown + " ")
	}

	for _, entry := range slices.Concat(command.Secrets, command.unresolvedRefs()) {
		name, _, _ := strings.Cut(entry, "=")
		line.WriteString(name + "=*** ")
	}

	line.WriteString(QuoteArgs(command.redacted()))

	return line.String()
}

// MarshalJSON serializes command for plans with the values that String
// masks as ***: Environment values whose names look secret, and the values
// in Secrets and Redact. Inherited and Secrets are left out.
func (command Command) MarshalJSON() ([]byte, error) {
	hidden := command.hiddenValues()

	var environment []string

	for _, entry := range command.Environment {
		name, value, _ := strings.Cut(entry, "=")

		if masked(name, value, hidden) {
			entry = name + "=***"
		}

		environment = append(environment, entry)
	}

	for _, entry := range command.SecretRefs {
		name, _, _ := strings.Cut(entry, "=")
		environment = append(environment, name+"=***")
	}

	return json.Marshal(struct {
		Directory   string   `json:"directory,omitempty"`
		Arguments   []string `json:"arguments"`
		Environment []string `json:"environment,omitempty"`
	}{command.Directory, command.redacted(), environment})
}

// unresolvedRefs returns the entries of SecretRefs whose variables are not
// in Secrets yet.
func (command Command) unresolvedRefs() []string {
	var refs []string

	for _, entry := range command.SecretRefs {
		name, _, _ := strings.Cut(entry, "=")

		if !slices.ContainsFunc(command.Secrets, func(secret string) bool {
			return strings.HasPrefix(secret, name+"=")
		}) {
			refs = append(refs, entry)
		}
	}

	return refs
}

// masked reports whether String hides the value of the Environment entry
// name, given the values in Secrets and Redact.
func masked(name, value string, hidden []string) bool {
	return value != "" && (SecretName(name) || slices.Contains(hidden, value))
}

// SecretName reports whether an environment variable name looks like it
// holds a credential, such as secret_value_1, PGPASSWORD, MYSQL_PWD,
// GITHUB_TOKEN or taito_admin_key. String masks the values of such
// Environment entries; callers should still pass them as Secrets.
func SecretName(name string) bool {
	name = strings.ToLower(name)

	for _, part := range []string{"secret", "password", "passwd", "token", "credential", "private"} {
		if strings.Contains(name, part) {
			return true
		}
	}

	return strings.HasSuffix(name, "key") || strings.HasSuffix(name, "pwd")
}

// hiddenValues returns the non-empty values of Secrets and Redact.
func (command Command) hiddenValues() []string {
	hidden := make([]string, 0, len(command.Secrets)+len(command.Redact))

	for _, entry := range command.Secrets {
		if _, value, _ := strings.Cut(entry, "="); value != "" {
			hidden = append(hidden, value)
		}
	}

	for _, value := range command.Redact {
		if value != "" {
			hidden = append(hidden, value)
		}
	}

	return hidden
}

// redacted returns the arguments with the values in Redact masked.
func (command Command) redacted() []string {
	if len(command.Redact) == 0 {
		return command.Arguments
	}

	masked := make([]string, len(command.Arguments))

	for i, argument := range command.Arguments {
		for _, value := range command.Redact {
			if value != "" {
				argument = strings.ReplaceAll(argument, value, "***")
			}
		}

		masked[i] = argument
	}

	return masked
}

// QuoteArgs shell-quotes each argument and joins them with spaces.
func QuoteArgs(args []string) string {
	quoted := make([]string, len(args))

	for i, arg := range args {
		quoted[i] = Quote(arg)
	}

	return strings.Join(quoted, " ")
}

// Quote returns word quoted for POSIX shells when it needs quoting.
func Quote(word string) string {
	if word == "" {
		return "''"
	}

	if strings.IndexFunc(word, needsQuoting) < 0 {
		return word
	}

	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

func needsQuoting(r rune) bool {
	safe := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
		strings.ContainsRune("-_./:=@%+,", r)

	return !safe
}
