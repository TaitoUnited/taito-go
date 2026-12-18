package compose

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// OverrideTag is the YAML tag of Docker Compose 2.24 and later that makes
// a value of a later file replace that of the earlier files, where Compose
// would otherwise add to it.
const OverrideTag = "!override"

// resetTag is the tag of Docker Compose that removes a value.
const resetTag = "!reset"

// ServicePorts are the ports of a service of the Compose files with their
// published ports moved, as Shifted returns them.
type ServicePorts struct {
	// Entries are the ports of the service, every one of them, as the
	// Compose files write them and with the published port moved.
	Entries []*yaml.Node
	// Published are the published ports before the move, and First the
	// first of them after it, or 0 when the service publishes none at a
	// fixed port.
	Published []int
	First     int
}

// Shifted reads the ports of the services of the Compose files, in the
// order that Docker Compose merges the files, and adds offset to each
// published port. lookup returns the value of a variable that a port
// reads, as Docker Compose would interpolate it. A port that Compose
// chooses by itself stays as it is. It fails for a published port that is
// not a number once its variables are replaced, and for a service with a
// container_name, which two stacks cannot both have.
func Shifted(
	files []File,
	offset int,
	lookup func(name string) (string, bool),
) (map[string]ServicePorts, error) {
	result := map[string]ServicePorts{}

	var problems []error

	for _, file := range files {
		roots, err := Documents(file.Data)

		if err != nil {
			return nil, fmt.Errorf("read the Compose file %s: %w", file.Name, err)
		}

		for _, root := range roots {
			services := child(root, "services")

			if services == nil || services.Kind != yaml.MappingNode {
				continue
			}

			for index := 0; index+1 < len(services.Content); index += 2 {
				name, service := services.Content[index].Value, services.Content[index+1]

				if fixed := child(service, "container_name"); fixed != nil {
					problems = append(problems, fmt.Errorf(
						"%s: the service %s sets container_name, which only one stack on this computer can "+
							"have: remove it, so that Docker Compose names the container after the project",
						file.Name,
						name,
					))
				}

				ports := resolved(child(service, "ports"))

				if ports == nil {
					continue
				}

				merged := result[name]

				// A tag of Compose replaces what the earlier files set.
				if ports.Tag == OverrideTag || ports.Tag == resetTag {
					merged = ServicePorts{}
				}

				if ports.Kind == yaml.SequenceNode && ports.Tag != resetTag {
					for _, entry := range ports.Content {
						moved, published, last, err := shiftPort(resolved(entry), offset, lookup)

						if err != nil {
							problems = append(problems, fmt.Errorf(
								"%s: the service %s: %w", file.Name, name, err,
							))

							continue
						}

						if slices.ContainsFunc(merged.Entries, func(other *yaml.Node) bool {
							return same(other, moved)
						}) {
							continue
						}

						merged.Entries = append(merged.Entries, moved)

						if published > 0 {
							// Every port of a range is published.
							for port := published; port <= last && port < published+maxRange; port++ {
								merged.Published = append(merged.Published, port)
							}

							merged.First = cmpOr(merged.First, published+offset)
						}
					}
				}

				result[name] = merged
			}
		}
	}

	maps.DeleteFunc(
		result,
		func(_ string, ports ServicePorts) bool { return len(ports.Entries) == 0 },
	)

	return result, errors.Join(problems...)
}

// maxRange is the longest range of published ports whose every port is
// listed.
const maxRange = 1000

// resolved returns the node that an alias of YAML stands for, or the node
// itself.
func resolved(node *yaml.Node) *yaml.Node {
	for node != nil && node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}

	return node
}

func cmpOr(first, second int) int {
	if first != 0 {
		return first
	}

	return second
}

// same tells whether two port entries are written the same.
func same(a, b *yaml.Node) bool {
	first, errA := yaml.Marshal(a)
	second, errB := yaml.Marshal(b)

	return errA == nil && errB == nil && string(first) == string(second)
}

// child returns the value of key in a mapping, or nil.
func child(mapping *yaml.Node, key string) *yaml.Node {
	mapping = resolved(mapping)

	if mapping == nil || mapping.Kind != yaml.MappingNode {
		return nil
	}

	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value == key {
			return mapping.Content[index+1]
		}
	}

	// A merge key of YAML gives the mapping the keys of others, which its
	// own keys win over: "<<: *base", or a list of them.
	for index := 0; index+1 < len(mapping.Content); index += 2 {
		if mapping.Content[index].Value != "<<" {
			continue
		}

		merged := resolved(mapping.Content[index+1])

		if merged == nil {
			continue
		}

		sources := []*yaml.Node{merged}

		if merged.Kind == yaml.SequenceNode {
			sources = merged.Content
		}

		for _, source := range sources {
			if found := child(resolved(source), key); found != nil {
				return found
			}
		}
	}

	return nil
}

// quoted is a string of a port entry. Quotes keep every YAML reader from
// taking 3000:3000 for a number.
func quoted(value string) *yaml.Node {
	return &yaml.Node{
		Kind: yaml.ScalarNode, Tag: "!!str", Value: value, Style: yaml.DoubleQuotedStyle,
	}
}

