package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// promoteOptions are the options of the promote command.
type promoteOptions struct {
	from  string
	check bool
	watch bool
	yes   bool
}

func (app *App) promoteCommand() *cobra.Command {
	var options promoteOptions

	return app.command(spec{
		use:    "promote",
		short:  "Promote the branch of another environment to the branch of an environment",
		args:   cobra.NoArgs,
		plan:   true,
		remote: true,
		long: "Promote is for a project whose CI/CD deploys an environment when its Git branch gets\n" +
			"commits. It moves the branch of the selected environment to the commit of the branch of\n" +
			"the environment that promote.from names, such as dev to prod, so that the pipeline of the\n" +
			"selected environment deploys what the other one has tested. Both environments need a\n" +
			"branch setting in taito.yaml.\n\n" +
			"Before it changes anything, promote fetches both branches, requires that the branch can\n" +
			"move forward without a merge, asks the CI/CD service what promote.requires names, and\n" +
			"shows the commits and the number of changed files. It then asks the question of every\n" +
			"check of promote.checks whose files changed, and for a final confirmation. The push names\n" +
			"the exact commit that you reviewed and is refused when either branch moved in between.\n" +
			"Nothing is merged or checked out: the files of your working directory stay as they are.\n\n" +
			"--check stops after the summary. --watch follows the pipeline of the branch after the\n" +
			"push. --plan prints the commands without running any. A push whose result could not be\n" +
			"read is reported as uncertain: look at the branch before you run promote again.",
		example: examples(
			rootName+" promote --env prod",
			"# Show what would be promoted, without promoting",
			rootName+" promote --env prod --check",
			"# Promote from another environment than promote.from",
			rootName+" promote --env prod --from test",
			"# Follow the pipeline after the push",
			rootName+" promote --env prod --watch",
		),
		flags: func(flags *pflag.FlagSet) {
			flags.StringVar(
				&options.from,
				"from",
				"",
				"the environment to promote from, instead of promote.from",
			)
			flags.BoolVar(
				&options.check,
				"check",
				false,
				"run the checks and show what would be promoted, without promoting",
			)
			flags.BoolVar(&options.watch, "watch", false, "follow the pipeline after the push")
			flags.BoolVar(&options.yes, "yes", false, "confirm the promotion without asking")
		},
		runConfig: func(cmd *cobra.Command, _ []string, config project.Effective) error {
			return app.promote(cmd, config, options)
		},
	})
}

// promotion is one promotion: where from, where to, and what the checks
// found.
type promotion struct {
	config   project.Effective
	settings project.Promote
	// from is the environment that is promoted, and source and target the
	// branches of from and of the selected environment.
	from, source, target string
	remote               string
	watch                bool

	// commit is the commit of source and previous the commit of target,
	// as fetched.
	commit, previous string
	commits          int
	files            []string
	// flagged are the checks whose files changed.
	flagged []project.PromoteCheck
	// run is the workflow run that the gate accepted, or nil without one.
	run *actionsRun
	// compare is the address of the page that compares the two commits
	// on the hosting service of the remote, or empty.
	compare string
	// pipelines is the address of the page that lists the pipeline runs
	// of the target branch on that service, or empty.
	pipelines string
}

// commitPattern is the name of a commit as Git prints it.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// promoteWatchInterval is the time between two looks at the pipeline, and
// promoteWatchTimeout how long promote follows it; tests shorten them.
var (
	promoteWatchInterval = 15 * time.Second
	promoteWatchTimeout  = 2 * time.Hour
)

