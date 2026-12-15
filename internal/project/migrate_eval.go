package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// LegacyEvaluator runs a taito-config.sh the way the Bash version
// sources it, in a clean environment, to read the settings it produces.
type LegacyEvaluator struct {
	// File is the taito-config.sh; its directory is the project directory
	// and the working directory of the script.
	File string
	// Home is the home directory, and UserConfig sources its
	// .taito/taito-config.sh first, as the runtime does. Settings that
	// only the user configuration sets are left out of the results.
	Home       string
	UserConfig bool
	// Path is the PATH of the script.
	Path    string
	Runner  process.Runner
	Timeout time.Duration
}

// LegacyRun is what taito-config.sh produced for one environment.
type LegacyRun struct {
	// Variables are the variables that the script set or changed.
	Variables map[string]string
	// Unset are the variables of the user configuration that the script
	// unset.
	Unset []string
	// Sources are the files that the script sourced, itself included, as
	// absolute paths.
	Sources []string
	// Stderr is what the script wrote, standard output included.
	Stderr string
}

// legacyDump sources the user configuration and the project configuration
// with set -a, like taito::core, and prints the variables three times as
// NUL-terminated NAME=VALUE records, each dump ending with an empty record:
// twice before the project configuration, so that bash's own changing
// variables can be told apart, and once after it. Then it prints the files
// that the project configuration sourced, which a DEBUG trap inherited by
// functions and subshells (set -T) collects, in the same format. The output
// of the scripts goes to stderr. The records go through a temporary file:
// a builtin printf that a SIGCHLD interrupts while it writes to a full pipe
// fails with EINTR, while cat restarts the write. The file, the third
// argument, is Evaluate's to create and remove: it holds every variable
// of the configuration, and a trap of the script would be lost to an EXIT
// trap that the configuration sets.
const legacyDump = `exec 4>&1 1>&2
__taito_migrate_out=$3
exec 3>"${__taito_migrate_out}"
__taito_migrate_dump () {
  local __taito_migrate_name
  while IFS= read -r __taito_migrate_name; do
    case ${__taito_migrate_name} in __taito_migrate_*) continue ;; esac
    printf '%s=%s\0' "${__taito_migrate_name}" "${!__taito_migrate_name}" >&3
  done < <(compgen -v)
  printf '\0' >&3
}
if [[ -n $1 && -f $1 ]]; then set -a; . "$1"; set +a; fi
__taito_migrate_dump
__taito_migrate_dump
__taito_migrate_trace () {
  local __taito_migrate_file=${BASH_SOURCE[1]-}
  [[ -n ${__taito_migrate_file} && ${__taito_migrate_file} != "${__taito_migrate_last-}" ]] || return 0
  __taito_migrate_last=${__taito_migrate_file}
  [[ ${__taito_migrate_file} == /* ]] || __taito_migrate_file=${PWD}/${__taito_migrate_file}
  __taito_migrate_sources+=${__taito_migrate_file}$'\n'
}
set -T
trap __taito_migrate_trace DEBUG
set -a
. "$2"
__taito_migrate_status=$?
set +a
trap - DEBUG
set +T
__taito_migrate_dump
while IFS= read -r __taito_migrate_source; do
  [[ -n ${__taito_migrate_source} ]] && printf '%s\0' "${__taito_migrate_source}" >&3
done <<< "${__taito_migrate_sources-}"
printf '\0' >&3
exec 3>&-
if [[ ${__taito_migrate_status} != 0 ]]; then
  echo "taito-config.sh ended with status ${__taito_migrate_status}: a command of its last line failed, or it returned early, so the settings after that point are not read. If the file is read in full, end it with a line that succeeds, such as \":\"." >&2
  exit 3
fi
cat "${__taito_migrate_out}" >&4
`

