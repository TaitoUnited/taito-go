package project

import (
	"bytes"
	"context"
	_ "embed"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// legacyReadersList lists the settings that the Bash version of Taito CLI
// and its plugins read. It was generated from their code before that
// code was removed, and is now fixed. A line is a name or a glob (db_*_name); a
// leading ? marks a name or glob that is read as set or unset, so that an
// empty value differs from no value.
//
//go:embed migrate_readers.txt
var legacyReadersList string

// readers are the parsed legacyReadersList.
type readers struct {
	names, isSet         map[string]bool
	patterns, setPattern []string
}

var legacyReaders = sync.OnceValue(func() readers {
	r := readers{names: map[string]bool{}, isSet: map[string]bool{}}

	for line := range strings.Lines(legacyReadersList) {
		line = strings.TrimSpace(line)
		entry, set := strings.CutPrefix(line, "?")

		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.Contains(entry, "*") && set:
			r.setPattern = append(r.setPattern, entry)
		case strings.Contains(entry, "*"):
			r.patterns = append(r.patterns, entry)
		case set:
			r.isSet[entry] = true
		default:
			r.names[entry] = true
		}
	}

	return r
})

func matchAny(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if matched, _ := path.Match(pattern, name); matched {
			return true
		}
	}

	return false
}

// read tells whether a plugin or the runtime reads the setting.
func (r readers) read(name string) bool {
	return r.names[name] || r.isSet[name] || matchAny(r.patterns, name) ||
		matchAny(r.setPattern, name)
}

// readsSet tells whether a plugin or the runtime tells an empty setting
// from an unset one.
func (r readers) readsSet(name string) bool {
	return r.isSet[name] || matchAny(r.setPattern, name)
}

