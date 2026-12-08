package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/TaitoUnited/taito-go/internal/fsutil"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// migrateOptions are the options of config migrate.
type migrateOptions struct {
	file                string
	environments        []string
	write, force, alone bool
}

// legacyConfig returns path, or the nearest taito-config.sh from the
// working directory up.
func (app *App) legacyConfig(path string) (string, error) {
	if path != "" {
		return path, nil
	}

	directory, err := app.workDir()

	if err != nil {
		return "", err
	}

	path, err = project.Find(directory, project.LegacyConfigName)

	if err == nil && path == "" {
		err = fmt.Errorf("no %s found from %s", project.LegacyConfigName, directory)
	}

	return path, err
}

func (app *App) importConfig(args []string) error {
	path, err := app.legacyConfig(strings.Join(args, ""))

	if err != nil {
		return err
	}

	data, notes, err := project.ImportLegacy(path)

	if err != nil {
		return err
	}

	var report strings.Builder

	for _, note := range notes {
		fmt.Fprintf(&report, "%s:%d: ", path, note.Line)

		if note.Name != "" {
			fmt.Fprint(&report, note.Name, ": ")
		}

		fmt.Fprintln(&report, note.Problem)
	}

	if report.Len() > 0 {
		if _, err := io.WriteString(app.Stderr, report.String()); err != nil {
			return err
		}
	}

	_, err = app.Stdout.Write(data)

	return err
}

func (app *App) explainConfig(config project.Effective) error {
	report := newReport(app.Stdout)
	report.line("Configuration", config.Path)
	report.line("Version", config.Version)
	report.line("Environment", environmentLabel(config.Environment))

	if compose := config.Compose; compose != nil {
		files := strings.Join(compose.Files, ", ")

		if files == "" {
			files = "Compose file discovery"
		}

		report.line("Compose", fmt.Sprintf("%s (%s)", config.Directory, files))

		if compose.ProjectName != "" {
			report.line("Compose name", compose.ProjectName)
		}

		for _, alias := range sortedKeys(compose.Targets) {
			report.line("Compose target", alias+" → "+compose.Targets[alias])
		}
	}

	if cloudRun := config.CloudRun; cloudRun != nil {
		report.line("Cloud Run", fmt.Sprintf("%s (%s)", cloudRun.Project, cloudRun.Region))

		for _, alias := range sortedKeys(cloudRun.Targets) {
			report.line("Cloud Run target", alias+" → "+cloudRun.Targets[alias])
		}
	}

	if kubernetes := config.Kubernetes; kubernetes != nil {
		report.line("Kubernetes", fmt.Sprintf("%s (%s)", kubernetes.Context, kubernetes.Namespace))

		if kubernetes.Selector != "" {
			report.line("Kubernetes selector", kubernetes.Selector)
		}

		for _, alias := range sortedKeys(kubernetes.Targets) {
			target, err := kubernetes.Target(alias)

			if err != nil {
				return err
			}

			report.line("Kubernetes target", alias+" → "+target.Selector)

			if target.Controller != "" {
				report.line("  Controller", target.Controller)
			}

			if target.Container != "" {
				report.line("  Container", target.Container)
			}
		}
	}

	for _, alias := range sortedKeys(config.Deployments.Terraform) {
		module := config.Deployments.Terraform[alias]
		state := "backend state"

		if module.State != "" {
			state = "state " + module.State
		}

		report.line("Terraform", fmt.Sprintf("%s (%s, %s)", alias, module.Directory, state))
	}

	for _, alias := range sortedKeys(config.Deployments.Helm) {
		release := config.Deployments.Helm[alias]
		report.line("Helm release", fmt.Sprintf("%s → %s (%s)", alias, release.Name, release.Chart))
	}

	for _, alias := range sortedKeys(config.Deployments.Workflows) {
		report.line("Deployment", alias)

		for _, step := range config.Deployments.Workflows[alias] {
			switch {
			case step.Terraform != "":
				report.line("  Terraform", step.Terraform+workflowActionLabel(step.Action))
			case step.Helm != "":
				report.line("  Helm", step.Helm+workflowActionLabel(step.Action))
			default:
				report.line("  Task", step.Task)
			}
		}
	}

	for _, action := range sortedKeys(config.Deployments.Lifecycle) {
		report.line("Environment", action+" → "+config.Deployments.Lifecycle[action])
	}

	for _, alias := range sortedKeys(config.Images) {
		target := config.Images[alias]
		report.line("Image", alias)

		if target.BakeFile != "" {
			report.line("  Bake", fmt.Sprintf("%s (%s)", target.BakeFile, target.BakeTarget))
		}

		if promotion := target.Promote; promotion != nil {
			report.line("  Promotion", promotion.From+" → "+promotion.To)
		}
	}

	for _, alias := range sortedKeys(config.Databases) {
		db := config.Databases[alias]
		report.line("Database", fmt.Sprintf("%s (%s, %s:%d/%s)", alias, db.Dialect, db.Host, db.TCPPort(), db.Name))

		if db.MigrationsDirectory != "" {
			report.line("  Migrations", db.MigrationsDirectory)
		}

		switch {
		case db.Proxy == nil:
		case db.Proxy.CloudSQL != nil:
			cloud := db.Proxy.CloudSQL
			report.line("  Proxy", fmt.Sprintf("Cloud SQL %s/%s/%s", cloud.Project, cloud.Region, cloud.Instance))
		case db.Proxy.Kubernetes != nil:
			kube := db.Proxy.Kubernetes
			report.line("  Proxy", fmt.Sprintf("Kubernetes %s:%d", kube.Target, kube.Port))
		}
	}

	for _, alias := range sortedKeys(config.Secrets) {
		ref := config.Secrets[alias]

		switch {
		case ref.Google != nil:
			report.line("Secret", fmt.Sprintf("%s (Google Secret Manager %s/%s)", alias, ref.Google.Project, ref.Google.Name))
		case ref.Kubernetes != nil:
			report.line("Secret", fmt.Sprintf("%s (Kubernetes %s/%s)", alias, ref.Kubernetes.Name, ref.Kubernetes.Key))
		}
	}

	for _, name := range sortedKeys(config.Tasks) {
		task := config.Tasks[name]
		execution := "host"

		if image := task.Image; image != "" {
			execution = image
		}

		report.line("Task", fmt.Sprintf("%s (%s, %s) [%s]", name, task.Directory(config.Directory), execution, strings.Join(task.Sources, " + ")))

		if len(task.SecretEnv) > 0 {
			report.line("  Secret env", strings.Join(task.SecretEnv, ", "))
		}

		for _, variable := range sortedKeys(task.SecretRefs) {
			report.line("  Secret ref", variable+" → "+task.SecretRefs[variable])
		}
	}

	return report.flush()
}

