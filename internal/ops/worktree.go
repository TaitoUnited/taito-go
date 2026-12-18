package ops

import (
	"cmp"
	"fmt"
	"maps"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/compose"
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

// ApplyWorktree returns config as the linked worktree entry of tree runs
// it: with a Compose project name of its own, and with the published
// ports, the ports of the local databases and the local links moved by the
// number of the worktree times compose.worktrees.portStep. The Compose
// files are not changed: ComposeGenerated replaces their ports.
func ApplyWorktree(
	config project.Effective,
	tree worktree.Tree,
	entry worktree.Entry,
) (project.Effective, error) {
	if !WorktreeApplies(config) || !tree.Linked || entry.Instance < 1 {
		return config, nil
	}

	offset := entry.Instance * config.Compose.PortStep()
	stack := *config.Compose
	stack.ProjectName = WorktreeProject(config, tree, entry.Name)
	config.Worktree = &project.Worktree{
		Instance: entry.Instance, Name: entry.Name, Root: tree.Root, Common: tree.Common,
		MainProject: config.Compose.ProjectName,
		Offset:      offset, Ports: map[string]int{},
	}
	config.Compose = &stack

	// moved are the ports of this computer that the stack uses in the main
	// checkout.
	moved := map[int]bool{}
	config.Databases = maps.Clone(config.Databases)

	for name, db := range config.Databases {
		if db.Remote() {
			continue
		}

		_, port := db.ClientEndpoint()
		moved[port] = true

		if port+offset > 65535 {
			return config, fmt.Errorf(
				"the database %s would get the port %d in the worktree %s, which is above 65535: "+
					"lower compose.worktrees.portStep, or remove worktrees that are gone with compose prune",
				name, port+offset, entry.Name,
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

		config.Databases[name] = db
	}

	// Without the Compose files by name there are no ports to read:
	// ComposeGenerated says so when a compose command runs.
	if _, read, err := composeFiles(config, ""); err == nil {
		ports, err := worktreePorts(config, read)

		if err != nil {
			return config, err
		}

		for service, published := range ports {
			if published.First > 0 {
				config.Worktree.Ports[service] = published.First
			}

			for _, port := range published.Published {
				moved[port] = true
			}
		}
	}

	config.Links = maps.Clone(config.Links)

	for name, link := range config.Links {
		link.URL = shiftLocalURL(link.URL, offset, moved)
		config.Links[name] = link
	}

	return config, nil
}

// WorktreeProject returns the Compose project name of the worktree name:
// that of the main checkout, which is compose.projectName, the name of the
// project or the directory of the main checkout, and the name of the
// worktree.
func WorktreeProject(config project.Effective, tree worktree.Tree, name string) string {
	base := config.Compose.ProjectName

	for _, candidate := range []string{config.Name, filepath.Base(tree.Main())} {
		if base == "" && candidate != "" && candidate != "." {
			base = worktree.Name(candidate, func(string) bool { return false })
		}
	}

	base = cmp.Or(base, "taito")

	// A worktree directory is often named after the project.
	return base + "-" + cmp.Or(strings.TrimPrefix(name, base+"-"), name)
}

// worktreePorts returns the ports of the services of the Compose files
// read, moved for the worktree of config.
func worktreePorts(
	config project.Effective,
	read []compose.File,
) (map[string]compose.ServicePorts, error) {
	values := config.ProjectValues("")
	dotEnv := dotEnvValues(config.Directory)

	ports, err := compose.Shifted(read, config.Worktree.Offset, func(name string) (string, bool) {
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

// shiftLocalURL adds offset to the port of a URL of this computer whose
// port is one of ports. Any other URL is returned as it is.
func shiftLocalURL(text string, offset int, ports map[int]bool) string {
	address, err := url.Parse(text)

	if err != nil || address.Port() == "" {
		return text
	}

	host := address.Hostname()

	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return text
	}

	port, err := strconv.Atoi(address.Port())

	if err != nil || !ports[port] {
		return text
	}

	address.Host = net.JoinHostPort(host, strconv.Itoa(port+offset))

	return address.String()
}

// WorktreeNames returns the names that --worktree takes in the repository
// of tree, sorted: main, and the names of the linked worktrees that have a
// stack or a directory.
func WorktreeNames(tree worktree.Tree) []string {
	names := []string{worktree.MainName}
	entries, _ := worktree.Entries(tree.Common)

	for _, entry := range entries {
		names = append(names, entry.Name)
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