func (app *App) promote(
	cmd *cobra.Command,
	config project.Effective,
	options promoteOptions,
) error {
	promotion, err := app.newPromotion(cmd, config, options)

	if err != nil {
		return err
	}

	if app.plan {
		return app.writePlan(promotion.plan(app))
	}

	if ciMode() {
		return usageErrorf(
			cmd,
			"promote is run by a person, who reviews what is promoted. In CI/CD, push the branch "+
				"with git instead",
		)
	}

	ctx := cmd.Context()

	found, err := app.preparePromotion(ctx, &promotion)

	if err != nil {
		return err
	}

	if !found {
		return ui.Write(app.Stdout, ui.Status{Tone: ui.Good, Text: fmt.Sprintf(
			"%s and %s are at the same commit. Nothing to promote.",
			promotion.source, promotion.target,
		)})
	}

	if err := app.showPromotion(ctx, promotion); err != nil {
		return err
	}

	if options.check {
		return ui.Write(app.Stdout, ui.Text(fmt.Sprintf(
			"Checked only: %s was not changed. Run '%s promote --env %s' to promote.",
			promotion.target, rootName, config.Environment,
		)))
	}

	if err := app.confirmPromotion(cmd, promotion, options.yes); err != nil {
		return err
	}

	if err := app.pushPromotion(ctx, promotion); err != nil {
		return err
	}

	if err := ui.Write(app.Stdout, ui.Status{Tone: ui.Good, Text: fmt.Sprintf(
		"Promoted %s to %s: %s is at %s",
		promotion.from, ui.Warn.Render(config.Environment),
		promotion.target, short(promotion.commit),
	)}); err != nil {
		return err
	}

	if promotion.watch {
		return app.watchPromotion(ctx, promotion)
	}

	// Where to look: the runs of the pipeline, without waiting for the new
	// one to appear, and the environment itself.
	links := &ui.Fields{Tree: true}

	if promotion.pipelines != "" {
		links.Toned(ui.Link, "Pipeline", promotion.pipelines)
	}

	if address := promotion.link(); address != "" {
		links.Toned(ui.Link, "Link", address)
	}

	if links.Empty() {
		return ui.Write(app.Stdout, ui.Text(ui.Muted.Render(
			"The pipeline of "+promotion.target+" deploys it. Check that it succeeds.",
		)))
	}

	return ui.Write(app.Stdout, ui.Text(""), ui.Heading("Check the deployment"), links)
}

// newPromotion reads what to promote from the settings and the options.
func (app *App) newPromotion(
	cmd *cobra.Command,
	config project.Effective,
	options promoteOptions,
) (promotion, error) {
	var settings project.Promote

	if config.Promote != nil {
		settings = *config.Promote
	}

	from := options.from

	if from == "" {
		from = settings.From
	}

	switch {
	case config.Branch == "":
		return promotion{}, fmt.Errorf(
			"the %s environment has no branch: set environments.%s.branch in %s",
			config.Environment, config.Environment, config.Path,
		)
	case from == "":
		return promotion{}, usageErrorf(
			cmd,
			"name the environment to promote from with --from, or set environments.%s.promote.from",
			config.Environment,
		)
	case from == config.Environment:
		return promotion{}, usageErrorf(cmd, "--from names the %s environment itself", from)
	case options.watch && options.check:
		return promotion{}, usageErrorf(cmd, "--watch follows a promotion, and --check makes none")
	}

	file, err := app.load()

	if err != nil {
		return promotion{}, err
	}

	source, err := file.Resolve(from)

	if err != nil {
		return promotion{}, err
	}

	watch := options.watch || settings.Watch

	switch {
	case source.Branch == "":
		return promotion{}, fmt.Errorf(
			"the %s environment has no branch: set environments.%s.branch in %s",
			from, from, config.Path,
		)
	case source.Branch == config.Branch:
		return promotion{}, fmt.Errorf(
			"the %s and %s environments have the same branch, %s",
			from,
			config.Environment,
			config.Branch,
		)
	case watch && settings.GitHubActions() == nil:
		return promotion{}, usageErrorf(
			cmd,
			"--watch needs environments.%s.promote.requires.githubActions, which names the "+
				"workflow to follow",
			config.Environment,
		)
	}

	return promotion{
		config: config, settings: settings, from: from, source: source.Branch,
		target: config.Branch, remote: settings.RemoteName(), watch: watch,
	}, nil
}

// git runs git in the project directory and returns its trimmed output.
func (app *App) git(ctx context.Context, promotion promotion, args ...string) (string, error) {
	command := process.New(promotion.config.Directory, slices.Concat([]string{"git"}, args)...)
	out, err := app.Runner.Output(ctx, command, nil)

	return strings.TrimSpace(string(out)), err
}

// exitCode is the exit status of the command that failed with err, or -1.
func exitCode(err error) int {
	var coded interface{ ExitCode() int }

	if errors.As(err, &coded) {
		return coded.ExitCode()
	}

	return -1
}

