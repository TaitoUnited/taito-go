package address

import (
	"fmt"
	"io"
	"regexp"
	"strings"
)

var legacyCommandWord = regexp.MustCompile(`^[a-zA-Z][0-9a-zA-Z:-]+$`)

const legacyContinuations = " continue between to from "

const legacyEndWords = " add apply auth authenticate cancel change check clean connect continue copy copyquick quickcopy crawl create deploy develop destroy dump empty export forward generate get install import invalidate kill lint list ls manage merge migrate mount pause prepare publish rebase recreate restore revert rotate run save scan set show start stop subscribe sync synchronize tag untag update upgrade verify wait between to from autocomplete conventions descriptions doctor diff down info log logs maintenance pr proxy readme revisions shell status trouble unit version "

// writeFields writes each field followed by a NUL byte.
func writeFields(out io.Writer, fields []string) error {
	var text strings.Builder

	for _, field := range fields {
		text.WriteString(field + "\x00")
	}

	_, err := io.WriteString(out, text.String())

	return err
}

func Normalize(args []string) []string {
	if len(args) > 0 && strings.Contains(args[0], "-") {
		return args
	}

	end := 0

	for i, word := range args {
		if !legacyCommandWord.MatchString(word) {
			break
		}

		end = i + 1
		next := ""

		if end < len(args) {
			next, _, _ = strings.Cut(args[end], ":")
		}

		if strings.Contains(word, ":") ||
			strings.Contains(legacyEndWords, " "+word+" ") &&
				!strings.Contains(legacyContinuations, " "+next+" ") {
			break
		}
	}

	return append([]string{strings.Join(args[:end], "-")}, args[end:]...)
}

type Invocation struct {
	Words       []string
	Address     string
	Name        string
	Environment string
	Destination string
	Target      string
	Help        bool
}

// Resolve interprets the legacy address independently of project configuration.
// The compatibility configuration can still map a requested environment to the
// resource environment used by its hooks, such as pr-17 to dev.
func Resolve(args []string) Invocation {
	words := Normalize(args)
	invocation := Invocation{Words: words}
	invocation.Address = strings.ToLower(words[0])

	address := strings.TrimSuffix(invocation.Address, ":")

	for part := range strings.SplitSeq(address, ":") {
		switch {
		case invocation.Name == "":
			invocation.Name = part
		case environmentWord(part) && invocation.Environment == "":
			invocation.Environment = part
		case environmentWord(part) && invocation.Destination == "":
			invocation.Destination = part
		default:
			invocation.Target = part
		}
	}

	if invocation.Name == "secret-update" {
		invocation.Name = "secret-rotate"
	}

	if invocation.Environment == "" {
		invocation.Environment = "local"
	}

	if invocation.Environment == "master" {
		invocation.Environment = "prod"
	}

	if invocation.Destination == "master" {
		invocation.Destination = "prod"
	}

	invocation.Help = len(words) > 1 && (words[1] == "--help" || words[1] == "-h")

	return invocation
}

func environmentWord(word string) bool {
	base, _, _ := strings.Cut(word, "-")

	switch base {
	case "zone",
		"local",
		"demo",
		"dev",
		"test",
		"uat",
		"qa",
		"cert",
		"audit",
		"stag",
		"staging",
		"cana",
		"canary",
		"prod",
		"master":
		return true
	case "pr", "feat":
		return base != word
	default:
		return false
	}
}

func WriteResolved(out io.Writer, args []string) error {
	invocation := Resolve(args)
	fields := []string{
		invocation.Address,
		invocation.Name,
		invocation.Environment,
		invocation.Destination,
		invocation.Target,
		fmt.Sprint(invocation.Help),
	}

	return writeFields(out, append(fields, invocation.Words...))
}
