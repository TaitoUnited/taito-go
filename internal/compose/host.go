package compose

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// Host is the Docker engine of a server that Compose reaches over SSH.
type Host struct {
	// URL is the Docker host, as docker --host takes it.
	URL string
	// Destination is the destination of ssh: [USER@]HOST.
	Destination string
	// Port is the SSH port, or "" for that of the SSH configuration.
	Port string
}

var (
	sshUser = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]*$`)
	// sshHostname is a host name, an IPv4 address or a Host alias of
	// ~/.ssh/config, which may hold underscores, or an IPv6 address in
	// brackets. Docker passes the name to ssh unchanged.
	sshHostname = regexp.MustCompile(
		`^[a-zA-Z0-9_]([a-zA-Z0-9._-]*[a-zA-Z0-9_])?$|^\[[0-9a-fA-F:.]+\]$`,
	)
)

// errHostForm is the error of a Docker host that is not an SSH URL.
var errHostForm = errors.New(
	"must be an SSH URL, ssh://[USER@]HOST[:PORT]; Taito reaches the Docker engine of a server " +
		"over SSH only, not over tcp:// or unix://",
)

// ParseHost reads a Docker host of the form ssh://[USER@]HOST[:PORT].
// Other schemes, such as tcp:// and unix://, are refused: Taito reaches
// servers over SSH only, with the keys and configuration of the user.
func ParseHost(value string) (Host, error) {
	parsed, err := url.Parse(value)

	if err != nil || parsed.Scheme != "ssh" || parsed.Opaque != "" {
		return Host{}, errHostForm
	}

	if _, password := parsed.User.Password(); password {
		return Host{}, errors.New("must not hold a password; use SSH keys or an SSH agent")
	}

	if parsed.Path != "" && parsed.Path != "/" || parsed.RawQuery != "" || parsed.Fragment != "" ||
		parsed.ForceQuery {
		return Host{}, errors.New(
			"must be ssh://[USER@]HOST[:PORT], without a path, query or fragment",
		)
	}

	host, port := parsed.Host, parsed.Port()

	if port != "" {
		host = strings.TrimSuffix(host, ":"+port)

		if number, err := strconv.Atoi(port); err != nil || number < 1 || number > 65535 {
			return Host{}, fmt.Errorf("has an invalid port %q", port)
		}
	} else if strings.HasSuffix(host, ":") {
		return Host{}, errors.New("has an empty port")
	}

	if !sshHostname.MatchString(host) {
		return Host{}, fmt.Errorf("has an invalid host name %q", host)
	}

	// ssh takes an IPv6 address without the brackets of the URL.
	destination := parsed.Hostname()

	if parsed.User != nil {
		user := parsed.User.Username()

		if !sshUser.MatchString(user) {
			return Host{}, fmt.Errorf("has an invalid user name %q", user)
		}

		destination = user + "@" + destination
	}

	return Host{URL: value, Destination: destination, Port: port}, nil
}

// SSH returns the command that runs script with sh on the server, with
// the ssh of the user and process.SSHOptions: ssh never asks anything, so
// that a deployment without a terminal fails instead of waiting. ssh joins
// the remote command into one line for the login shell of the user, so
// the script and args go to it single-quoted: sh gets args as its
// positional parameters, $1 and on, which never pass through a shell.
func (host Host) SSH(script string, args ...string) process.Command {
	command := process.New("", "ssh", "-T")
	command = command.With(process.SSHOptions...)

	if host.Port != "" {
		command = command.With("-p", host.Port)
	}

	remote := "sh -c " + singleQuoted(script) + " sh"

	for _, arg := range args {
		remote += " " + singleQuoted(arg)
	}

	return command.With("--", host.Destination, remote)
}

// singleQuoted quotes word for the login shell of the server, always, so
// that no character of it, such as $, ;, a space or a quote, means
// anything to the shell: in single quotes, with each single quote of word
// closing the quotes, escaped with a backslash and opening them again.
// POSIX sh, bash and zsh read it the same.
func singleQuoted(word string) string {
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// Check returns the command that checks, once before the docker calls of a
// command, that ssh reaches the server without asking anything and that
// docker is on the PATH of the SSH user there. Docker starts ssh itself
// for each call, without BatchMode, so that a key with a passphrase and no
// agent, or an unknown host key, would make each of its calls ask; Taito's
// own ssh fails instead, with the reason on stderr.
func (host Host) Check() process.Command {
	command := host.SSH(
		`command -v docker >/dev/null 2>&1 || { echo "docker is not on the PATH of the SSH user" >&2; exit 127; }`,
	)
	command.Label = "ssh check"
	command.Stdin = strings.NewReader("")

	return command
}

// SecretManifest is the file in a secret directory that lists the secrets
// that Taito wrote there, so that it removes only its own files.
const SecretManifest = ".taito-secrets"

// SecretGroupPattern is a group name or ID for SecretAccess.
var SecretGroupPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]*$`)