func (promotion promotion) tracking(branch string) string {
	return "refs/remotes/" + promotion.remote + "/" + branch
}

// fetchArgs fetches both branches into their remote-tracking branches.
func (promotion promotion) fetchArgs(unshallow bool) []string {
	args := []string{"fetch"}

	if unshallow {
		args = append(args, "--unshallow")
	}

	return append(
		args,
		promotion.remote,
		"+refs/heads/"+promotion.source+":"+promotion.tracking(promotion.source),
		"+refs/heads/"+promotion.target+":"+promotion.tracking(promotion.target),
	)
}

// pushArgs moves the target branch to commit. The lease makes the remote
// refuse the push unless the branch still is at previous, and commit is a
// descendant of previous, so that the push is always a fast-forward.
func (promotion promotion) pushArgs(commit, previous string) []string {
	return []string{
		"push", "--porcelain",
		"--force-with-lease=refs/heads/" + promotion.target + ":" + previous,
		promotion.remote,
		commit + ":refs/heads/" + promotion.target,
	}
}

// preparePromotion fetches the branches and runs every check. It returns
// false when the branches are at the same commit.
func (app *App) preparePromotion(ctx context.Context, promotion *promotion) (bool, error) {
	if err := app.progress(
		"Fetching " + promotion.source + " and " + promotion.target,
	); err != nil {
		return false, err
	}

	shallow, err := app.git(ctx, *promotion, "rev-parse", "--is-shallow-repository")

	if err != nil {
		return false, fmt.Errorf("read the Git repository of the project: %w", err)
	}

	if _, err := app.git(ctx, *promotion, promotion.fetchArgs(shallow == "true")...); err != nil {
		return false, fmt.Errorf(
			"fetch %s and %s from %s: %w",
			promotion.source,
			promotion.target,
			promotion.remote,
			err,
		)
	}

	if promotion.commit, err = app.commitOf(ctx, *promotion, promotion.source); err != nil {
		return false, err
	}

	if promotion.previous, err = app.commitOf(ctx, *promotion, promotion.target); err != nil {
		return false, err
	}

	if promotion.commit == promotion.previous {
		return false, nil
	}

	if err := app.requireFastForward(ctx, *promotion); err != nil {
		return false, err
	}

	if promotion.run, err = app.promotionGate(ctx, *promotion); err != nil {
		return false, err
	}

	return true, app.readChanges(ctx, promotion)
}

func (app *App) commitOf(ctx context.Context, promotion promotion, branch string) (string, error) {
	commit, err := app.git(ctx, promotion, "rev-parse", "--verify", promotion.tracking(branch))

	if err != nil || !commitPattern.MatchString(commit) {
		return "", fmt.Errorf(
			"read the commit of %s/%s: %w",
			promotion.remote,
			branch,
			cmpError(err),
		)
	}

	return commit, nil
}

// cmpError is err, or a plain error for output that is no commit.
func cmpError(err error) error {
	if err != nil {
		return err
	}

	return errors.New("git printed no commit")
}

func (app *App) requireFastForward(ctx context.Context, promotion promotion) error {
	_, err := app.git(
		ctx, promotion, "merge-base", "--is-ancestor", promotion.previous, promotion.commit,
	)

	switch {
	case err == nil:
		return nil
	case process.IsInterrupted(ctx, err):
		return err
	case exitCode(err) == 1:
		return fmt.Errorf(
			"%s cannot move forward to %s: it has commits that %s lacks. Bring them into %s first, "+
				"such as with a pull request from %s; promote never forces a branch",
			promotion.target,
			promotion.source,
			promotion.source,
			promotion.source,
			promotion.target,
		)
	default:
		return fmt.Errorf("compare %s and %s: %w", promotion.target, promotion.source, err)
	}
}

