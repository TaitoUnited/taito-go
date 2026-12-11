package compose

import (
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
	sshUser     = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9._-]*$`)
	sshHostname = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9.-]*[a-zA-Z0-9])?$|^\[[0-9a-fA-F:.]+\]$`)
)

// errHostForm is the error of a Docker host that is not an SSH URL.
var errHostForm = errors.New("must be an SSH URL, ssh://[USER@]HOST[:PORT]; Taito reaches the Docker engine of a server " +
	"over SSH only, not over tcp:// or unix://")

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

	if parsed.Path != "" && parsed.Path != "/" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.ForceQuery {
		return Host{}, errors.New("must be ssh://[USER@]HOST[:PORT], without a path, query or fragment")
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

	destination := host

	if parsed.User != nil {
		user := parsed.User.Username()

		if !sshUser.MatchString(user) {
			return Host{}, fmt.Errorf("has an invalid user name %q", user)
		}

		destination = user + "@" + host
	}

	return Host{URL: value, Destination: destination, Port: port}, nil
}

// SSH returns the command that runs script with sh on the server, with
// the ssh of the user. ssh passes the remote command to the login shell of
// the user, so the script goes to sh as one quoted argument.
func (host Host) SSH(script string) process.Command {
	command := process.New("", "ssh", "-T")

	if host.Port != "" {
		command = command.With("-p", host.Port)
	}

	return command.With("--", host.Destination, "sh -c "+process.Quote(script))
}

// SecretManifest is the file in a secret directory that lists the secrets
// that Taito wrote there, so that it removes only its own files.
const SecretManifest = ".taito-secrets"

// WriteSecret returns the command that writes its stdin to directory/name
// on the server, readable by the SSH user only: mode 0600 in a directory
// with mode 0700. The file is replaced at once, so that a container never
// reads half a value. The caller sets Stdin to the value; it never appears
// in the arguments.
func (host Host) WriteSecret(directory, name string) process.Command {
	script := "set -e; umask 077; d=" + process.Quote(directory) + "; n=" + process.Quote(name) + "; " +
		`mkdir -p -- "$d"; chmod 700 "$d"; t="$d/.$n.taito-new"; rm -f -- "$t"; ` +
		`cat > "$t"; chmod 600 "$t"; mv -f -- "$t" "$d/$n"`

	command := host.SSH(script)
	command.Label = "ssh write secret " + name

	return command
}

// PruneSecrets returns the command that removes the files of directory on
// the server that the manifest of an earlier copy lists and names does
// not, and records names as the new manifest. Files that Taito did not
// write stay.
func (host Host) PruneSecrets(directory string, names []string) process.Command {
	// The names are those of taito.yaml: letters, digits, dots,
	// underscores and hyphens, which need no quoting. Double quotes keep
	// the script readable in plans.
	list := strings.Join(names, " ")
	script := "set -e; umask 077; d=" + process.Quote(directory) + `; keep=" ` + list + ` "; ` +
		`mkdir -p -- "$d"; chmod 700 "$d"; m="$d/` + SecretManifest + `"; ` +
		`if [ -f "$m" ]; then while IFS= read -r n; do case "$n" in ""|.*|*/*) continue ;; esac; ` +
		`case "$keep" in *" $n "*) ;; *) rm -f -- "$d/$n" ;; esac; done < "$m"; fi; ` +
		`printf "%s\n" ` + list + ` > "$m.taito-new"; mv -f -- "$m.taito-new" "$m"`

	command := host.SSH(script)
	command.Label = "ssh prune secrets"
	command.Stdin = strings.NewReader("")

	return command
}
