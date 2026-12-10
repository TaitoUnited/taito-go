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
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/process"
)

//go:generate go test -run TestLegacyReaders -update .

// legacyReadersList lists the settings that the legacy runtime and the Go
// handlers read, generated from their code by TestLegacyReaders, so that
// it outlives the legacy tree. A line is a name or a glob (db_*_name); a
// leading ? marks a name or glob that is read as set or unset, so that an
// empty value differs from no value.
//
//go:embed legacy_readers.txt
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
	return r.names[name] || r.isSet[name] || matchAny(r.patterns, name) || matchAny(r.setPattern, name)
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
	shellSetTest   = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)[-+=?]|\s-v\s+([A-Za-z_][A-Za-z0-9_]*)`)
	shellTemplate  = regexp.MustCompile(`(?:[A-Za-z0-9_]|\$\{[^{}\s]*\}|\$[A-Za-z_][A-Za-z0-9_]*)+`)
	templatePart   = regexp.MustCompile(`\$\{[^{}\s]*\}|\$[A-Za-z_][A-Za-z0-9_]*`)
	settingLike    = regexp.MustCompile(`^[a-z][A-Za-z0-9_]*_[A-Za-z0-9_]*$`)
	globLike       = regexp.MustCompile(`^[a-z*][A-Za-z0-9_*]*$`)
	projectWord    = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)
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
// has it, relative to the project directory.
type projectReferences struct {
	words    map[string]string
	patterns map[string]string
}

func (p projectReferences) has(name string) bool {
	return p.file(name) != ""
}

// file returns the first project file that refers to name, or "".
func (p projectReferences) file(name string) string {
	if file := p.words[name]; file != "" {
		return file
	}

	for _, pattern := range slices.Sorted(maps.Keys(p.patterns)) {
		if matched, _ := path.Match(pattern, name); matched {
			return p.patterns[pattern]
		}
	}

	return ""
}

// skippedDirectories hold dependencies, caches and generated files.
var skippedDirectories = []string{".git", ".hg", ".svn", "node_modules", "vendor", "bower_components",
	".venv", "venv", "__pycache__", ".terraform", ".next", ".cache"}

// maxProjectFile is the size above which a project file is not read.
const maxProjectFile = 1 << 20

// scanProject collects the references of the project files under
// directory, leaving out the files of skip (the sourced configuration),
// taito.yaml, dependencies and binary or large files. In a Git repository
// the files are those that Git lists, tracked or untracked but not ignored,
// so that ignored copies of the project, such as the worktrees of a coding
// agent under .claude/worktrees, do not count. Without Git, the files are
// those under directory, leaving out nested repositories and worktrees:
// the directories with a .git file or directory of their own.
func scanProject(ctx context.Context, runner process.Runner, directory string, skip map[string]bool) projectReferences {
	references := projectReferences{words: map[string]string{}, patterns: map[string]string{}}
	root, err := os.OpenRoot(directory)

	if err != nil {
		return references
	}

	defer root.Close()

	files := root.FS()

	for _, file := range projectFiles(ctx, runner, directory, files) {
		if file == ConfigName || skip[filepath.Join(directory, filepath.FromSlash(file))] {
			continue
		}

		scanFile(files, file, references)
	}

	return references
}

// projectFiles lists the files to scan, as slash-separated paths relative
// to directory, in lexical order.
func projectFiles(ctx context.Context, runner process.Runner, directory string, files fs.FS) []string {
	skipped := func(file string) bool {
		parts := strings.Split(file, "/")
		return slices.ContainsFunc(parts[:len(parts)-1], func(part string) bool { return slices.Contains(skippedDirectories, part) })
	}

	// ls-files lists the paths relative to its working directory; an
	// untracked nested repository is one entry that ends with a slash.
	command := process.New(directory, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	command.Label = "git ls-files"

	if output, err := process.Use(runner).Output(ctx, command, nil); err == nil && len(output) > 0 {
		var listed []string

		for file := range strings.SplitSeq(string(output), "\x00") {
			if file != "" && !strings.HasSuffix(file, "/") && !skipped(file) && fs.ValidPath(file) {
				listed = append(listed, file)
			}
		}

		return slices.Compact(slices.Sorted(slices.Values(listed)))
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

	return listed
}

// scanFile adds the references of a project file, unless it is binary,
// large or not a regular file.
func scanFile(files fs.FS, file string, references projectReferences) {
	info, err := fs.Lstat(files, file)

	if err != nil || !info.Mode().IsRegular() || info.Size() > maxProjectFile {
		return
	}

	data, err := fs.ReadFile(files, file)

	if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
		return
	}

	for _, word := range projectWord.FindAll(data, -1) {
		if _, found := references.words[string(word)]; !found {
			references.words[string(word)] = file
		}
	}

	if shellScript(path.Base(file), data) {
		shellReads(string(data), func(entry string) {
			if _, found := references.patterns[entry]; strings.Contains(entry, "*") && !found {
				references.patterns[entry] = file
			}
		})
	}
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