// shiftPort returns a port entry with offset added to its published port,
// and the first and the last published port before that, or 0 for an
// entry without a fixed one.
func shiftPort(
	entry *yaml.Node,
	offset int,
	lookup func(string) (string, bool),
) (*yaml.Node, int, int, error) {
	switch entry.Kind {
	case yaml.ScalarNode:
		text, first, last, err := shiftShort(entry.Value, offset, lookup)

		return quoted(text), first, last, err
	case yaml.MappingNode:
		moved := &yaml.Node{Kind: yaml.MappingNode}

		var first, last int

		for index := 0; index+1 < len(entry.Content); index += 2 {
			key, value := entry.Content[index], resolved(entry.Content[index+1])

			if key.Value == "published" && value.Kind == yaml.ScalarNode {
				text, low, high, err := shiftPublished(value.Value, offset, lookup)

				if err != nil {
					return nil, 0, 0, err
				}

				first, last, value = low, high, quoted(text)
			}

			moved.Content = append(moved.Content, key, value)
		}

		return moved, first, last, nil
	}

	return nil, 0, 0, errors.New("a port that is neither a text nor a mapping")
}

// shiftShort moves the published port of the short form
// [HOST:][PUBLISHED:]TARGET[/PROTOCOL].
func shiftShort(
	text string,
	offset int,
	lookup func(string) (string, bool),
) (string, int, int, error) {
	host, rest := "", text

	// An IPv6 address is in brackets, and has colons of its own.
	if strings.HasPrefix(text, "[") {
		if end := strings.Index(text, "]:"); end > 0 {
			host, rest = text[:end+2], text[end+2:]
		}
	}

	parts := PortParts(rest)

	if len(parts) < 2 || len(parts) > 3 || len(parts) == 3 && host != "" {
		// TARGET alone: Compose publishes it at a port that is free.
		return text, 0, 0, nil
	}

	index := len(parts) - 2

	if parts[index] == "" {
		return text, 0, 0, nil
	}

	moved, first, last, err := shiftPublished(parts[index], offset, lookup)

	if err != nil {
		return "", 0, 0, err
	}

	parts[index] = moved

	return host + strings.Join(parts, ":"), first, last, nil
}

// reference matches a published port that is one variable: $NAME,
// ${NAME}, or ${NAME:-default} and ${NAME-default}.
var reference = regexp.MustCompile(
	`^\$(?:([A-Za-z_][A-Za-z0-9_]*)|\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?-)([^}]*))?\})$`,
)

// shiftPublished adds offset to a published port, or to both ends of a
// range of ports, and returns the first and the last port before that.
func shiftPublished(
	text string,
	offset int,
	lookup func(string) (string, bool),
) (string, int, int, error) {
	value := text

	if match := reference.FindStringSubmatch(text); match != nil {
		name := match[1] + match[2]
		found, set := lookup(name)

		switch {
		case set && (found != "" || match[3] != ":-"):
			value = found
		case match[3] != "":
			value = match[4]
		default:
			return "", 0, 0, fmt.Errorf(
				"the published port %s has no value: set the variable %s, or give it a default as in ${%s:-3000}",
				text,
				name,
				name,
			)
		}
	}

	low, high, isRange := strings.Cut(value, "-")
	first, err := strconv.Atoi(low)

	if err != nil || first < 1 {
		return "", 0, 0, fmt.Errorf(
			"the published port %s is not a number, so it cannot get a port of its own in a worktree: "+
				"write a number, or one variable with a number as in ${WEB_PORT:-3000}",
			text,
		)
	}

	last := first

	if isRange {
		if last, err = strconv.Atoi(high); err != nil || last < first {
			return "", 0, 0, fmt.Errorf("the published ports %s are not a range of numbers", text)
		}
	}

	moved := strconv.Itoa(first + offset)

	if isRange {
		moved += "-" + strconv.Itoa(last+offset)
	}

	if last+offset > 65535 {
		return "", 0, 0, fmt.Errorf(
			"the published port %s would be %s in this worktree, which is above 65535: "+
				"lower compose.worktrees.portStep, or remove worktrees that are gone with compose prune",
			text, moved,
		)
	}

	return moved, first, last, nil
}

// ServiceNetwork tells how a service of the Compose files is connected.
type ServiceNetwork struct {
	// Mode tells that the service sets network_mode, and joins no network.
	Mode bool
	// Named tells that the service names its networks, and is not on the
	// default network unless it names it.
	Named bool
}

// ServiceNetworks returns every service of the Compose files with how it
// is connected, in the order that Docker Compose merges the files.
func ServiceNetworks(files []File) (map[string]ServiceNetwork, error) {
	result := map[string]ServiceNetwork{}

	for _, file := range files {
		roots, err := Documents(file.Data)

		if err != nil {
			return nil, fmt.Errorf("read the Compose file %s: %w", file.Name, err)
		}

		for _, root := range roots {
			services := child(root, "services")

			if services == nil || services.Kind != yaml.MappingNode {
				continue
			}

			for index := 0; index+1 < len(services.Content); index += 2 {
				name, service := services.Content[index].Value, services.Content[index+1]
				network := result[name]

				if mode := child(service, "network_mode"); mode != nil {
					network.Mode = mode.Tag != resetTag
				}

				if networks := child(service, "networks"); networks != nil {
					network.Named = networks.Tag != resetTag && len(networks.Content) > 0
				}

				result[name] = network
			}
		}
	}

	return result, nil
}