// Shell references: $name, ${name...}, ${!name}, ${#name}; set tests:
// ${name-...}, ${name+...}, ${name=...}, ${name?...} and -v name; and words
// that build a name from parts, such as db_${target}_name.
var (
	shellReference = regexp.MustCompile(`\$\{?[!#]?([A-Za-z_][A-Za-z0-9_]*)`)
	shellSetTest   = regexp.MustCompile(
		`\$\{([A-Za-z_][A-Za-z0-9_]*)[-+=?]|\s-v\s+([A-Za-z_][A-Za-z0-9_]*)`,
	)
	shellTemplate = regexp.MustCompile(`(?:[A-Za-z0-9_]|\$\{[^{}\s]*\}|\$[A-Za-z_][A-Za-z0-9_]*)+`)
	templatePart  = regexp.MustCompile(`\$\{[^{}\s]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)
	settingLike   = regexp.MustCompile(`^[a-z][A-Za-z0-9_]*_[A-Za-z0-9_]*$`)
	globLike      = regexp.MustCompile(`^[a-z*][A-Za-z0-9_*]*$`)
	projectWord   = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
)

// glob returns a pattern for a name built from literal parts and
// unknown ones, if the literal parts name a setting.
func glob(pattern string) (string, bool) {
	for strings.Contains(pattern, "**") {
		pattern = strings.ReplaceAll(pattern, "**", "*")
	}

	literal := strings.ReplaceAll(pattern, "*", "")

	return pattern, globLike.MatchString(pattern) && strings.Contains(pattern, "*") &&
		strings.ContainsAny(literal, "abcdefghijklmnopqrstuvwxyz") && strings.Contains(literal, "_")
}

// shellReads adds the settings that a shell script reads: names with no
// prefix, set tests with ?, and globs for built names.
func shellReads(text string, add func(string)) {
	for _, match := range shellReference.FindAllStringSubmatch(text, -1) {
		if settingLike.MatchString(match[1]) {
			add(match[1])
		}
	}

	for _, match := range shellSetTest.FindAllStringSubmatch(text, -1) {
		if name := match[1] + match[2]; settingLike.MatchString(name) {
			add("?" + name)
		}
	}

	for _, word := range shellTemplate.FindAllString(text, -1) {
		if strings.Contains(word, "$") {
			if pattern, ok := glob(templatePart.ReplaceAllString(word, "*")); ok {
				add(pattern)
			}
		}
	}
}

// projectReferences are the words of the project files, and the globs of
// the names that their shell scripts build, each with the first file that
// has it, relative to the project directory. The files that Git tracks come
// before those that it does not, so that a file that Git does not track is
// named only when no tracked file refers to the setting.
type projectReferences struct {
	words    map[string]string
	patterns map[string]string
	// untracked are the files that Git lists but does not track.
	untracked map[string]bool
}

func (p projectReferences) has(name string) bool {
	return p.file(name) != ""
}

// file returns the first project file that refers to name, or "".
func (p projectReferences) file(name string) string {
	if file := p.words[name]; file != "" && !p.untracked[file] {
		return file
	}

	found := p.words[name]

	for _, pattern := range slices.Sorted(maps.Keys(p.patterns)) {
		if matched, _ := path.Match(pattern, name); matched {
			if file := p.patterns[pattern]; !p.untracked[file] {
				return file
			} else if found == "" {
				found = file
			}
		}
	}

	return found
}

// describe names a file that refers to a setting, and tells when Git does
// not track it, such as a copy or a note that is not part of the project.
func (p projectReferences) describe(file string) string {
	if p.untracked[file] {
		return file + ", which Git does not track"
	}

	return file
}

// skippedDirectories hold dependencies, caches and generated files.
var skippedDirectories = []string{
	".git",
	".hg",
	".svn",
	"node_modules",
	"vendor",
	"bower_components",
	".venv",
	"venv",
	"__pycache__",
	".terraform",
	".next",
	".cache",
}

// maxProjectFile is the size above which a project file is not read.
const maxProjectFile = 1 << 20

// scanProject collects the references of the project files under
// directory, leaving out the files of skip (the sourced configuration),
// the files that cannot read settings (see readerName and readerContent),
// dependencies and binary or large files. In a Git repository the files
// are those that Git lists, tracked or untracked but not ignored, so that
// ignored copies of the project, such as the worktrees of a coding agent
// under .claude/worktrees, do not count, while a new script that is not
// committed yet does. Without Git, the files are those under directory,
// leaving out nested repositories and worktrees: the directories with a
// .git file or directory of their own.
func scanProject(
	ctx context.Context,
	runner process.Runner,
	directory string,
	skip map[string]bool,
) projectReferences {
	references := projectReferences{
		words:     map[string]string{},
		patterns:  map[string]string{},
		untracked: map[string]bool{},
	}
	root, err := os.OpenRoot(directory)

	if err != nil {
		return references
	}

	defer root.Close()

	files := root.FS()
	listed, untracked := projectFiles(ctx, runner, directory, files)

	// The tracked files come first, so that file names them before the
	// untracked ones.
	slices.SortStableFunc(
		listed,
		func(a, b string) int { return compareBool(untracked[a], untracked[b]) },
	)

	for _, file := range listed {
		if !readerName(file) || skip[filepath.Join(directory, filepath.FromSlash(file))] {
			continue
		}

		if untracked[file] {
			references.untracked[file] = true
		}

		scanFile(files, file, references)
	}

	return references
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

// proseExtensions are documentation formats. Prose can name a setting, as
// a note, a plan or a README that shows a script does, but nothing runs it,
// so it reads no setting. Directories such as docs/ are scanned, because
// they can hold the scripts and configuration of a documentation site.
var proseExtensions = []string{".md", ".mdx", ".markdown", ".txt", ".rst", ".adoc", ".asciidoc"}

// proseNames are documentation files that have no extension.
var proseNames = []string{
	"README",
	"CHANGELOG",
	"CHANGES",
	"LICENSE",
	"LICENCE",
	"NOTICE",
	"AUTHORS",
	"CONTRIBUTING",
	"COPYING",
}

// readerName tells whether a file can read settings by its name: it is not
// taito.yaml, a copy of it such as taito.yaml.previous or taito.yaml.draft,
// or prose. Scripts, Compose files, Dockerfiles, CI configuration,
// Terraform, Helm values, package scripts, environment templates and files
// without an extension can.
func readerName(file string) bool {
	name := path.Base(file)

	switch {
	case name == ConfigName || strings.HasPrefix(name, ConfigName+"."):
		return false
	case slices.Contains(proseExtensions, strings.ToLower(path.Ext(name))):
		return false
	default:
		return !slices.Contains(proseNames, strings.ToUpper(name))
	}
}

// taitoKeys are the top-level keys of taito.yaml.
var taitoKeys = sync.OnceValue(func() []string {
	keys := []string{"environments"}

	for field := range reflect.TypeFor[config]().Fields() {
		if key, _, _ := strings.Cut(field.Tag.Get("yaml"), ","); key != "" && key != "-" {
			keys = append(keys, key)
		}
	}

	return keys
})

// readerContent tells whether a file can read settings by its content: it
// is not a Taito configuration under another name, such as the output of
// an earlier migration saved as old-draft.yaml. Such a file names every
// setting that it keeps, but nothing reads it. A Taito configuration is a
// YAML mapping with legacy.variables, or with version and only the other
// top-level keys of taito.yaml, environments or legacy among them, so that
// a Compose file or Helm values with a version key still count.
func readerContent(file string, data []byte) bool {
	if extension := path.Ext(file); extension != ".yaml" && extension != ".yml" {
		return true
	}

	var document map[string]any

	if yaml.Unmarshal(data, &document) != nil || len(document) == 0 {
		return true
	}

	if legacy, ok := document["legacy"].(map[string]any); ok {
		if _, ok := legacy["variables"].(map[string]any); ok {
			return false
		}
	}

	_, versioned := document["version"]
	_, environments := document["environments"]
	_, legacy := document["legacy"]
	foreign := slices.ContainsFunc(
		slices.Collect(maps.Keys(document)),
		func(key string) bool { return !slices.Contains(taitoKeys(), key) },
	)

	return !versioned || !environments && !legacy || foreign
}

// projectFiles lists the files to scan, as slash-separated paths relative
// to directory, in lexical order, and those of them that Git does not track.
func projectFiles(
	ctx context.Context,
	runner process.Runner,
	directory string,
	files fs.FS,
) ([]string, map[string]bool) {
	skipped := func(file string) bool {
		parts := strings.Split(file, "/")

		return slices.ContainsFunc(
			parts[:len(parts)-1],
			func(part string) bool { return slices.Contains(skippedDirectories, part) },
		)
	}

	// ls-files lists the paths relative to its working directory, each after
	// a tag: "? " for the files that Git does not track. An untracked nested
	// repository is one entry that ends with a slash.
	command := process.New(
		directory,
		"git",
		"ls-files",
		"-z",
		"-t",
		"--cached",
		"--others",
		"--exclude-standard",
	)
	command.Label = "git ls-files"

	if output, err := process.Use(runner).Output(ctx, command, nil); err == nil && len(output) > 0 {
		var listed []string

		untracked := map[string]bool{}

		for entry := range strings.SplitSeq(string(output), "\x00") {
			tag, file, found := strings.Cut(entry, " ")

			if found && file != "" && !strings.HasSuffix(file, "/") && !skipped(file) &&
				fs.ValidPath(file) {
				listed = append(listed, file)
				untracked[file] = tag == "?"
			}
		}

		return slices.Compact(slices.Sorted(slices.Values(listed))), untracked
	}

	var listed []string

	_ = fs.WalkDir(files, ".", func(file string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil //nolint:nilerr // An unreadable directory refers to nothing.
		case entry.IsDir() && file != "." && slices.Contains(skippedDirectories, entry.Name()):
			return fs.SkipDir
		case entry.IsDir() && file != ".":
			if _, err := fs.Stat(files, path.Join(file, ".git")); err == nil {
				return fs.SkipDir
			}
		case entry.Type().IsRegular():
			listed = append(listed, file)
		}

		return nil
	})

	return listed, map[string]bool{}
}

// scanFile adds the references of a project file, unless it is binary,
// large, not a regular file or a Taito configuration.
func scanFile(files fs.FS, file string, references projectReferences) {
	info, err := fs.Lstat(files, file)

	if err != nil || !info.Mode().IsRegular() || info.Size() > maxProjectFile {
		return
	}

	data, err := fs.ReadFile(files, file)

	if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 ||
		!readerContent(file, data) {
		return
	}

	shell := shellScript(path.Base(file), data)
	data = withoutComments(file, data)

	for _, word := range projectWord.FindAll(data, -1) {
		if _, found := references.words[string(word)]; !found {
			references.words[string(word)] = file
		}
	}

	if shell {
		shellReads(string(data), func(entry string) {
			if _, found := references.patterns[entry]; strings.Contains(entry, "*") && !found {
				references.patterns[entry] = file
			}
		})
	}
}

// lineComments are the prefixes of the comment lines of files, by
// extension, and "" for files without one, such as shell scripts and
// Makefiles. A setting that a comment names is not read, as in an example
// left commented out in a script.
var lineComments = map[string][]string{
	"": {
		"#",
	},
	".sh":   {"#"},
	".bash": {"#"},
	".zsh":  {"#"},
	".yaml": {"#"},
	".yml":  {"#"},
	".py":   {"#"},
	".rb":   {"#"},
	".toml": {
		"#",
	},
	".conf":       {"#"},
	".env":        {"#"},
	".properties": {"#"},
	".tfvars":     {"#"},
	".dockerfile": {"#"},
	".tf": {
		"#",
		"//",
	},
	".hcl":  {"#", "//"},
	".js":   {"//"},
	".mjs":  {"//"},
	".cjs":  {"//"},
	".ts":   {"//"},
	".mts":  {"//"},
	".cts":  {"//"},
	".tsx":  {"//"},
	".jsx":  {"//"},
	".go":   {"//"},
	".java": {"//"},
	".kt":   {"//"},
	".cs":   {"//"},
	".c":    {"//"},
	".h":    {"//"},
	".cpp":  {"//"},
}

// withoutComments returns data without its comment lines, for the files
// whose comment syntax lineComments knows.
func withoutComments(file string, data []byte) []byte {
	prefixes, known := lineComments[strings.ToLower(path.Ext(file))]

	if !known {
		return data
	}

	var kept bytes.Buffer

	for line := range bytes.Lines(data) {
		trimmed := bytes.TrimLeft(line, " \t")

		if !slices.ContainsFunc(
			prefixes,
			func(prefix string) bool { return bytes.HasPrefix(trimmed, []byte(prefix)) },
		) {
			kept.Write(line)
		}
	}

	return kept.Bytes()
}

func shellScript(name string, data []byte) bool {
	switch filepath.Ext(name) {
	case ".sh", ".bash":
		return true
	case "":
		line, _, _ := bytes.Cut(data, []byte("\n"))
		return bytes.HasPrefix(line, []byte("#!")) && bytes.Contains(line, []byte("sh"))
	}

	return false
}
