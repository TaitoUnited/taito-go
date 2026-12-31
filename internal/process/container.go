package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// containerTools are the programs that a Container runner runs in the
// tools image. Everything else runs on the host: Docker itself, Git, and
// the commands of tasks and of the user.
var containerTools = []string{
	"aws",
	"az",
	"cloud-sql-proxy",
	"gcloud",
	"helm",
	"kubectl",
	"kubelogin",
	"mysql",
	"mysqldump",
	"pg_dump",
	"pg_restore",
	"psql",
	"sqitch",
	"terraform",
}

// credentialDirectories are the directories of the home directory, by
// their paths in it, that the tools read sign-ins and settings from. A
// tool that toolCredentials does not list gets all of them, writable.
var credentialDirectories = []string{
	".aws",
	".azure",
	".config/gcloud",
	".kube",
	".ssh",
	".terraform.d",
}

// credential is a credential directory that a tool gets, by its path in
// the home directory, and whether the tool may write to it.
type credential struct {
	path     string
	readOnly bool
}

// cluster are the directories of kubectl and helm: the kubeconfig, and
// the cloud CLIs that its exec plugins run, which refresh their tokens.
var cluster = []credential{
	{".aws", false},
	{".azure", false},
	{".config/gcloud", false},
	{".kube", false},
}

// toolCredentials are the credential directories of each tool of the
// image. The database clients and Sqitch get none: their passwords come
// in the environment. The cloud CLIs write their own directory, where
// they refresh tokens, and the kubeconfig, which "get-credentials" and
// "update-kubeconfig" write. The Cloud SQL proxy only reads the
// application default credentials, unless --gcloud-auth makes it run
// gcloud (see credentialsOf). Terraform gets the cloud directories
// of its providers, the kubeconfig of the Kubernetes and Helm providers,
// ~/.terraform.d for its credentials and plugin cache, and ~/.ssh, read
// only, for modules from Git over SSH.
var toolCredentials = map[string][]credential{
	"aws":             {{".aws", false}, {".kube", false}},
	"az":              {{".azure", false}, {".kube", false}},
	"cloud-sql-proxy": {{".config/gcloud", true}},
	"gcloud":          {{".config/gcloud", false}, {".kube", false}},
	"helm":            cluster,
	"kubectl":         cluster,
	"kubelogin":       {{".azure", false}, {".kube", false}},
	"mysql":           nil,
	"mysqldump":       nil,
	"pg_dump":         nil,
	"pg_restore":      nil,
	"psql":            nil,
	"sqitch":          nil,
	"terraform": append(
		slices.Clone(cluster),
		credential{".ssh", true},
		credential{".terraform.d", false},
	),
}

// credentialsOf returns the credential directories of the tool that
// arguments run.
func credentialsOf(arguments []string) []credential {
	program := arguments[0]

	// With --gcloud-auth the proxy signs in with gcloud, which refreshes
	// its tokens.
	if program == "cloud-sql-proxy" && slices.ContainsFunc(arguments, func(argument string) bool {
		return argument == "--gcloud-auth" || strings.HasPrefix(argument, "--gcloud-auth=")
	}) {
		return toolCredentials["gcloud"][:1]
	}

	if credentials, known := toolCredentials[program]; known {
		return credentials
	}

	credentials := make([]credential, len(credentialDirectories))

	for index, path := range credentialDirectories {
		credentials[index] = credential{path: path}
	}

	return credentials
}

// commonVariables are the prefixes of the environment variables of taito
// that every tool in a container gets as well.
var commonVariables = []string{"HTTPS_PROXY", "HTTP_PROXY", "NO_PROXY", "TERM", "TZ"}

// Prefixes of the variables of a group of tools.
var (
	cloudVariables   = []string{"ARM_", "AWS_", "AZURE_", "CLOUDSDK_", "GOOGLE_"}
	clusterVariables = append([]string{"HELM_", "KUBECONFIG", "KUBE_"}, cloudVariables...)
	postgresVariable = []string{"PG"}
	mysqlVariable    = []string{"MYSQL_"}
)

