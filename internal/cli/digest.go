package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// digestCommands are the commands whose tools print much that matters
// only when they fail: an AI agent gets their result in a line, and the
// output of the tools in a file.
var digestCommands = []string{
	"deploy",
	"environment apply", "environment down", "environment destroy", "environment init",
	"zone apply", "zone destroy", "zone init",
	"database migrate deploy", "database migrate revert", "database migrate rebase",
	"database create", "database recreate", "database import", "database restore",
	"terraform module apply", "helm upgrade", "helm rollback",
	"pulumi stack up", "pulumi stack destroy",
	"image bake", "image promote",
}

// LogsDirectory is where the output of the tools of a command is kept
// for an AI agent, under the directory of the project.
const LogsDirectory = project.IgnoredDirectory + "/logs"

// digestTail is the number of lines of tool output that a failed command
// shows, and digestKept the number of log files that are kept.
const (
	digestTail = 20
	digestKept = 20
)

// digest keeps the output of the tools of a command in a file. The tools
// write to the file itself, and not through Taito, so that a tool which
// leaves a program in the background does not keep the command waiting.
type digest struct {
	file    *os.File
	path    string
	shown   string
	started time.Time
}

// digestRead is what a digest tells of the output that its file holds.
type digestRead struct {
	lines   int
	tail    []string
	errors  []string
	outputs []string
}

// errorStart matches a line that reports an error, as Terraform, Helm and
// Docker write it, and errorWithin one that names an error after the
// place of it, as psql does. A resource whose name has the word is not one.
var (
	errorStart  = regexp.MustCompile(`(?i)^\W*(error|fatal|panic)\b`)
	errorWithin = regexp.MustCompile(`(?i)\b(error|fatal|panic):`)
)

// digestErrors is the number of error lines that a failed command shows.
const digestErrors = 3

// read reads the file of the digest: the number of its lines, the last
// ones, the first lines that report an error, and the outputs that
// Terraform printed.
func (d *digest) read() digestRead {
	var (
		result  digestRead
		within  []string
		outputs bool
	)

	file, err := os.Open(d.path)

	if err != nil {
		return result
	}

	defer file.Close()

	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		result.lines++

		// The outputs of a Terraform apply follow their heading and an
		// empty line, and end the output of the tool.
		switch {
		case strings.TrimSpace(line) == "Outputs:":
			outputs, result.outputs = true, nil
		case outputs && strings.TrimSpace(line) == "" && len(result.outputs) > 0:
			outputs = false
		case outputs && strings.TrimSpace(line) != "":
			result.outputs = append(result.outputs, line)
		}

		if strings.TrimSpace(line) == "" {
			continue
		}

		switch {
		case errorStart.MatchString(line) && len(result.errors) < digestErrors:
			result.errors = append(result.errors, line)
		case errorWithin.MatchString(line) && len(within) < digestErrors:
			within = append(within, line)
		}

		if result.tail = append(result.tail, line); len(result.tail) > digestTail {
			result.tail = result.tail[1:]
		}
	}

	if len(result.errors) == 0 {
		result.errors = within
	}

	// A line of the tail is not told twice.
	result.errors = slices.DeleteFunc(result.errors, func(line string) bool {
		return slices.Contains(result.tail, line)
	})

	return result
}

