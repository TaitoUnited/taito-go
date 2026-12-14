package project

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
)

// Link is a URL of the project that `taito-go links` lists and `taito-go open` opens.
type Link struct {
	// URL is an absolute HTTP or HTTPS URL without user information.
	URL string `yaml:"url" json:"url" schema:"required,format=uri"`
	// Description is shown next to the URL by `taito-go links`.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Label names the link in the output of the link commands of the
	// Taito CLI 1.x compatibility runtime instead of its name. The Go
	// commands do not use it.
	Label string `yaml:"label,omitempty" json:"label,omitempty" schema:"pattern=label"`
	// EnvSuffix is how the help and completion of the Taito CLI 1.x
	// compatibility runtime list the link: `optional` as `NAME[:ENV]`,
	// `required` as `NAME:ENV` (not for local), and without it as `NAME`.
	// With `required`, `taito-go open` needs `--env` with an environment
	// other than local, which has no URL for the link.
	EnvSuffix string `yaml:"envSuffix,omitempty" json:"envSuffix,omitempty" schema:"enum=optional|required"`
}

// linkSuffixes are the markers of link_urls entries by envSuffix.
var linkSuffixes = map[string]string{"": "", "optional": "[:ENV]", "required": ":ENV"}

func validateLinks(links map[string]Link, legacy bool) error {
	var problems []error

	for _, name := range slices.Sorted(maps.Keys(links)) {
		link := links[name]

		if !ValidName(name) {
			problems = append(
				problems,
				entry(fmt.Errorf("invalid link name %q", name), "links", name),
			)
		}

		address, err := url.Parse(link.URL)

		if err != nil || address.Hostname() == "" || address.User != nil ||
			strings.ContainsFunc(link.URL, isSpace) ||
			(address.Scheme != "https" && address.Scheme != "http") {
			problem := errors.New("use an absolute HTTP or HTTPS URL without user information")
			problems = append(problems, entry(problem, "links", name, "url"))
		}

		if _, found := linkSuffixes[link.EnvSuffix]; !found {
			problem := errors.New("set envSuffix to optional or required")
			problems = append(problems, entry(problem, "links", name, "envSuffix"))
		}

		if strings.ContainsFunc(link.Label, isSpace) || strings.ContainsAny(link.Label, "*=#") {
			problem := errors.New("use a label without whitespace, *, = or #")
			problems = append(problems, entry(problem, "links", name, "label"))
		}

		// link_urls separates its entries with *.
		if legacy && strings.Contains(link.URL+link.Description, "*") {
			problem := errors.New(
				"the URL and description of a link cannot contain * with a legacy block",
			)
			problems = append(problems, entry(problem, "links", name))
		}
	}

	return errors.Join(problems...)
}

func isSpace(r rune) bool { return strings.ContainsRune(" \t\n\v\f\r", r) }

// LinkEntry is an entry of link_global_urls or link_urls:
// `* NAME[:ENV][#LABEL]=URL Description`.
type LinkEntry struct {
	// Prototype is NAME[:ENV], as the help shows it.
	Prototype string
	// Label is LABEL, or the prototype without one.
	Label       string
	URL         string
	Description string
}

// Command is the name of the open and link commands of the link.
func (entry LinkEntry) Command() string {
	name := entry.Prototype

	if index := strings.LastIndex(name, ":"); index >= 0 {
		name = name[:index]
	}

	if index := strings.LastIndex(name, "["); index >= 0 {
		name = name[:index]
	}

	return name
}

// ParseLinkURLs reads the entries of link_urls as the Bash runtime does:
// line by line, an entry after each *, words separated by whitespace.
func ParseLinkURLs(text string) []LinkEntry {
	var entries []LinkEntry

	for line := range strings.Lines(text) {
		for item := range strings.SplitSeq(strings.TrimSuffix(line, "\n"), "*") {
			words := strings.Fields(item)

			if len(words) == 0 {
				continue
			}

			prefix, address, _ := strings.Cut(words[0], "=")
			prototype, label := prefix, prefix

			if index := strings.LastIndex(prefix, "#"); index >= 0 {
				prototype, label = prefix[:index], prefix[index+1:]
			}

			entries = append(
				entries,
				LinkEntry{
					Prototype:   prototype,
					Label:       label,
					URL:         address,
					Description: strings.Join(words[1:], " "),
				},
			)
		}
	}

	return entries
}

// linkURLs writes links as link_urls, an entry a line in name order. It
// leaves out a link whose URL or description contains *, which separates
// the entries: validation rejects one only with a legacy section.
func linkURLs(links map[string]Link) string {
	lines := make([]string, 0, len(links))

	for _, name := range slices.Sorted(maps.Keys(links)) {
		link := links[name]

		if strings.Contains(link.URL+link.Description, "*") {
			continue
		}

		line := "* " + name + linkSuffixes[link.EnvSuffix]

		if link.Label != "" {
			line += "#" + link.Label
		}

		line += "=" + link.URL

		if description := strings.Join(strings.Fields(link.Description), " "); description != "" {
			line += " " + description
		}

		lines = append(lines, line)
	}

	return strings.Join(lines, "\n")
}

// linksFromURLs converts the entries of link_urls to links, or explains
// why they do not convert.
func linksFromURLs(text string) (map[string]Link, string) {
	entries := ParseLinkURLs(text)
	links := make(map[string]Link, len(entries))

	for _, entry := range entries {
		name := entry.Command()
		marker := strings.TrimPrefix(entry.Prototype, name)
		suffix, known := "", false

		for key, value := range linkSuffixes {
			if value == marker {
				suffix, known = key, true
			}
		}

		link := Link{URL: entry.URL, Description: entry.Description, EnvSuffix: suffix}

		if entry.Label != entry.Prototype {
			link.Label = entry.Label
		}

		switch _, seen := links[name]; {
		case seen:
			return nil, fmt.Sprintf("more than one entry is named %s", name)
		case !known:
			return nil, fmt.Sprintf(
				"the name %s is not NAME, NAME[:ENV] or NAME:ENV",
				entry.Prototype,
			)
		case validateLinks(map[string]Link{name: link}, true) != nil:
			return nil, fmt.Sprintf(
				"the entry %s is not a link of taito.yaml (a name and an HTTP or HTTPS URL)",
				entry.Prototype,
			)
		}

		links[name] = link
	}

	if len(links) == 0 {
		return nil, "it has no entries"
	}

	return links, ""
}

// SameLinkURLs reports whether two link_urls values have the same entries
// in any order, which is all that their readers tell apart.
func SameLinkURLs(a, b string) bool {
	sorted := func(text string) []LinkEntry {
		return slices.SortedFunc(slices.Values(ParseLinkURLs(text)), func(x, y LinkEntry) int {
			return cmp.Compare(x.Prototype+"\x00"+x.Label, y.Prototype+"\x00"+y.Label)
		})
	}

	return slices.Equal(sorted(a), sorted(b))
}