// toolVariables are the prefixes of the environment variables of taito
// that each tool gets besides commonVariables: its own settings and
// credentials, and not those of another tool. A database client does not
// get AWS_SECRET_ACCESS_KEY or TF_VAR_password because the shell has them.
// kubectl and helm get those of the cloud CLIs that their exec plugins
// run, and Terraform those of its providers, with UPCLOUD_ for the UpCloud
// provider, which has no CLI in the image. A tool that is not listed gets
// them all.
var toolVariables = map[string][]string{
	"aws":             {"AWS_", "KUBECONFIG"},
	"az":              {"ARM_", "AZURE_", "KUBECONFIG"},
	"cloud-sql-proxy": {"CLOUDSDK_", "GOOGLE_"},
	"gcloud":          {"CLOUDSDK_", "GOOGLE_", "KUBECONFIG"},
	"helm":            clusterVariables,
	"kubectl":         clusterVariables,
	"kubelogin":       {"ARM_", "AZURE_", "KUBECONFIG"},
	"mysql":           mysqlVariable,
	"mysqldump":       mysqlVariable,
	"pg_dump":         postgresVariable,
	"pg_restore":      postgresVariable,
	"psql":            postgresVariable,
	"sqitch":          {"MYSQL_", "PG", "SQITCH_"},
	"terraform":       append([]string{"TF_", "UPCLOUD_"}, clusterVariables...),
}

// variablesOf returns the prefixes of the variables of taito that the
// tool program gets.
func variablesOf(program string) []string {
	prefixes, known := toolVariables[program]

	if !known {
		prefixes = slices.Concat(
			clusterVariables, postgresVariable, mysqlVariable, []string{"SQITCH_", "TF_"},
		)
	}

	return slices.Concat(commonVariables, prefixes)
}

// Container runs the tools of the tools image in containers of it, and
// everything else with Runner. A tool gets what it has on the host:
//
//   - the project directory at its own path, and the working directory of
//     the command, so that file arguments mean the same;
//   - the user and group of taito, so that the files it writes are theirs;
//   - the home directory path as HOME, empty and writable, with those
//     directories of the cloud sign-ins, kubeconfig and SSH keys in it
//     that the tool needs (see toolCredentials);
//   - the environment of the command, and the tool settings in the
//     environment of taito (see toolVariables), by name: values do not
//     show in the docker command;
//   - a terminal, when taito has one.
//
// With the host network a tool also reaches what listens on the loopback
// address of the host, such as a database that Docker Compose publishes,
// and the host reaches the ports that a tool listens on, such as those of
// kubectl port-forward. With another network the container has a loopback
// address of its own, so Wrap bridges the two: a loopback host in the
// arguments and settings of a tool becomes HostAlias, and the ports that
// a proxy or port-forward listens on are published on the host. A changed
// setting is still passed by name, with its new value in the Secrets of
// the docker command, and the arguments that are meant for another
// computer, after the -- of kubectl and the SQL of psql -c and mysql -e,
// keep their loopback hosts.
type Container struct {
	Runner Runner
	// Image returns the tools image. It is called for each tool, so that
	// commands that run no tool need no image.
	Image func() (string, error)
	// Project returns the project directory, or "" outside a project.
	Project func() string
	// Network returns the Docker network of the tool containers, such as
	// HostNetwork, or "" for the default one of Docker.
	Network func() string
	// Prepare makes the image ready before a tool container runs, such as
	// by pulling it when Docker does not have it: the containers run with
	// --pull never. The caller makes it do its work once. Nil skips it.
	Prepare func(ctx context.Context, image string) error
	// Enabled tells whether the tools run in the image at all; when it
	// returns false, every command runs on the host. It is asked when the
	// first tool runs. Nil means that they do.
	Enabled func() bool
	// RunOptions are extra options of docker run.
	RunOptions []string
	// Home, Environ, UID and GID default to those of taito.
	Home     string
	Environ  []string
	UID, GID int
	// Passwd is a user database with the user of taito in it, for tools
	// such as ssh that refuse to run as a user without a name. Empty
	// leaves that of the image.
	Passwd string
}

// HostNetwork is the Docker network that shares the network of the host.
const HostNetwork = "host"

// HostAlias is the name of the host in a container that does not share
// its network.
const HostAlias = "host.docker.internal"

// loopbackHost matches a loopback host as a whole argument, as the value
// of an option or setting, or in a URL.
var loopbackHost = regexp.MustCompile(`(^|[=@/])(127\.0\.0\.1|localhost)($|[:/])`)