// readChanges counts what the promotion brings and finds the checks whose
// files changed.
func (app *App) readChanges(ctx context.Context, promotion *promotion) error {
	span := promotion.previous + ".." + promotion.commit
	count, err := app.git(ctx, *promotion, "rev-list", "--count", span)

	if err != nil {
		return fmt.Errorf("count the commits to promote: %w", err)
	}

	if promotion.commits, err = strconv.Atoi(count); err != nil || promotion.commits < 1 {
		return errors.New("count the commits to promote: git printed no count")
	}

	changed, err := app.git(
		ctx,
		*promotion,
		"diff",
		"--no-renames",
		"--name-only",
		"-z",
		promotion.previous,
		promotion.commit,
	)

	if err != nil {
		return fmt.Errorf("list the files that changed: %w", err)
	}

	promotion.files = slices.DeleteFunc(
		strings.Split(changed, "\x00"), func(file string) bool { return file == "" },
	)

	for _, check := range promotion.settings.Checks {
		if slices.ContainsFunc(promotion.files, check.Matches) {
			promotion.flagged = append(promotion.flagged, check)
		}
	}

	// The address as the configuration has it, before url.insteadOf.
	if address, err := app.git(
		ctx, *promotion, "config", "--get", "remote."+promotion.remote+".url",
	); err == nil {
		// Short ids keep the link on one line of a terminal.
		promotion.compare = compareLink(
			address, short(promotion.previous), short(promotion.commit),
		)
		promotion.pipelines = pipelinesLink(
			address, promotion.target, promotion.settings.GitHubActions(),
		)
	}

	return nil
}

// hostedAddress matches the address of a repository on a hosting service,
// as HTTPS, SSH or the short SSH form. Its user information is left out.
var hostedAddress = regexp.MustCompile(
	`^(?:https://(?:[^@/]+@)?|ssh://git@|git@)(github\.com|gitlab\.com|bitbucket\.org)[:/]` +
		`([A-Za-z0-9_.-]+(?:/[A-Za-z0-9_.-]+)+)/?$`,
)

// pipelinesLink returns the address of the page that lists the pipeline
// runs of branch in the repository at address, newest first, or nothing
// for a remote on another service. On GitHub it lists the runs of the
// workflow that actions names, and of every workflow without one.
func pipelinesLink(address, branch string, actions *project.PromoteGitHubActions) string {
	match := hostedAddress.FindStringSubmatch(address)

	if match == nil {
		return ""
	}

	repository := "https://" + match[1] + "/" + strings.TrimSuffix(match[2], ".git")

	switch match[1] {
	case "gitlab.com":
		return repository + "/-/pipelines?ref=" + url.QueryEscape(branch)
	case "bitbucket.org":
		return repository + "/pipelines/results/branch/" + url.PathEscape(branch) + "/page/1"
	}

	page := repository + "/actions"

	if actions != nil && actions.Workflow != "" {
		page += "/workflows/" + url.PathEscape(actions.Workflow)
	}

	return page + "?query=" + url.QueryEscape("branch:"+branch)
}

// compareLink returns the address of the page that compares two commits
// of the repository at address, on GitHub, GitLab or Bitbucket, or nothing
// for another remote. An address may carry credentials, so it is never
// shown as it is.
func compareLink(address, previous, commit string) string {
	match := hostedAddress.FindStringSubmatch(address)

	if match == nil {
		return ""
	}

	repository := "https://" + match[1] + "/" + strings.TrimSuffix(match[2], ".git")

	switch match[1] {
	case "gitlab.com":
		return repository + "/-/compare/" + previous + "..." + commit
	case "bitbucket.org":
		return repository + "/branches/compare/" + commit + "%0D" + previous
	default:
		return repository + "/compare/" + previous + "..." + commit
	}
}

func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}

	return commit
}

func plural(count int, word string) string {
	if count == 1 {
		return "1 " + word
	}

	return strconv.Itoa(count) + " " + word + "s"
}

// progress prints what promote is doing, on stderr.
func (app *App) progress(text string) error {
	return ui.Write(app.Stderr, ui.Text(ui.Muted.Render(text+" ...")))
}

// printable drops the control characters of text that came from outside,
// such as the subject of a commit.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}

		return r
	}, text)
}

