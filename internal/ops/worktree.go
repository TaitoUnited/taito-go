package ops

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/worktree"
)

// taitoPortPrefix starts the values that give the ports of a worktree,
// which the ports themselves must not be read from.
const taitoPortPrefix = project.TaitoPrefix + "PORT_"

// WorktreeApplies tells whether a linked git worktree gets a local stack
// of its own for config: the environment is local, where Docker Compose
// runs on this computer, and compose.worktrees does not turn it off.
func WorktreeApplies(config project.Effective) bool {
	return config.Environment == project.LocalEnvironment && config.Compose != nil &&
		config.Compose.Host == "" && config.Compose.WorktreesEnabled()
}

// sharedNetworkKey is the name of the network of the shared stack in the
// generated Compose file of a worktree.
const sharedNetworkKey = "taito-shared"

// ApplyWorktree returns config as the linked worktree entry of tree runs
// it: with a Compose project name of its own, and with the published
// ports, the ports of the local databases and the local links moved by the
// number of the worktree times compose.worktrees.portStep. The Compose
// files are not changed: ComposeGenerated replaces their ports.
//
// shared is the entry of the stack of compose.worktrees.shared, or the
// zero entry without one. The databases of its servers get the port of
// that stack, and a name of the worktree.
func ApplyWorktree(
	config project.Effective,
	tree worktree.Tree,
	entry, shared worktree.Entry,
) (project.Effective, error) {
	if !WorktreeApplies(config) || !tree.Linked || entry.Instance < 1 {
		return config, nil
	}

	base := config
	step := config.Compose.PortStep()
	stack := *config.Compose
	stack.ProjectName = WorktreeProject(config, tree, entry.Name)
	config.Worktree = &project.Worktree{
		Instance: entry.Instance, Name: entry.Name, Root: tree.Root, Common: tree.Common,
		MainProject: config.Compose.ProjectName, Base: &base,
		Offset: entry.Instance * step, Ports: map[string]int{},
	}

	if services := config.Compose.SharedServices(); len(services) > 0 && shared.Instance > 0 {
		name := WorktreeBase(config, tree) + "-" + worktree.SharedName
		config.Worktree.Shared = &project.SharedStack{
			Project: name, Network: name + "_default",
			Instance: shared.Instance, Offset: shared.Instance * step,
			Services: slices.Clone(services),
		}
	}

	config.Compose = &stack

	return moveStack(config, entry.Name)
}

// SharedConfig returns the configuration of the stack that the worktree
// of config shares with the other worktrees: that of the main checkout,
// with the taito.yaml of this worktree, a Compose project name of its own
// and its ports moved like those of a worktree. ok is false for a
// configuration without such a stack.
func SharedConfig(config project.Effective) (shared project.Effective, ok bool) {
	tree := config.Worktree

	if tree == nil || tree.Shared == nil || tree.Base == nil {
		return config, false
	}

	shared = *tree.Base
	stack := *shared.Compose
	stack.ProjectName = tree.Shared.Project
	shared.Compose = &stack
	shared.Worktree = &project.Worktree{
		Instance: tree.Shared.Instance, Name: worktree.SharedName, Root: tree.Root,
		Common: tree.Common, MainProject: tree.MainProject, Stack: true,
		Offset: tree.Shared.Offset, Ports: map[string]int{},
	}

	shared, err := moveStack(shared, worktree.SharedName)

	return shared, err == nil
}

// SharedService tells whether the worktree of config leaves the Compose
// service to the shared stack.
func SharedService(config project.Effective, service string) bool {
	return config.Worktree != nil && config.Worktree.Shared != nil &&
		slices.Contains(config.Worktree.Shared.Services, service)
}