// toHostAlias returns value with its loopback hosts replaced by HostAlias.
func toHostAlias(value string) string {
	return loopbackHost.ReplaceAllString(value, "${1}"+HostAlias+"${3}")
}

// sqlOptions are the options of the database clients whose values are SQL,
// which runs on the database server: a loopback host in it is that of the
// server.
var sqlOptions = map[string][]string{"mysql": {"-e", "--execute"}, "psql": {"-c", "--command"}}

// bridgedArguments returns arguments with their loopback hosts replaced by
// HostAlias, except in what is meant for another computer: a command after
// the -- of kubectl, and the SQL of a database client.
func bridgedArguments(arguments []string) []string {
	changed := slices.Clone(arguments)
	program := arguments[0]

	for index := 1; index < len(changed); index++ {
		argument := changed[index]

		if argument == "--" && program == "kubectl" {
			break
		}

		if slices.Contains(sqlOptions[program], argument) {
			// The value is the next argument.
			index++

			continue
		}

		if option, _, found := strings.Cut(
			argument,
			"=",
		); found &&
			slices.Contains(sqlOptions[program], option) {
			continue
		}

		changed[index] = toHostAlias(argument)
	}

	return changed
}

// bridgedValues returns the NAME=value entries of the variables, by their
// names, whose values in the container differ from those of the host,
// where a loopback host becomes HostAlias. Wrap puts them in Secrets of the
// docker command, which passes the variables by name: values that may hold
// credentials, such as a database URL, stay out of its arguments and
// traces.
func (container Container) bridgedValues(command Command, variables []string) []string {
	values := container.values(command, true)

	var entries []string

	// A credential is no address: a password that reads localhost stays
	// what it is. A credential that is a URL, such as a database URL with
	// its password, has a host to replace.
	credential := func(name string) bool {
		return SecretName(name) || slices.ContainsFunc(command.Secrets, func(entry string) bool {
			return strings.HasPrefix(entry, name+"=")
		})
	}

	for _, name := range variables {
		value, known := values[name]

		if !known || credential(name) && !strings.Contains(value, "://") {
			continue
		}

		if toHostAlias(value) != value {
			entries = append(entries, name+"="+toHostAlias(value))
		}
	}

	return entries
}

var (
	localPort   = regexp.MustCompile(`^(\d+)(:\d+)?$`)
	anyAddress  = "0.0.0.0"
	loopbackIP4 = "127.0.0.1"
)

// listening returns the arguments of a tool that listens for connections,
// kubectl port-forward or cloud-sql-proxy, changed to listen on every
// address of its container, and the ports to publish on the host for it, as
// values of the --publish option of docker run. It returns no ports for
// other commands.
func listening(arguments []string) (changed, publish []string) {
	var ports []string

	switch {
	case arguments[0] == "kubectl" && slices.Contains(arguments, "port-forward"):
		for _, argument := range arguments[slices.Index(arguments, "port-forward")+1:] {
			if match := localPort.FindStringSubmatch(argument); match != nil {
				ports = append(ports, match[1])
			}
		}
	case arguments[0] == "cloud-sql-proxy":
		for index, argument := range arguments {
			if value, found := strings.CutPrefix(argument, "--port="); found {
				ports = append(ports, value)
			} else if argument == "--port" && index+1 < len(arguments) {
				ports = append(ports, arguments[index+1])
			}
		}
	}

	if len(ports) == 0 {
		return arguments, nil
	}

	address := loopbackIP4
	changed = slices.Clone(arguments)

	for index, argument := range changed {
		value, inline := strings.CutPrefix(argument, "--address=")

		switch {
		case inline:
			changed[index] = "--address=" + anyAddress
		case argument == "--address" && index+1 < len(changed):
			value, changed[index+1] = changed[index+1], anyAddress
		default:
			continue
		}

		// Only the loopback address and every address make sense for a
		// port of the host.
		if value == anyAddress {
			address = anyAddress
		}
	}

	if !slices.ContainsFunc(
		changed,
		func(argument string) bool { return strings.HasPrefix(argument, "--address") },
	) {
		changed = append(changed, "--address", anyAddress)
	}

	for _, port := range ports {
		publish = append(publish, address+":"+port+":"+port)
	}

	return changed, publish
}