// showPromotion prints the summary of what would be promoted.
func (app *App) showPromotion(ctx context.Context, promotion promotion) error {
	fields := &ui.Fields{Tree: ui.Terminal(app.Stdout)}
	fields.Add("From", promotion.from+" ("+promotion.source+") at "+promotion.commit)
	fields.Add(
		"To",
		ui.Warn.Render(
			promotion.config.Environment,
		)+" ("+promotion.target+") at "+promotion.previous,
	)

	if address := promotion.link(); address != "" {
		fields.Toned(ui.Link, "Link", address)
	}

	fields.Add(
		"Changes",
		plural(promotion.commits, "commit")+", "+plural(len(promotion.files), "file"),
	)

	switch actions := promotion.settings.GitHubActions(); {
	case actions == nil:
		fields.Toned(ui.Warn, "Pipeline", "not checked: promote.requires names no CI/CD service")
	case promotion.run != nil:
		fields.Toned(ui.Good, "Pipeline", actions.Workflow+" succeeded for this commit")
	}

	for _, check := range promotion.settings.Checks {
		if slices.ContainsFunc(promotion.flagged, func(flagged project.PromoteCheck) bool {
			return flagged.Name == check.Name
		}) {
			fields.Toned(ui.Warn, check.Name, "changed")
		} else {
			fields.Add(check.Name, "no changes")
		}
	}

	const shown = 8

	log, err := app.git(
		ctx, promotion, "log", "--max-count="+strconv.Itoa(shown), "--format=%H%x09%s",
		promotion.previous+".."+promotion.commit,
	)

	if err != nil {
		return fmt.Errorf("list the commits to promote: %w", err)
	}

	var commits []string

	for _, line := range strings.Split(log, "\n") {
		if commit, subject, found := strings.Cut(line, "\t"); found {
			commits = append(commits, ui.Muted.Render(short(commit))+"  "+printable(subject))
		}
	}

	blocks := []ui.Block{
		ui.Text(ui.Strong.Render("Promote "+promotion.from+" to ") +
			ui.Warn.Render(ui.Strong.Render(promotion.config.Environment))),
		fields,
		ui.Text(""),
		ui.Heading("Commits"),
		ui.Bullets(commits...),
	}

	if more := promotion.commits - shown; more > 0 && promotion.compare != "" {
		blocks = append(blocks, ui.Text(ui.Muted.Render(
			fmt.Sprintf("  and %d more, in the comparison below", more),
		)))
	} else if more > 0 {
		blocks = append(blocks, ui.Text(ui.Muted.Render(fmt.Sprintf(
			"  and %d more: git log %s..%s",
			more,
			short(promotion.previous),
			short(promotion.commit),
		))))
	}

	links := &ui.Fields{}

	if promotion.compare != "" {
		links.Toned(ui.Link, "Compare", promotion.compare)
	}

	if promotion.run != nil && promotion.run.URL != "" {
		links.Toned(ui.Link, "Pipeline run", promotion.run.URL)
	}

	if !links.Empty() {
		blocks = append(blocks, ui.Text(""), links)
	}

	return ui.Write(app.Stdout, append(blocks, ui.Text(""))...)
}

// confirmPromotion asks the questions of the checks whose files changed,
// and then for the promotion itself.
func (app *App) confirmPromotion(cmd *cobra.Command, promotion promotion, yes bool) error {
	if yes {
		return nil
	}

	for _, check := range promotion.flagged {
		confirmed, err := app.ask(cmd, question{text: check.Question(), terminal: true})

		if err != nil {
			return err
		}

		if !confirmed {
			return app.cancelPromotion(promotion, check)
		}
	}

	confirmed, err := app.ask(cmd, question{
		text: fmt.Sprintf(
			"Promote %s (%s) to %s, which moves %s?",
			short(promotion.commit), plural(promotion.commits, "commit"),
			promotion.config.Environment, promotion.target,
		),
		terminal: true,
		mark:     " " + promotion.config.Environment + ",",
	})

	if err != nil || confirmed {
		return err
	}

	return app.cancelPromotion(promotion, project.PromoteCheck{})
}

// cancelPromotion ends a promotion that the person declined, with the
// instructions of the check that was declined.
func (app *App) cancelPromotion(promotion promotion, check project.PromoteCheck) error {
	blocks := []ui.Block{ui.Status{
		Tone: ui.Warn, Text: "Cancelled: " + promotion.target + " was not changed",
	}}

	if instructions := strings.TrimSpace(check.Instructions); instructions != "" {
		blocks = append(blocks, ui.Text(""), ui.Heading(check.Name), ui.Text(instructions))
	}

	_ = ui.Write(app.Stderr, blocks...)

	return errCancelled
}

// link is the address of the link that promote.link names.
func (promotion promotion) link() string {
	return promotion.config.Links[promotion.settings.Link].URL
}