// moveStack moves the local databases, the published ports and the local
// links of config by the offset of its worktree, and those of the services
// of a shared stack by the offset of that stack. name is the name of the
// worktree, for the messages.
func moveStack(config project.Effective, name string) (project.Effective, error) {
	tree := config.Worktree
	shared := tree.Shared
	// main are the ports of the main checkout by service, and moved what
	// is added to each port of this computer that the stack uses there.
	main := map[string]compose.ServicePorts{}
	moved := map[int]int{}

	// Without the Compose files by name there are no ports to read:
	// ComposeGenerated says so when a compose command runs.
	_, read, filesErr := composeFiles(config, "")

	if filesErr == nil {
		var err error

		if main, err = shiftedPorts(config, read, 0); err != nil {
			return config, err
		}
	}

	offsetOf := func(service string) int {
		if shared != nil && slices.Contains(shared.Services, service) {
			return shared.Offset
		}

		return tree.Offset
	}

	for service, published := range main {
		if published.First > 0 {
			tree.Ports[service] = published.First + offsetOf(service)
		}

		for _, port := range published.Published {
			moved[port] = offsetOf(service)
		}
	}

	// The port of a database that compose.services publishes is not in
	// the Compose files.
	for service, settings := range config.Compose.Services {
		db, found := config.Databases[settings.Database]

		if !found || db.Remote() || tree.Ports[service] > 0 {
			continue
		}

		if _, port := db.ClientEndpoint(); port > 0 {
			tree.Ports[service] = port + offsetOf(service)
		}
	}

	config.Databases = maps.Clone(config.Databases)

	for _, alias := range slices.Sorted(maps.Keys(config.Databases)) {
		db := config.Databases[alias]

		if db.Remote() {
			continue
		}

		_, port := db.ClientEndpoint()
		offset := tree.Offset

		if service := sharedServiceOf(config, alias, db, port, main); service != "" {
			offset = shared.Offset

			if db.Dialect != "postgres" {
				return config, fmt.Errorf(
					"compose.worktrees.shared names %s, the server of the %s database %s: a database "+
						"for each worktree on a shared server needs PostgreSQL; remove %s from shared",
					service,
					db.Dialect,
					alias,
					service,
				)
			}

			for what, value := range map[string]string{"name": db.Name, "user": db.User} {
				if !sharedIdentifier.MatchString(value) {
					return config, fmt.Errorf(
						"the %s of the database %s, %q, must be of letters, digits, _ and - for a "+
							"database of its own on the shared server %s",
						what, alias, value, service,
					)
				}
			}

			db.Name = SharedDatabaseName(db.Name, name)
			shared.Databases = append(shared.Databases, project.SharedDatabase{
				Alias: alias, Service: service, Name: db.Name, User: db.User,
			})
		}

		moved[port] = offset

		if port+offset > 65535 {
			return config, fmt.Errorf(
				"the database %s would get the port %d in the worktree %s, which is above 65535: "+
					"lower compose.worktrees.portStep, or remove worktrees that are gone with compose prune",
				alias, port+offset, name,
			)
		}

		if db.Proxy != nil && db.Proxy.Local != nil {
			proxy, local := *db.Proxy, *db.Proxy.Local
			local.Port = port + offset
			proxy.Local = &local
			db.Proxy = &proxy
		} else {
			db.Port = port + offset
		}

		config.Databases[alias] = db
	}

	if err := portsOverlap(config, slices.Sorted(maps.Keys(moved))); err != nil {
		return config, err
	}

	config.Links = maps.Clone(config.Links)

	for name, link := range config.Links {
		link.URL = shiftLocalURL(link.URL, moved)
		config.Links[name] = link
	}

	return config, nil
}

// portsOverlap fails when two ports of the stack are as far apart as two
// of its worktrees are: with 3000 and 3100 and a step of 100, the first
// worktree would publish the 3100 of the main checkout. ports are the
// ports of the main checkout, in order.
func portsOverlap(config project.Effective, ports []int) error {
	tree := config.Worktree
	step := config.Compose.PortStep()
	// The worktrees that have a number are that many steps apart at most.
	apart := tree.Instance

	if tree.Shared != nil {
		apart = max(apart, tree.Shared.Instance)
	}

	entries, _ := worktree.Entries(tree.Common)

	for _, entry := range entries {
		apart = max(apart, entry.Instance)
	}

	for index, low := range ports {
		for _, high := range ports[index+1:] {
			if distance := high - low; step > 0 && distance%step == 0 && distance/step <= apart {
				return fmt.Errorf(
					"the ports %d and %d of the stack are %d apart, and each git worktree moves its "+
						"ports by %d: two stacks would use the same port. Set compose.worktrees.portStep "+
						"in %s to a number that the distance between two ports is no multiple of, such as %d",
					low,
					high,
					distance,
					step,
					project.ConfigName,
					freeStep(ports, step),
				)
			}
		}
	}

	return nil
}

// freeStep returns a step above step that no two of ports are a multiple
// of apart.
func freeStep(ports []int, step int) int {
	for _, candidate := range []int{200, 500, 1000, 2000, 5000, 10000} {
		free := candidate > step

		for index, low := range ports {
			for _, high := range ports[index+1:] {
				free = free && (high-low)%candidate != 0
			}
		}

		if free {
			return candidate
		}
	}

	return step*10 + 1
}