// ContainerTool reports whether a Container runner runs the program name
// in the tools image.
func ContainerTool(name string) bool {
	return slices.Contains(containerTools, name)
}

// NewContainer returns a Container runner for the user of taito.
func NewContainer(
	runner Runner,
	image func() (string, error),
	project func() string,
	network func() string,
	options []string,
) Container {
	home, _ := os.UserHomeDir()

	container := Container{
		Runner: Use(runner), Image: image, Project: project, Network: network, RunOptions: options,
		Home: home, Environ: os.Environ(), UID: os.Getuid(), GID: os.Getgid(),
	}
	container.Passwd = container.passwd()

	return container
}

// passwd writes the user database of the tool containers to the cache
// directory of the user and returns its path, or "" when it cannot.
func (container Container) passwd() string {
	cache, err := os.UserCacheDir()

	if err != nil || container.UID == 0 {
		return ""
	}

	name := "taito"

	if account, err := user.Current(); err == nil &&
		!strings.ContainsAny(account.Username, ":\n\\ ") &&
		account.Username != "" {
		name = account.Username
	}

	path := filepath.Join(cache, "taito", "passwd-"+strconv.Itoa(container.UID))
	content := fmt.Sprintf(
		"root:x:0:0:root:/root:/bin/bash\n%s:x:%d:%d::%s:/bin/bash\n",
		name,
		container.UID,
		container.GID,
		container.Home,
	)

	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return path
	}

	if os.MkdirAll(filepath.Dir(path), 0o755) != nil ||
		os.WriteFile(path, []byte(content), 0o644) != nil {
		return ""
	}

	return path
}

// Active reports whether the tools run in the image.
func (container Container) Active() bool {
	return container.Enabled == nil || container.Enabled()
}

// prepare runs Prepare before command when command runs in the image.
func (container Container) prepare(ctx context.Context, command Command) error {
	if container.Prepare == nil || len(command.Arguments) == 0 ||
		!ContainerTool(command.Arguments[0]) ||
		!container.Active() {
		return nil
	}

	image, err := container.image()

	if err != nil {
		return err
	}

	return container.Prepare(ctx, image)
}

// image returns the tools image, and refuses one that docker would read as
// an option, such as --privileged, or that is not one word: TAITO_TOOLS_IMAGE
// and the settings of the user are not checked as tools.image is.
func (container Container) image() (string, error) {
	image, err := container.Image()

	if err != nil {
		return "", err
	}

	if image == "" || strings.HasPrefix(image, "-") ||
		strings.ContainsFunc(image, unicode.IsSpace) ||
		strings.ContainsRune(image, 0) {
		return "", fmt.Errorf(
			"invalid tools image %q: give an image reference, such as ghcr.io/taitounited/taito-tools:gcp",
			image,
		)
	}

	return image, nil
}

func (container Container) Run(ctx context.Context, command Command, streams IO) error {
	if err := container.prepare(ctx, command); err != nil {
		return err
	}

	stdin := command.Stdin

	if stdin == nil {
		stdin = streams.Stdin
	}

	wrapped, err := container.Wrap(
		command,
		stdin != nil,
		IsTerminal(stdin) && IsTerminal(streams.Stdout),
	)

	if err != nil {
		return err
	}

	wrapped.TimedAs = timedName(command)

	return container.Runner.Run(ctx, wrapped, streams)
}

func (container Container) Output(
	ctx context.Context,
	command Command,
	stderr io.Writer,
) ([]byte, error) {
	if err := container.prepare(ctx, command); err != nil {
		return nil, err
	}

	wrapped, err := container.Wrap(command, command.Stdin != nil, false)

	if err != nil {
		return nil, err
	}

	wrapped.TimedAs = timedName(command)

	return container.Runner.Output(ctx, wrapped, stderr)
}