// remoteCommits reads the commits of both branches from the remote itself.
func (app *App) remoteCommits(ctx context.Context, promotion promotion) (map[string]string, error) {
	out, err := app.git(
		ctx, promotion, "ls-remote", promotion.remote,
		"refs/heads/"+promotion.source, "refs/heads/"+promotion.target,
	)

	if err != nil {
		return nil, err
	}

	commits := map[string]string{}

	for _, line := range strings.Split(out, "\n") {
		commit, ref, found := strings.Cut(line, "\t")

		if found && commitPattern.MatchString(commit) {
			commits[strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")] = commit
		}
	}

	return commits, nil
}

// pushPromotion checks that nothing moved since the review and pushes.
func (app *App) pushPromotion(ctx context.Context, promotion promotion) error {
	if err := app.progress("Checking that nothing changed since the review"); err != nil {
		return err
	}

	commits, err := app.remoteCommits(ctx, promotion)

	if err != nil {
		return fmt.Errorf("read the branches of %s: %w", promotion.remote, err)
	}

	if commits[promotion.source] != promotion.commit ||
		commits[promotion.target] != promotion.previous {
		return fmt.Errorf(
			"%s or %s changed since the review. Nothing was promoted: run the command again and "+
				"review what it shows",
			promotion.source, promotion.target,
		)
	}

	if promotion.run != nil {
		run, err := app.promotionGate(ctx, promotion)

		if err != nil {
			return err
		}

		if run == nil || run.ID != promotion.run.ID || run.Attempt != promotion.run.Attempt {
			return errors.New(
				"the pipeline of the commit ran again since the review. Nothing was promoted: " +
					"run the command again and review what it shows",
			)
		}
	}

	if err := app.progress(
		"Moving " + promotion.target + " to " + short(promotion.commit),
	); err != nil {
		return err
	}

	out, err := app.git(ctx, promotion, promotion.pushArgs(promotion.commit, promotion.previous)...)

	if err == nil {
		return nil
	}

	// The remote said no: nothing changed.
	if reason := rejection(out, promotion.target); reason != "" {
		return fmt.Errorf(
			"the push to %s was rejected: %s. Nothing was promoted; a protected branch may need a "+
				"pull request instead",
			promotion.target, reason,
		)
	}

	// A push that fails without a rejection may have arrived: ask the remote.
	commits, lookErr := app.remoteCommits(context.WithoutCancel(ctx), promotion)

	switch {
	case lookErr == nil && commits[promotion.target] == promotion.commit:
		return nil
	case lookErr == nil && commits[promotion.target] == promotion.previous:
		return fmt.Errorf(
			"the push to %s failed and the branch did not move: %w",
			promotion.target,
			err,
		)
	default:
		return fmt.Errorf(
			"the result of the push is not known: %s may or may not be at %s. Look at the branch "+
				"and its pipeline before you run promote again: %w",
			promotion.target, short(promotion.commit), err,
		)
	}
}

// rejection returns why the remote rejected the push of branch, from the
// output of git push --porcelain, or nothing when it did not say so.
func rejection(output, branch string) string {
	for _, line := range strings.Split(output, "\n") {
		parts := strings.Split(line, "\t")

		if len(parts) == 3 && parts[0] == "!" &&
			strings.HasSuffix(parts[1], ":refs/heads/"+branch) {
			return printable(parts[2])
		}
	}

	return ""
}

// plan lists the commands of a promotion. The commits are known only
// after the fetch, so the plan names them COMMIT and PREVIOUS.
func (promotion promotion) plan(app *App) processPlan {
	directory := promotion.config.Directory
	commands := []process.Command{
		process.New(directory, slices.Concat([]string{"git"}, promotion.fetchArgs(false))...),
		process.New(
			directory, "git", "merge-base", "--is-ancestor",
			promotion.tracking(promotion.target), promotion.tracking(promotion.source),
		),
	}
	notes := map[int][]string{
		0: {"reads the commits of both branches: COMMIT of " + promotion.source +
			" and PREVIOUS of " + promotion.target},
		1: {"fails when " + promotion.target + " cannot move forward to " + promotion.source},
	}

	if actions := promotion.settings.GitHubActions(); actions != nil {
		notes[len(commands)] = []string{"the latest run must have succeeded" + jobNote(actions)}
		commands = append(
			commands,
			process.New(directory, ghRuns(actions.Workflow, "COMMIT", promotion.source)...),
		)

		if actions.Idle {
			notes[len(commands)] = []string{"no run may be in progress"}
			commands = append(
				commands, process.New(directory, ghRuns(actions.Workflow, "", promotion.target)...),
			)
		}
	}

	notes[len(commands)] = []string{"after the summary and your confirmation"}
	commands = append(
		commands,
		process.New(
			directory,
			slices.Concat([]string{"git"}, promotion.pushArgs("COMMIT", "PREVIOUS"))...),
	)

	if promotion.watch {
		actions := promotion.settings.GitHubActions()
		notes[len(commands)] = []string{"repeated until the run of COMMIT is complete"}
		commands = append(
			commands,
			process.New(directory, ghRuns(actions.Workflow, "COMMIT", promotion.target)...),
		)
	}

	loose := []string{fmt.Sprintf(
		"Promotes %s (%s) to %s (%s).",
		promotion.from, promotion.source, promotion.config.Environment, promotion.target,
	)}

	if promotion.settings.GitHubActions() == nil {
		loose = append(
			loose,
			"No pipeline result is checked: promote.requires names no CI/CD service.",
		)
	}

	for _, check := range promotion.settings.Checks {
		loose = append(loose, fmt.Sprintf(
			"Asks %q when files of %s changed.", check.Question(), strings.Join(check.Paths, ", "),
		))
	}

	plan := newProcessPlan(promotion.config, app.planToolsImage(commands), commands)
	plan.Notes, plan.StepNotes, plan.Loose = loose, notes, loose

	return plan
}

func jobNote(actions *project.PromoteGitHubActions) string {
	if actions.Job == "" {
		return ""
	}

	return ", and its job " + actions.Job + " too"
}

// actionsRun is a run of a workflow of GitHub Actions.
type actionsRun struct {
	ID         int64  `json:"id"`
	Attempt    int    `json:"run_attempt"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	URL        string `json:"html_url"`
}

// ghRuns is the gh command that lists the runs of a workflow that pushes
// to branch started, for commit when it is not empty. gh replaces {owner}
// and {repo} with the repository of the working directory.
func ghRuns(workflow, commit, branch string) []string {
	query := "event=push&branch=" + branch + "&per_page=100"

	if commit != "" {
		query = "head_sha=" + commit + "&" + query
	}

	return []string{
		"gh", "api", "repos/{owner}/{repo}/actions/workflows/" + workflow + "/runs?" + query,
	}
}

// gh runs a gh command and decodes its JSON output into value.
func (app *App) gh(ctx context.Context, promotion promotion, value any, argv ...string) error {
	out, err := app.Runner.Output(ctx, process.New(promotion.config.Directory, argv...), nil)

	if err != nil {
		if process.IsInterrupted(ctx, err) {
			return err
		}

		return fmt.Errorf(
			"read GitHub Actions with gh: %w. Check 'gh auth status' and your access to the repository",
			err,
		)
	}

	if err := json.Unmarshal(out, value); err != nil {
		return fmt.Errorf(
			"read GitHub Actions with gh: its answer is not what was expected: %w",
			err,
		)
	}

	return nil
}

// workflowRuns lists the runs of a workflow, the latest first.
func (app *App) workflowRuns(
	ctx context.Context,
	promotion promotion,
	workflow, commit, branch string,
) ([]actionsRun, error) {
	var answer struct {
		Runs []actionsRun `json:"workflow_runs"`
	}

	if err := app.gh(ctx, promotion, &answer, ghRuns(workflow, commit, branch)...); err != nil {
		return nil, err
	}

	slices.SortFunc(answer.Runs, func(left, right actionsRun) int {
		return int(right.ID - left.ID)
	})

	for index := range answer.Runs {
		answer.Runs[index].URL = printable(answer.Runs[index].URL)
	}

	return answer.Runs, nil
}

// promotionGate asks GitHub Actions what promote.requires names. It
// returns the run of the commit, or nil when nothing is required.
func (app *App) promotionGate(ctx context.Context, promotion promotion) (*actionsRun, error) {
	actions := promotion.settings.GitHubActions()

	if actions == nil {
		return nil, nil //nolint:nilnil // no gate is no run and no error
	}

	if err := app.progress("Asking GitHub Actions about " + actions.Workflow); err != nil {
		return nil, err
	}

	runs, err := app.workflowRuns(
		ctx,
		promotion,
		actions.Workflow,
		promotion.commit,
		promotion.source,
	)

	if err != nil {
		return nil, err
	}

	commit := short(promotion.commit)

	switch {
	case len(runs) == 0:
		return nil, fmt.Errorf(
			"%s has not run for %s on %s. Wait for it before you promote",
			actions.Workflow, commit, promotion.source,
		)
	case runs[0].Status != "completed":
		return nil, fmt.Errorf(
			"%s has not finished for %s on %s. Wait for it before you promote: %s",
			actions.Workflow, commit, promotion.source, runs[0].URL,
		)
	case runs[0].Conclusion != "success":
		return nil, fmt.Errorf(
			"%s did not succeed for %s on %s (%s): %s",
			actions.Workflow, commit, promotion.source, runs[0].Conclusion, runs[0].URL,
		)
	}

	run := runs[0]

	if actions.Job != "" {
		if err := app.requireJob(ctx, promotion, run, actions.Job); err != nil {
			return nil, err
		}
	}

	if actions.Idle {
		active, err := app.workflowRuns(ctx, promotion, actions.Workflow, "", promotion.target)

		if err != nil {
			return nil, err
		}

		for _, other := range active {
			if other.Status != "completed" {
				return nil, fmt.Errorf(
					"%s is running on %s. Wait for it before you promote: %s",
					actions.Workflow, promotion.target, other.URL,
				)
			}
		}
	}

	return &run, nil
}

// requireJob requires that the job of run succeeded, in its latest
// attempt.
func (app *App) requireJob(
	ctx context.Context,
	promotion promotion,
	run actionsRun,
	name string,
) error {
	var answer struct {
		Jobs []struct {
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
		} `json:"jobs"`
	}

	if err := app.gh(
		ctx, promotion, &answer, "gh", "api",
		fmt.Sprintf("repos/{owner}/{repo}/actions/runs/%d/jobs?filter=latest&per_page=100", run.ID),
	); err != nil {
		return err
	}

	for _, job := range answer.Jobs {
		if job.Name != name {
			continue
		}

		if job.Conclusion == "success" {
			return nil
		}

		return fmt.Errorf(
			"the job %s did not succeed for %s (%s): %s",
			name, short(promotion.commit), job.Conclusion, run.URL,
		)
	}

	return fmt.Errorf("the run of %s has no job %s: %s", short(promotion.commit), name, run.URL)
}

// watchPromotion follows the run that the push started until it is
// complete, and fails when it did not succeed.
func (app *App) watchPromotion(ctx context.Context, promotion promotion) error {
	actions := promotion.settings.GitHubActions()

	if err := app.progress(
		"Following " + actions.Workflow + " on " + promotion.target + "; Ctrl-C stops following, not the pipeline",
	); err != nil {
		return err
	}

	deadline := time.Now().Add(promoteWatchTimeout)
	announced := false

	for {
		runs, err := app.workflowRuns(
			ctx,
			promotion,
			actions.Workflow,
			promotion.commit,
			promotion.target,
		)

		if err != nil {
			return err
		}

		if len(runs) > 0 {
			run := runs[0]

			if !announced && run.URL != "" {
				announced = true

				if err := ui.Write(
					app.Stdout,
					ui.Text("Pipeline run: "+ui.Link.Render(run.URL)),
				); err != nil {
					return err
				}
			}

			switch {
			case run.Status != "completed":
			case run.Conclusion == "success":
				return ui.Write(app.Stdout, ui.Status{
					Tone: ui.Good, Text: "The pipeline of " + promotion.target + " succeeded",
				})
			default:
				return fmt.Errorf(
					"the pipeline of %s did not succeed (%s): %s",
					promotion.target, run.Conclusion, run.URL,
				)
			}
		}

		if time.Now().After(deadline) {
			return fmt.Errorf(
				"the pipeline of %s is not complete after %s; it is no longer followed",
				promotion.target, promoteWatchTimeout,
			)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(promoteWatchInterval):
		}
	}
}