// startDigest keeps the output of the tools of cmd in a file when an AI
// agent runs one of digestCommands, and returns what reports the result
// of the command in its place. A person, a plan, a dry run, --verbose and
// --output json get the output as it comes.
func (app *App) startDigest(cmd *cobra.Command) func(error) error {
	unchanged := func(err error) error { return err }

	if agent, _ := agentDetected(
		environ(),
	); !agent || app.plan || app.verbose || app.jsonOutput() ||
		app.checkOnly ||
		!slices.Contains(digestCommands, commandWords(cmd)) {
		return unchanged
	}

	if dry := cmd.Flags().Lookup("dry-run"); dry != nil && dry.Value.String() == "true" {
		return unchanged
	}

	// With a terminal, a tool may ask what the agent has to read.
	if stdinIsTerminal(app.Stdin) {
		return unchanged
	}

	file, err := app.load()

	if err != nil {
		return unchanged
	}

	directory := filepath.Join(filepath.Dir(file.Path), filepath.FromSlash(LogsDirectory))

	if err := os.MkdirAll(directory, 0o700); err != nil {
		return unchanged
	}

	// The output of tools is not for the repository, whatever it ignores.
	ignore := filepath.Join(directory, ".gitignore")

	if _, err := os.Stat(ignore); err != nil {
		_ = os.WriteFile(ignore, []byte("*\n"), 0o600)
	}

	removeOldLogs(directory)

	started := time.Now()
	name := started.Format("20060102-150405") + "-" +
		strings.ReplaceAll(commandWords(cmd), " ", "-")

	var (
		log  *os.File
		path string
	)

	// Two commands of one second get files of their own.
	for number := 1; log == nil; number++ {
		path = filepath.Join(directory, name+".log")

		if number > 1 {
			path = filepath.Join(directory, fmt.Sprintf("%s-%d.log", name, number))
		}

		// The output of a tool may hold what only the user should read.
		log, err = os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)

		if err != nil && (!os.IsExist(err) || number > 100) {
			return unchanged
		}
	}

	// A path under the working directory is shorter to read and to open.
	shown := path

	if directory, err := app.workDir(); err == nil {
		if relative, err := filepath.Rel(
			directory,
			path,
		); err == nil &&
			filepath.IsLocal(relative) {
			shown = relative
		}
	}

	current := &digest{file: log, path: path, shown: shown, started: started}
	app.digest = current

	return func(err error) error {
		app.digest = nil

		return current.report(app.Stderr, commandWords(cmd), err)
	}
}

// removeOldLogs keeps the newest log files of directory, and every one
// of the last day: a command that still runs may write to it.
func removeOldLogs(directory string) {
	names, err := filepath.Glob(filepath.Join(directory, "*.log"))
	limit := time.Now().Add(-24 * time.Hour)

	// The names start with the time, so they sort by age.
	for index := 0; err == nil && index <= len(names)-digestKept; index++ {
		if info, err := os.Stat(names[index]); err == nil && info.ModTime().Before(limit) {
			_ = os.Remove(names[index])
		}
	}
}

// report tells the result of the command in the place of the output of
// its tools: a line when it succeeded, with the outputs of Terraform, and
// otherwise the lines that report an error and the last lines.
func (d *digest) report(out io.Writer, words string, err error) error {
	_ = d.file.Close()

	read := d.read()
	took := time.Since(d.started).Round(time.Second)
	where := fmt.Sprintf(
		"the output of its tools (%s) is in %s",
		countNoun(read.lines, "line"), d.shown,
	)

	if read.lines == 0 {
		_ = os.Remove(d.path)

		if err != nil {
			return err
		}

		where = "its tools printed nothing"
	}

	if err == nil {
		blocks := []ui.Block{ui.Status{Tone: ui.Good, Text: fmt.Sprintf(
			"%s succeeded in %s; %s.", words, took, where,
		)}}

		if len(read.outputs) > 0 {
			blocks = append(blocks, ui.Text("Outputs:\n"+strings.Join(read.outputs, "\n")))
		}

		_ = ui.Write(out, blocks...)

		return nil
	}

	blocks := []ui.Block{ui.Status{Tone: ui.Bad, Text: fmt.Sprintf(
		"%s failed after %s; %s. --verbose prints the output as it comes.", words, took, where,
	)}}

	if len(read.errors) > 0 {
		blocks = append(blocks,
			ui.Text("Error lines before the last lines:\n"+strings.Join(read.errors, "\n")),
		)
	}

	if len(read.tail) > 0 {
		blocks = append(blocks, ui.Text(
			fmt.Sprintf("Last %s:\n", countNoun(len(read.tail), "line"))+
				strings.Join(read.tail, "\n"),
		))
	}

	_ = ui.Write(out, blocks...)

	return err
}
