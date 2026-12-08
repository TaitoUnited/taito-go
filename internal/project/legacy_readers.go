package project

import (
	"bytes"
	_ "embed"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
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
// the names that their shell scripts build.
type projectReferences struct {
	words    map[string]bool
	patterns []string
}

func (p projectReferences) has(name string) bool {
	return p.words[name] || matchAny(p.patterns, name)
}

// skippedDirectories hold dependencies, caches and generated files.
var skippedDirectories = []string{".git", ".hg", ".svn", "node_modules", "vendor", "bower_components",
	".venv", "venv", "__pycache__", ".terraform", ".next", ".cache"}

// maxProjectFile is the size above which a project file is not read.
const maxProjectFile = 1 << 20

// scanProject collects the references of the files under directory,
// leaving out the files of skip (the sourced configuration), taito.yaml,
// dependencies and binary or large files.
func scanProject(directory string, skip map[string]bool) projectReferences {
	references := projectReferences{words: map[string]bool{}}
	patterns := map[string]bool{}
	root, err := os.OpenRoot(directory)

	if err != nil {
		return references
	}

	defer root.Close()

	files := root.FS()

	_ = fs.WalkDir(files, ".", func(file string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return nil //nolint:nilerr // An unreadable directory refers to nothing.
		case entry.IsDir() && file != "." && slices.Contains(skippedDirectories, entry.Name()):
			return fs.SkipDir
		case !entry.Type().IsRegular() || file == ConfigName || skip[filepath.Join(directory, filepath.FromSlash(file))]:
			return nil
		}

		if info, err := entry.Info(); err != nil || info.Size() > maxProjectFile {
			return nil //nolint:nilerr // Large files are generated or data.
		}

		data, err := fs.ReadFile(files, file)

		if err != nil || bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0 {
			return nil //nolint:nilerr // Unreadable, large and binary files are skipped.
		}

		for _, word := range projectWord.FindAll(data, -1) {
			references.words[string(word)] = true
		}

		if shellScript(entry.Name(), data) {
			shellReads(string(data), func(entry string) {
				if strings.Contains(entry, "*") {
					patterns[entry] = true
				}
			})
		}

		return nil
	})

	for pattern := range patterns {
		references.patterns = append(references.patterns, pattern)
	}

	return references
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