// SecretAccess is who may read the secret files on the server besides the
// SSH user. The zero value keeps them to the SSH user: mode 0600 in a
// directory with mode 0700. With Group, a group name or ID, the files and
// the directory belong to that group, which may read them: mode 0640 in a
// directory with mode 0750. Nobody else may read them.
type SecretAccess struct {
	Group string
}

// Validate refuses a group that is not a plain group name or ID.
func (access SecretAccess) Validate() error {
	if access.Group != "" && !SecretGroupPattern.MatchString(access.Group) {
		return fmt.Errorf("group %q must be a group name or ID", access.Group)
	}

	return nil
}

// modes returns the modes of the files and of the directory.
func (access SecretAccess) modes() (file, directory string) {
	if access.Group != "" {
		return "640", "750"
	}

	return "600", "700"
}

// CopySecrets returns the command that writes the secrets names to
// directory on the server, over one SSH connection, and then removes the
// files that the manifest of an earlier copy lists and names does not, and
// records names as the new manifest. Its stdin must be SecretStream of the
// values, in the order of names: one base64 line each, so that no value
// appears in the arguments. Each file is replaced at once, so that a
// container never reads half a value. Files that Taito did not write stay,
// and so do names of the manifest that are empty, start with a dot or hold
// a slash. directory, the group and the modes reach the script as $1 to $4,
// and names as the parameters after them.
func (host Host) CopySecrets(
	directory string,
	names []string,
	access SecretAccess,
) process.Command {
	file, mode := access.modes()
	script := `set -e; umask 077; d=$1; g=$2; f=$3; dm=$4; shift 4; ` +
		`mkdir -p -- "$d"; if [ -n "$g" ]; then chgrp -- "$g" "$d"; fi; chmod "$dm" "$d"; ` +
		`for n in "$@"; do IFS= read -r v || { echo "the value of secret $n did not arrive" >&2; exit 1; }; ` +
		`t="$d/.$n.taito-new"; rm -f -- "$t"; printf "%s" "$v" | base64 -d > "$t"; ` +
		`if [ -n "$g" ]; then chgrp -- "$g" "$t"; fi; chmod "$f" "$t"; mv -f -- "$t" "$d/$n"; done; ` +
		`m="$d/` + SecretManifest + `"; ` +
		`if [ -f "$m" ]; then while IFS= read -r n; do case "$n" in ""|.*|*/*) continue ;; esac; ` +
		`keep=; for k in "$@"; do if [ "$k" = "$n" ]; then keep=1; fi; done; ` +
		`if [ -z "$keep" ]; then rm -f -- "$d/$n"; fi; done < "$m"; fi; ` +
		`: > "$m.taito-new"; for k in "$@"; do printf "%s\n" "$k" >> "$m.taito-new"; done; mv -f -- "$m.taito-new" "$m"`

	command := host.SSH(script, append([]string{directory, access.Group, file, mode}, names...)...)
	command.Label = "ssh copy secrets"

	return command
}

// SecretStream is the stdin of CopySecrets: each value base64-encoded on a
// line of its own, in the order of the names.
func SecretStream(values [][]byte) []byte {
	var stream []byte

	for _, value := range values {
		stream = base64.StdEncoding.AppendEncode(stream, value)
		stream = append(stream, '\n')
	}

	return stream
}