// Wrap returns the docker run command that runs command in the tools
// image, or command itself when it is not a tool of the image. With input
// the container reads the input of the command, and with terminal it gets
// a terminal.
func (container Container) Wrap(command Command, input, terminal bool) (Command, error) {
	if len(command.Arguments) == 0 || !ContainerTool(command.Arguments[0]) || !container.Active() {
		return command, nil
	}

	image, err := container.image()

	if err != nil {
		return Command{}, err
	}

	directory := command.Directory

	if directory == "" {
		if directory, err = os.Getwd(); err != nil {
			return Command{}, err
		}
	}

	// With --init the tool is not process 1, which ignores the signals
	// that it does not handle. Docker never pulls the image on its own:
	// Prepare does, as a step of its own.
	args := []string{"docker", "run", "--rm", "--init", "--pull", "never"}

	// A proxy runs until it is stopped, and gets a name, as in Background,
	// so that it is easy to recognise.
	name := ""

	if longRunning(command.Arguments) {
		name = containerName(command.Arguments[0])
		args = append(args, "--name", name)
	}

	if input {
		args = append(args, "--interactive")
	}

	if terminal {
		args = append(args, "--tty")
	}

	args = append(args, "--user", strconv.Itoa(container.UID)+":"+strconv.Itoa(container.GID))

	project := directory

	if container.Project != nil {
		if root := container.Project(); root != "" {
			project = root
		}
	}

	var mounted []string

	// tmpfs is the home directory when it is empty in the container: not
	// when the tool works in it, which mounts it, and Docker refuses two
	// mounts on one path.
	home, tmpfs := container.Home, ""

	if home != "" {
		args = append(args, "--env", "HOME="+home)

		if home != project && home != directory {
			// The mounts below would otherwise leave a home directory that
			// only root can write to.
			tmpfs = home
			args = append(args, "--tmpfs", home+":exec,mode=1777")
		}

		for _, credential := range credentialsOf(command.Arguments) {
			path := filepath.Join(home, filepath.FromSlash(credential.path))

			if info, err := os.Stat(path); err == nil && info.IsDir() {
				args = append(args, bind(path, path, credential.readOnly)...)
				mounted = append(mounted, path)
			}
		}
	}

	args = append(args, bind(project, project, false)...)
	mounted = append(mounted, project)

	if !within(directory, mounted) {
		args = append(args, bind(directory, directory, false)...)
		mounted = append(mounted, directory)
	}

	files, err := container.files(
		command,
		directory,
		mounted,
		container.withheld(command.Arguments),
		tmpfs,
	)

	if err != nil {
		return Command{}, err
	}

	for _, path := range files {
		args = append(args, bind(path, path, false)...)
	}

	if container.Passwd != "" {
		args = append(args, bind(container.Passwd, "/etc/passwd", true)...)
	}

	network := container.network()
	bridged := network != HostNetwork
	variables := container.variables(command)

	for _, name := range variables {
		args = append(args, "--env", name)
	}

	if network != "" {
		args = append(args, "--network", network)
	}

	arguments := command.Arguments

	if bridged {
		args = append(args, "--add-host", HostAlias+":host-gateway")

		changed, publish := listening(arguments)

		if len(publish) == 0 {
			changed = bridgedArguments(arguments)
		}

		for _, port := range publish {
			args = append(args, "--publish", port)
		}

		arguments = changed
	}

	args = append(args, container.RunOptions...)
	args = append(args, "--workdir", directory, "--entrypoint", command.Arguments[0], image)

	wrapped := command
	wrapped.Arguments = slices.Concat(args, arguments[1:])
	wrapped.containerName = name

	if bridged {
		wrapped.Secrets = slices.Concat(
			command.Secrets,
			container.bridgedValues(command, variables),
		)
	}

	if wrapped.Label == "" {
		wrapped.Label = label(command.Arguments[0], command.Arguments[1:])
	}

	wrapped.sensitive = command.sensitive
	wrapped.exact = command.secretValues()

	return wrapped, nil
}

// systemDirectories hold the programs and settings of the image. A path in
// them is never mounted: it would replace what the tools need, and is
// often a path in another computer, as in "kubectl exec web -- /bin/sh".
var systemDirectories = []string{
	"/bin",
	"/dev",
	"/etc",
	"/lib",
	"/lib64",
	"/opt",
	"/proc",
	"/run",
	"/sbin",
	"/sys",
	"/usr",
	"/var/lib",
	"/var/run",
}

// within reports whether path is one of directories or in one of them.
func within(path string, directories []string) bool {
	return slices.ContainsFunc(directories, func(directory string) bool {
		relative, err := filepath.Rel(directory, path)

		return err == nil && relative != ".." &&
			!strings.HasPrefix(relative, ".."+string(filepath.Separator))
	})
}