// sharedIdentifier is a database or user name that the commands of a
// shared server take without quoting.
var sharedIdentifier = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]*$`)

// sharedServiceOf returns the shared Compose service that runs the server
// of the local database alias, or "": the service whose compose.services
// entry names the database, that is the host of the database, or that
// publishes its port in the main checkout.
func sharedServiceOf(
	config project.Effective,
	alias string,
	db project.Database,
	port int,
	main map[string]compose.ServicePorts,
) string {
	if config.Worktree.Shared == nil || config.Worktree.Stack {
		return ""
	}

	for _, service := range config.Worktree.Shared.Services {
		if config.Compose.Services[service].Database == alias || db.Host == service ||
			slices.Contains(main[service].Published, port) {
			return service
		}
	}

	return ""
}

// SharedDatabaseName returns the name of the database of a worktree on a
// shared server: the name of the database and that of the worktree, in
// what PostgreSQL takes as a name without quotes, of at most 63 bytes.
func SharedDatabaseName(database, worktreeName string) string {
	suffix := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}

		return '_'
	}, strings.ToLower(worktreeName))

	// Two underscores, which the name of a worktree never has: shop of
	// the worktree x-y and shop_x of the worktree y are two names.
	name := database + "__" + suffix

	if len(name) > 63 {
		sum := sha256.Sum256([]byte(name))
		name = name[:56] + "_" + hex.EncodeToString(sum[:])[:6]
	}

	return name
}

// SharedPrepare returns the commands that a worktree runs before its own
// stack starts: they start the shared stack in the background and create
// the databases of the worktree on its servers, unless they exist. It
// returns none for a configuration without a shared stack.
func SharedPrepare(config project.Effective) ([]process.Command, error) {
	shared, ok := SharedConfig(config)

	if !ok {
		return nil, nil
	}

	target, err := ComposeProject(shared)

	if err != nil {
		return nil, err
	}

	variables := ComposeEnvironment(shared)
	request := compose.Request{
		Project: target, Action: "background", Services: config.Worktree.Shared.Services,
		Variables: variables.Shown, Inherited: variables.Inherited,
	}

	commands, err := request.Plan(false)

	if err != nil {
		return nil, err
	}

	for _, database := range config.Worktree.Shared.Databases {
		request.Action, request.Services = "exec", nil
		request.Service = database.Service
		request.Command = []string{"sh", "-c", sharedCreateScript(database)}

		create, err := request.Plan(false)

		if err != nil {
			return nil, err
		}

		create[0].Label = "create the database " + database.Name
		commands = append(commands, create...)
	}

	return commands, nil
}

// sharedConnection are the options that the PostgreSQL programs of the
// server image connect with, inside its container: over TCP, which the
// server only answers once its first start is over, as the user that the
// image created.
const sharedConnection = `-h 127.0.0.1 -U "${POSTGRES_USER:-postgres}"`

// sharedWaitScript waits until the server accepts connections, for a
// minute at most.
const sharedWaitScript = "n=0; until pg_isready -q " + sharedConnection + "; do n=$((n+1)); " +
	`if [ "$n" -gt 120 ]; then echo "the database server did not start" >&2; exit 1; fi; ` +
	"sleep 0.5; done; "

// SharedStartCommand returns the command that starts the containers of
// the shared Compose project, which may be stopped, before a database is
// dropped on one of its servers.
func SharedStartCommand(directory, sharedProject string) process.Command {
	return process.New(directory, "docker", "compose", "--project-name", sharedProject, "start")
}

// sharedCreateScript is the shell script that waits for a shared
// PostgreSQL server and creates the database of a worktree on it, owned by
// the user of database connections when the server has that user.
func sharedCreateScript(database project.SharedDatabase) string {
	psql := "psql " + sharedConnection + " -d postgres -tAc"

	return sharedWaitScript +
		`[ "$(` + psql + ` "select 1 from pg_database where datname = '` + database.Name + `'")" = 1 ] && exit 0; ` +
		`if [ "$(` + psql + ` "select 1 from pg_roles where rolname = '` + database.User + `'")" = 1 ]; ` +
		"then createdb " + sharedConnection + " -O '" + database.User + "' '" + database.Name + "'; " +
		"else createdb " + sharedConnection + " '" + database.Name + "'; fi"
}

// SharedDropCommand returns the command that drops the database name on
// the server service of the shared Compose project, with its connections.
func SharedDropCommand(directory, sharedProject, service, name string) process.Command {
	command := process.New(
		directory, "docker", "compose", "--project-name", sharedProject, "exec", "-T", service,
		"sh", "-c", sharedWaitScript+"dropdb --if-exists --force "+sharedConnection+" '"+name+"'",
	)
	command.Label = "drop the database " + name

	return command
}

// WorktreeBase returns the Compose project name of the main checkout, as
// the names of the worktree stacks start with it: compose.projectName, the
// name of the project or the directory of the main checkout.
func WorktreeBase(config project.Effective, tree worktree.Tree) string {
	base := config.Compose.ProjectName

	if config.Worktree != nil {
		base = config.Worktree.MainProject
	}

	for _, candidate := range []string{config.Name, filepath.Base(tree.Main())} {
		if base == "" && candidate != "" && candidate != "." {
			base = worktree.Name(candidate, func(string) bool { return false })
		}
	}

	return cmp.Or(base, "taito")
}

// WorktreeProject returns the Compose project name of the worktree name:
// that of the main checkout and the name of the worktree.
func WorktreeProject(config project.Effective, tree worktree.Tree, name string) string {
	return WorktreeBase(config, tree) + "-" + name
}

// worktreePorts returns the ports of the services of the Compose files
// read, moved for the worktree of config.
func worktreePorts(
	config project.Effective,
	read []compose.File,
) (map[string]compose.ServicePorts, error) {
	return shiftedPorts(config, read, config.Worktree.Offset)
}

// shiftedPorts returns the ports of the services of the Compose files
// read, with offset added to each published port.
func shiftedPorts(
	config project.Effective,
	read []compose.File,
	offset int,
) (map[string]compose.ServicePorts, error) {
	values := config.ProjectValues("")
	dotEnv := dotEnvValues(config.Directory)

	ports, err := compose.Shifted(read, offset, func(name string) (string, bool) {
		// The ports of the worktree are not read from themselves.
		if strings.HasPrefix(name, taitoPortPrefix) {
			return "", false
		}

		if value, set := values[name]; set {
			return value, true
		}

		if value, set := os.LookupEnv(name); set {
			return value, true
		}

		value, set := dotEnv[name]

		return value, set
	})

	if err != nil {
		return nil, fmt.Errorf(
			"the Compose files cannot run next to the stack of another git worktree:\n- %s\n"+
				"To run this worktree with the names and ports of the main checkout instead, "+
				"set compose.worktrees.enabled to false in %s",
			strings.ReplaceAll(err.Error(), "\n", "\n- "), project.ConfigName,
		)
	}

	return ports, nil
}

// dotEnvValues reads the .env file of directory, which Docker Compose
// interpolates the Compose files with.
func dotEnvValues(directory string) map[string]string {
	values := map[string]string{}
	data, err := os.ReadFile(filepath.Join(directory, ".env"))

	if err != nil {
		return values
	}

	for line := range strings.Lines(string(data)) {
		line = strings.TrimPrefix(strings.TrimSpace(line), "export ")
		key, value, assigned := strings.Cut(line, "=")

		if assigned && !strings.HasPrefix(line, "#") {
			values[strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"'`)
		}
	}

	return values
}

// shiftLocalURL moves the port of a URL of this computer by what moved
// holds for the port. Any other URL is returned as it is.
func shiftLocalURL(text string, moved map[int]int) string {
	address, err := url.Parse(text)

	if err != nil || address.Port() == "" {
		return text
	}

	host := address.Hostname()

	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return text
	}

	port, err := strconv.Atoi(address.Port())

	if err != nil || moved[port] == 0 {
		return text
	}

	address.Host = net.JoinHostPort(host, strconv.Itoa(port+moved[port]))

	return address.String()
}

// WorktreeNames returns the names that --worktree takes in the repository
// of tree, sorted: main, and the names of the linked worktrees that have a
// stack or a directory.
func WorktreeNames(tree worktree.Tree) []string {
	names := []string{worktree.MainName}
	entries, _ := worktree.Entries(tree.Common)

	for _, entry := range entries {
		if !entry.Shared {
			names = append(names, entry.Name)
		}
	}

	for _, root := range worktree.Linked(tree.Common) {
		if !slices.ContainsFunc(
			entries,
			func(entry worktree.Entry) bool { return entry.Path == root },
		) {
			names = append(names, filepath.Base(root))
		}
	}

	slices.Sort(names)

	return slices.Compact(names)
}