func workflowActionLabel(action string) string {
	if action == "" {
		return ""
	}

	return " (" + action + ")"
}

// migrateConfig evaluates taito-config.sh for each environment and prints
// or writes the converted taito.yaml, with a report on stderr.
func (app *App) migrateConfig(ctx context.Context, options migrateOptions) error {
	path, err := app.legacyConfig(options.file)

	if err != nil {
		return err
	}

	target := filepath.Join(filepath.Dir(path), project.ConfigName)

	if _, err := os.Stat(target); options.write && !options.force && err == nil {
		return fmt.Errorf("%s exists; use --force to replace it", target)
	}

	home, err := os.UserHomeDir()

	if err != nil {
		return err
	}

	evaluator := project.LegacyEvaluator{File: path, Home: home, UserConfig: !options.alone,
		Path: os.Getenv("PATH"), Runner: app.Runner, Timeout: time.Minute}
	migration, err := project.MigrateLegacy(ctx, evaluator, options.environments)

	if err != nil {
		return err
	}

	report := migrationReport(path, migration, app.verbose)

	if migration.Problem != nil {
		report += fmt.Sprintf("error: the converted configuration does not load:\n%v\n", migration.Problem)
	}

	if options.write && migration.Problem == nil {
		err = fsutil.WriteAtomic(target, 0644, func(out io.Writer) error {
			_, err := out.Write(migration.YAML)
			return err
		})
		report += fmt.Sprintf("Wrote %s. It replaces %s for taito; review it and the notes above.\n", target, project.LegacyConfigName)
	} else {
		_, err = app.Stdout.Write(migration.YAML)
	}

	if _, writeErr := io.WriteString(app.Stderr, report); err == nil {
		err = writeErr
	}

	if err == nil && migration.Problem != nil {
		err = errors.New("the converted configuration needs review")
	}

	return err
}

// migrationReport summarizes the notes of a migration by kind, counts first
// and review last, with the notes of the same message on one line. verbose
// lists the settings that a summary note stands for.
func migrationReport(path string, migration project.Migration, verbose bool) string {
	type line struct {
		message         string
		subjects, names []string
	}

	kinds := []string{project.NoteMapped, project.NoteKept, project.NoteDropped, project.NoteReview}
	titles := map[string]string{project.NoteMapped: "Mapped to typed sections", project.NoteKept: "Kept in legacy.variables",
		project.NoteDropped: "Dropped", project.NoteReview: "Review"}
	counts := map[string]int{}
	lines := map[string][]*line{}

	for _, note := range migration.Notes {
		message := note.Message

		if len(note.Environments) > 0 {
			message += " (" + strings.Join(note.Environments, ", ") + ")"
		}

		index := slices.IndexFunc(lines[note.Kind], func(entry *line) bool { return entry.message == message })

		if index < 0 {
			index = len(lines[note.Kind])
			lines[note.Kind] = append(lines[note.Kind], &line{message: message})
		}

		entry := lines[note.Kind][index]
		entry.subjects = append(entry.subjects, note.Subject)
		entry.names = append(entry.names, note.Names...)
		counts[note.Kind] += max(len(note.Names), 1)
	}

	var report strings.Builder

	fmt.Fprintf(&report, "Migrated %s for %s: %d settings in legacy.variables; %d mapped, %d kept, %d dropped, %d to review.\n",
		path, strings.Join(migration.Environments, ", "), migration.Variables, counts[project.NoteMapped], counts[project.NoteKept],
		counts[project.NoteDropped], counts[project.NoteReview])

	for _, kind := range kinds {
		if len(lines[kind]) > 0 {
			fmt.Fprintf(&report, "%s:\n", titles[kind])
		}

		for _, entry := range lines[kind] {
			fmt.Fprintf(&report, "  %s: %s\n", strings.Join(entry.subjects, ", "), entry.message)

			switch {
			case len(entry.names) == 0:
			case verbose:
				fmt.Fprintf(&report, "    %s\n", strings.Join(entry.names, " "))
			default:
				report.WriteString("    (--verbose lists them)\n")
			}
		}
	}

	return report.String()
}
