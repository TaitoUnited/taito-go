package project

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/process"
)

// Use is a place where a project file reads a setting or runs a command.
type Use struct {
	// File is the file, as a slash-separated path relative to the project.
	File string
	// Line is the number of the line, from 1.
	Line int
	// Text is the line without the white space around it.
	Text string
}

// fileKind tells what the migration can do with a project file.
type fileKind int

const (
	// kindOther is a file that the migration reads but never edits, such
	// as source code.
	kindOther fileKind = iota
	// kindCompose is a Docker Compose file.
	kindCompose
	// kindValues is a YAML file under scripts, such as the values that the
	// Bash version rendered for Terraform and Helm: scripts/terraform*.yaml
	// and scripts/helm*.yaml.
	kindValues
	// kindShell is a shell script.
	kindShell
	// kindPackage is a package.json.
	kindPackage
	// kindWorkflow is a workflow or an action of GitHub Actions.
	kindWorkflow
	// kindTerraform is a Terraform file.
	kindTerraform
	// kindProse is documentation, which names commands but reads nothing.
	kindProse
)

var (
	composeFileName = regexp.MustCompile(`^(?:docker-)?compose[-.A-Za-z0-9_]*\.ya?ml$`)
	// valuesFileName is a YAML file under scripts, other than the
	// configuration of the Bash version in scripts/taito.
	valuesFileName = regexp.MustCompile(`^scripts/(?:[^/]+/)*[^/]+\.ya?ml$`)
	// reference is a ${name...} or $name reference of a shell or of
	// Docker Compose. The $$ of Compose, an escaped $, is not one.
	reference = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)`)
	// bashCall is the taito command of the Bash version where a shell
	// reads a command: at the start of a line or a string, after an
	// operator or a keyword.
	bashCall = commandCall("taito")
	// goCall is the command of the Go version where a shell reads a
	// command, as the migration writes it.
	goCall = commandCall(cliname.Command)
	// proseCall is the taito command in documentation: in code, or at the
	// start of a line of a code block.
	proseCall = regexp.MustCompile("(?:`|^\\s*\\$?\\s*)taito\\s+[a-z-]")
)

// commandCall matches the command name where a shell reads a command: at
// the start of a line or a string, after an operator or a keyword, and
// after the variables that env or the shell sets for the command, as in
// env taito_mode=ci taito.
func commandCall(name string) *regexp.Regexp {
	return regexp.MustCompile(
		`(?:^|&&|\|\||[;|(]|\bthen|\bdo|\belse|\bexec|\brun:|: "|^\s*- |\$\()\s*` +
			`(?:env\s+)?(?:[A-Za-z_][A-Za-z0-9_]*=[^\s;&|()]*\s+)*(` + regexp.QuoteMeta(name) +
			`)(?:\s+|$)`,
	)
}