// Evaluate sources the configuration for environment, or without an
// environment for the empty name.
func (evaluator LegacyEvaluator) Evaluate(
	ctx context.Context,
	environment string,
) (LegacyRun, error) {
	bash, err := exec.LookPath("bash")

	if err != nil {
		return LegacyRun{}, fmt.Errorf("find bash: %w", err)
	}

	file, err := filepath.Abs(evaluator.File)

	if err != nil {
		return LegacyRun{}, err
	}

	directory, userConfig := filepath.Dir(file), ""

	if evaluator.UserConfig && evaluator.Home != "" {
		userConfig = filepath.Join(evaluator.Home, ".taito", LegacyConfigName)
	}

	dump, err := os.CreateTemp("", "taito-migrate-*")

	if err != nil {
		return LegacyRun{}, err
	}

	defer func() { _ = os.Remove(dump.Name()) }()

	if err := dump.Close(); err != nil {
		return LegacyRun{}, err
	}

	// The variables that the runtime sets before it sources the files.
	command := process.New(directory, "env", "-i",
		"PATH="+evaluator.Path, "HOME="+evaluator.Home, "taito_home_path="+evaluator.Home,
		"taito_project_path="+directory, "taito_env="+environment, "taito_target_env="+environment,
		bash, "--noprofile", "--norc", "-c", legacyDump, "taito-config", userConfig, file,
		dump.Name())
	command.Label = "bash " + LegacyConfigName

	if evaluator.Timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, evaluator.Timeout)

		defer cancel()
	}

	var stderr bytes.Buffer

	output, err := process.Use(evaluator.Runner).Output(ctx, command, &stderr)

	if err != nil {
		return LegacyRun{}, fmt.Errorf(
			"evaluate %s for environment %q: %w\n%s",
			file,
			environment,
			err,
			// What Bash prints may repeat a line of the configuration.
			MaskCredentialLines(strings.TrimSpace(stderr.String())),
		)
	}

	dumps, sources, err := parseDumps(output)

	if err != nil {
		return LegacyRun{}, fmt.Errorf(
			"evaluate %s for environment %q: %w\n%s",
			file,
			environment,
			err,
			// What Bash prints may repeat a line of the configuration.
			MaskCredentialLines(strings.TrimSpace(stderr.String())),
		)
	}

	run := LegacyRun{
		Variables: map[string]string{},
		Sources:   sources,
		Stderr:    MaskCredentialLines(stderr.String()),
	}
	before, again, after := dumps[0], dumps[1], dumps[2]

	for name, value := range after {
		previous, found := before[name]

		if again[name] == previous && (!found || previous != value) {
			run.Variables[name] = value
		}
	}

	for name, value := range before {
		if _, found := after[name]; !found && again[name] == value {
			run.Unset = append(run.Unset, name)
		}
	}

	return run, nil
}

// parseDumps splits the output of legacyDump into the three dumps of
// variables and the sourced files.
func parseDumps(output []byte) ([]map[string]string, []string, error) {
	var sections [][]string

	var current []string

	for record := range strings.SplitSeq(string(output), "\x00") {
		if record != "" {
			current = append(current, record)
			continue
		}

		sections = append(sections, current)
		current = nil
	}

	// The output ends with a terminator, which leaves an empty section.
	if len(sections) != 5 || len(sections[4]) != 0 {
		return nil, nil, errors.New(
			"the configuration did not finish (does it exit or fail with set -e?)",
		)
	}

	dumps := make([]map[string]string, 3)

	for index, records := range sections[:3] {
		dumps[index] = make(map[string]string, len(records))

		for _, record := range records {
			name, value, _ := strings.Cut(record, "=")
			dumps[index][name] = value
		}
	}

	sources := make([]string, len(sections[3]))

	for index, file := range sections[3] {
		sources[index] = realPath(file)
	}

	return dumps, slices.Compact(slices.Sorted(slices.Values(sources))), nil
}

// realPath returns the absolute path of file with symbolic links
// resolved, or the cleaned absolute path if they cannot be.
func realPath(file string) string {
	if absolute, err := filepath.Abs(file); err == nil {
		file = absolute
	}

	if resolved, err := filepath.EvalSymlinks(file); err == nil {
		return resolved
	}

	return file
}