// reaches tells whether a mount of path would hold a file of directories:
// path, with its symbolic links followed, is in one of them, or one of
// them is in path.
func reaches(path string, directories []string) bool {
	resolved := func(path string) string {
		if target, err := filepath.EvalSymlinks(path); err == nil {
			return target
		}

		return path
	}

	target := resolved(path)

	return slices.ContainsFunc(directories, func(directory string) bool {
		directory = resolved(directory)

		return within(target, []string{directory}) || within(directory, []string{target})
	})
}

// bind returns the docker run option that mounts source of this computer
// at target. It is --mount and not --volume, whose SOURCE:TARGET form
// cannot name a path with a colon in it.
func bind(source, target string, readOnly bool) []string {
	// The value is a line of CSV: a field with a comma or a quote is
	// quoted, with its quotes doubled.
	field := func(key, value string) string {
		text := key + "=" + value

		if strings.ContainsAny(text, ",\"") {
			text = `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
		}

		return text
	}

	mount := "type=bind," + field("source", source) + "," + field("target", target)

	if readOnly {
		mount += ",readonly"
	}

	return []string{"--mount", mount}
}

// withheld returns the credential directories that the tool that arguments
// run does not get, by their paths.
func (container Container) withheld(arguments []string) []string {
	var paths []string

	for _, name := range credentialDirectories {
		if !slices.ContainsFunc(
			credentialsOf(arguments),
			func(credential credential) bool { return credential.path == name },
		) {
			paths = append(paths, filepath.Join(container.Home, filepath.FromSlash(name)))
		}
	}

	return paths
}

// files returns the paths outside the mounted directories that command
// names and the container needs: the files and directories in its
// arguments and in its tool settings, such as KUBECONFIG. A setting that
// names a path in withheld, a credential directory that the tool does not
// get, is left out: psql gets no kubeconfig. For a file that
// an argument names and that does not exist yet, such as the target of a
// dump, it is the directory of the file. It fails when an argument would
// need home, the home directory that is a tmpfs in the container, such as
// a new file directly in it: mounting it would give the tool every file
// of the home directory, and Docker refuses two mounts on one path.
func (container Container) files(
	command Command,
	directory string,
	mounted, withheld []string,
	home string,
) ([]string, error) {
	var (
		paths []string
		err   error
	)

	add := func(value string, create bool) {
		if value == "" || strings.Contains(value, "://") || err != nil {
			return
		}

		path := value

		if !filepath.IsAbs(path) {
			path = filepath.Join(directory, path)
		}

		path = filepath.Clean(path)

		// An argument gets no more than a setting does: not the
		// credentials of another tool.
		if create && container.Home != "" && within(path, withheld) {
			err = fmt.Errorf(
				"%s in the tools image cannot use %s: it is in a credential directory that "+
					"Taito gives only to the tool it belongs to",
				command.Arguments[0],
				value,
			)

			return
		}

		if _, err := os.Stat(path); err != nil {
			if !create {
				return
			}

			path = filepath.Dir(path)

			if info, err := os.Stat(path); err != nil || !info.IsDir() {
				return
			}
		}

		if path == string(filepath.Separator) || within(path, systemDirectories) ||
			within(path, mounted) ||
			within(path, paths) {
			return
		}

		if home != "" && path == home {
			// A setting that names the home directory gets the empty one.
			if create {
				err = fmt.Errorf(
					"%s in the tools image cannot use %s: Taito does not mount the whole home directory %s; "+
						"use a path in a directory under it, or run "+cliname.Command+" in the home directory",
					command.Arguments[0],
					value,
					home,
				)
			}

			return
		}

		// The mount follows symbolic links and brings what is under it:
		// a link into a credential directory, or a directory that holds
		// one, would give the tool the credentials all the same.
		if container.Home != "" && reaches(path, withheld) {
			if create {
				err = fmt.Errorf(
					"%s in the tools image cannot use %s: it leads to, or holds, a credential "+
						"directory that Taito gives only to the tool it belongs to",
					command.Arguments[0],
					value,
				)
			}

			return
		}

		paths = append(paths, path)
	}

	copies := false

	for index, argument := range command.Arguments[1:] {
		// kubectl cp names its files, one of them of this computer,
		// after the --. A context, namespace or container may have the
		// name cp too.
		previous := command.Arguments[index]
		copies = copies || argument == "cp" && !strings.HasPrefix(previous, "-")

		// What follows is a command for another computer.
		if argument == "--" && command.Arguments[0] == "kubectl" && !copies {
			break
		}

		if option, value, found := strings.Cut(
			argument,
			"=",
		); found &&
			strings.HasPrefix(option, "-") {
			argument = value
		}

		add(argument, true)
	}

	values := container.values(command, false)

	for _, name := range container.variables(command) {
		for index, value := range filepath.SplitList(values[name]) {
			if filepath.IsAbs(value) &&
				(container.Home == "" || !within(filepath.Clean(value), withheld)) {
				// kubectl and the get-credentials commands of the cloud
				// CLIs create the first file of KUBECONFIG when it is
				// missing, so the tool gets its directory.
				add(value, name == "KUBECONFIG" && index == 0 && missing(value))
			}
		}
	}

	return paths, err
}

// missing reports whether nothing is at path.
func missing(path string) bool {
	_, err := os.Lstat(path)

	return errors.Is(err, fs.ErrNotExist)
}

func (container Container) network() string {
	if container.Network == nil {
		return ""
	}

	return container.Network()
}

// Background returns the command that Start runs for command: the docker
// run command of Wrap, with a name for the container.
func (container Container) Background(command Command) (Command, error) {
	if len(command.Arguments) == 0 || !ContainerTool(command.Arguments[0]) || !container.Active() {
		return command, nil
	}

	if err := container.prepare(context.Background(), command); err != nil {
		return Command{}, err
	}

	wrapped, err := container.Wrap(command, false, false)

	if err != nil {
		return Command{}, err
	}

	// The container gets a name, so that Stop can remove it when it has to
	// kill the docker client, which then leaves the container running.
	if wrapped.containerName == "" {
		name := containerName(command.Arguments[0])
		wrapped.Arguments = slices.Concat(
			wrapped.Arguments[:6],
			[]string{"--name", name},
			wrapped.Arguments[6:],
		)
		wrapped.containerName = name
	}

	return wrapped, nil
}

// containerName returns a new name for a container of the tool program:
// taito-PROGRAM-PID-SUFFIX.
func containerName(program string) string {
	return "taito-" + program + "-" + strconv.Itoa(
		os.Getpid(),
	) + "-" + strconv.FormatInt(
		time.Now().UnixNano()%1_000_000,
		36,
	)
}

// longRunning reports whether arguments run a proxy, which runs until it
// is stopped: the Cloud SQL proxy, or kubectl port-forward.
func longRunning(arguments []string) bool {
	return arguments[0] == "cloud-sql-proxy" ||
		arguments[0] == "kubectl" && slices.Contains(arguments, "port-forward")
}

// values returns the environment of command, by name, as the program
// gets it: a later entry wins. Secrets are left out unless secrets is set.
func (container Container) values(command Command, secrets bool) map[string]string {
	values := map[string]string{}
	entries := slices.Concat(
		command.environ(container.Environ),
		command.Inherited,
		command.Environment,
	)

	if secrets {
		entries = append(entries, command.Secrets...)
	}

	for _, entry := range entries {
		name, value, _ := strings.Cut(entry, "=")
		values[name] = value
	}

	return values
}

// variables returns the names of the environment variables that the tool
// gets: those of command, and the tool settings of taito.
func (container Container) variables(command Command) []string {
	var names []string

	prefixes := commonVariables

	if len(command.Arguments) > 0 {
		prefixes = variablesOf(filepath.Base(command.Arguments[0]))
	}

	for _, entry := range command.environ(container.Environ) {
		name, _, _ := strings.Cut(entry, "=")

		if slices.ContainsFunc(
			prefixes,
			func(prefix string) bool { return strings.HasPrefix(name, prefix) },
		) {
			names = append(names, name)
		}
	}

	for _, entry := range slices.Concat(command.Inherited, command.Environment, command.Secrets) {
		name, _, _ := strings.Cut(entry, "=")
		names = append(names, name)
	}

	slices.Sort(names)

	return slices.Compact(names)
}