// classify returns the kind of a project file by its path and content.
func classify(file string, data []byte) fileKind {
	name := path.Base(file)

	switch {
	case slices.Contains(proseExtensions, strings.ToLower(path.Ext(name))) ||
		slices.Contains(proseNames, strings.ToUpper(name)):
		return kindProse
	case composeFileName.MatchString(name):
		return kindCompose
	case valuesFileName.MatchString(file) && !strings.HasPrefix(file, "scripts/taito/"):
		return kindValues
	case name == "package.json":
		return kindPackage
	case strings.HasPrefix(file, ".github/") &&
		(strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")):
		return kindWorkflow
	case path.Ext(name) == ".tf":
		return kindTerraform
	case shellScript(name, data):
		return kindShell
	}

	return kindOther
}

// runsCommands tells whether a file of the kind runs commands in a shell.
func (kind fileKind) runsCommands() bool {
	return kind == kindShell || kind == kindPackage || kind == kindWorkflow
}

// scannedFile is a project file that the migration read.
type scannedFile struct {
	kind  fileKind
	lines []string
	// comment tells which lines are comments.
	comment []bool
	// untracked tells that Git does not track the file.
	untracked bool
}

// projectUsage is what the project files read and run, for the variables
// that the migration writes, the edits that it makes and its checklist.
type projectUsage struct {
	directory string
	files     map[string]*scannedFile
	// bash are the files of the configuration of the Bash version that Git
	// lists, which the migration replaces.
	bash []string
	// words are the lines that name a word, by word, outside comments and
	// documentation.
	words map[string][]Use
	// references are the lines of the files whose references the
	// migration renames that refer to a name as ${name} or $name, by
	// name, comments included.
	references map[string][]Use
	// calls are the lines that run the taito command of the Bash version.
	calls []Use
	// prose are the lines of documentation that show the taito command.
	prose []Use
}

// generatedFiles are files that tools write, which name settings but are
// never edited by hand, and the files of the migration itself.
var generatedFiles = []string{
	"package-lock.json", "npm-shrinkwrap.json", "yarn.lock", "pnpm-lock.yaml",
	".terraform.lock.hcl", "terraform-merged.json.tmp",
}

// bashConfigFile tells whether a file belongs to the configuration of the
// Bash version, which the migration replaces: taito-config.sh and the
// other taito-*.sh files of the project root, the files of scripts/taito,
// and the rendered backend settings of Terraform modules.
func bashConfigFile(file string) bool {
	name := path.Base(file)

	switch {
	case !strings.Contains(file, "/") && strings.HasPrefix(name, "taito-") &&
		strings.HasSuffix(name, ".sh"):
		return true
	case strings.HasPrefix(file, "scripts/taito/"):
		return true
	case name == "backend.tfvars" && strings.HasPrefix(file, "scripts/terraform/"):
		return true
	}

	return false
}

// scanUsage reads the project files under directory, other than the
// configuration of the Bash version, the files of skip (the sourced
// configuration), dependencies, generated, binary and large files, and
// collects the lines that name one of names or refer to any name. In a Git
// repository the files are those that Git lists, see projectFiles.
func scanUsage(
	ctx context.Context,
	runner process.Runner,
	directory string,
	skip map[string]bool,
	names func(string) bool,
) projectUsage {
	usage := projectUsage{
		directory:  directory,
		files:      map[string]*scannedFile{},
		words:      map[string][]Use{},
		references: map[string][]Use{},
	}
	root, err := os.OpenRoot(directory)

	if err != nil {
		return usage
	}

	defer root.Close()

	files := root.FS()
	listed, untracked := projectFiles(ctx, runner, directory, files)

	for _, file := range listed {
		name := path.Base(file)

		if bashConfigFile(file) {
			usage.bash = append(usage.bash, file)
			continue
		}

		if name == ConfigName || strings.HasPrefix(name, ConfigName+".") ||
			name == UserOverridesName ||
			slices.Contains(generatedFiles, name) ||
			strings.HasPrefix(file, ".taito/") ||
			skip[filepath.Join(directory, filepath.FromSlash(file))] {
			continue
		}

		usage.scan(files, file, untracked[file], names)
	}

	return usage
}

// scan adds the uses of a project file.
func (usage *projectUsage) scan(files fs.FS, file string, untracked bool, names func(string) bool) {
	info, err := fs.Lstat(files, file)

	if err != nil || !info.Mode().IsRegular() || info.Size() > maxProjectFile {
		return
	}

	data, err := fs.ReadFile(files, file)

	if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 ||
		!readerContent(file, data) {
		return
	}

	scanned := &scannedFile{kind: classify(file, data), untracked: untracked}
	prefixes := lineComments[strings.ToLower(path.Ext(file))]

	if scanned.kind == kindShell {
		prefixes = []string{"#"}
	}

	scanned.lines = strings.SplitAfter(string(data), "\n")
	scanned.comment = make([]bool, len(scanned.lines))
	usage.files[file] = scanned

	// The variables that a shell script sets itself are not settings.
	own := map[string]bool{}

	if scanned.kind == kindShell {
		own = assignedNames(scanned.lines)
	}

	for index, line := range scanned.lines {
		trimmed := strings.TrimSpace(line)
		use := Use{File: file, Line: index + 1, Text: trimmed}

		if scanned.kind == kindProse {
			if proseCall.MatchString(line) {
				usage.prose = append(usage.prose, use)
			}

			continue
		}

		scanned.comment[index] = slices.ContainsFunc(prefixes, func(prefix string) bool {
			return strings.HasPrefix(trimmed, prefix)
		})

		if scanned.kind.renamesReferences() {
			seen := map[string]bool{}

			for _, match := range reference.FindAllStringSubmatchIndex(line, -1) {
				name := line[match[2]:match[3]]

				if !seen[name] && !own[name] && !escapedReference(line, match[0]) {
					seen[name] = true
					usage.references[name] = append(usage.references[name], use)
				}
			}
		}

		if scanned.comment[index] {
			continue
		}

		seen := map[string]bool{}

		for _, word := range projectWord.FindAllString(line, -1) {
			if !seen[word] && names(word) {
				seen[word] = true
				usage.words[word] = append(usage.words[word], use)
			}
		}

		if scanned.kind.runsCommands() && bashCall.MatchString(line) {
			usage.calls = append(usage.calls, use)
		}
	}
}

// escapedReference tells whether the $ at index of line is escaped, as
// the second $ of the $$ of Docker Compose or after a backslash.
func escapedReference(line string, index int) bool {
	return index > 0 && (line[index-1] == '$' || line[index-1] == '\\')
}

// reads returns the lines outside comments that read the setting name,
// in the order of the files.
func (usage projectUsage) reads(name string) []Use {
	return usage.words[name]
}

// refers returns the lines of the files whose references the migration
// renames that refer to name.
func (usage projectUsage) refers(name string) []Use {
	return usage.references[name]
}

// paths returns the scanned files of the kinds, in name order.
func (usage projectUsage) paths(kinds ...fileKind) []string {
	var found []string

	for file, scanned := range usage.files {
		if slices.Contains(kinds, scanned.kind) {
			found = append(found, file)
		}
	}

	slices.Sort(found)

	return found
}

// text returns the content of a scanned file.
func (usage projectUsage) text(file string) string {
	if scanned := usage.files[file]; scanned != nil {
		return strings.Join(scanned.lines, "")
	}

	return ""
}
