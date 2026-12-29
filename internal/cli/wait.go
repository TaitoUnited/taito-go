package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

const (
	// waitBodyLimit is how much of an answer --contains reads.
	waitBodyLimit = 1 << 20
	// waitRequestTimeout is how long one request may take.
	waitRequestTimeout = 15 * time.Second
)

// underLink returns the address of path under the URL of a link. The
// query of path, if it has one, replaces that of the link.
func underLink(link, path string) (string, error) {
	if path == "" {
		return link, nil
	}

	base, err := url.Parse(link)

	if err != nil {
		return "", err
	}

	under, query, asked := strings.Cut(path, "?")
	joined := base.JoinPath(under)

	if asked {
		joined.RawQuery = query
	}

	return joined.String(), nil
}

// waitOptions are the options of wait.
type waitOptions struct {
	timeout  time.Duration
	interval time.Duration
	path     string
	contains string
}

// waitTarget is one address that wait polls.
type waitTarget struct {
	Link string `json:"link"`
	URL  string `json:"url"`
	// last is the latest answer, or why there was none.
	last string
	done bool
}

// waitPlan is the plan of wait.
type waitPlan struct {
	SchemaVersion int          `json:"schemaVersion"`
	ConfigPath    string       `json:"configPath"`
	Environment   string       `json:"environment,omitempty"`
	Targets       []waitTarget `json:"targets"`
	Contains      string       `json:"contains,omitempty"`
	Timeout       string       `json:"timeout"`
	Interval      string       `json:"interval"`
}

func (app *App) waitCommand() *cobra.Command {
	options := waitOptions{timeout: 10 * time.Minute, interval: 5 * time.Second}

	return app.command(spec{
		use:   "wait LINK [LINK ...]",
		short: "Wait until links of the project answer",
		long: "Wait asks the URL of each link of taito.yaml, as the selected environment overrides it, until\n" +
			"every one answers with a status from 200 to 299, and fails when they do not in time. Use it\n" +
			"after a deployment, before tests that need the environment: a new host name behind a load\n" +
			"balancer answers only once its certificate and routing are in place.\n\n" +
			"A redirect is not followed and does not count as an answer, so a link must name the address\n" +
			"that answers itself.\n\n" +
			"Options:\n\n" +
			"  - --path asks a path under each URL, such as /healthz, which may have a query. A link can\n" +
			"    have a path of its own, as in client:/uptimez, and the same link may be given with\n" +
			"    several paths. All of them share the one timeout.\n" +
			"  - --contains also needs the text in the first megabyte of the answer, such as the commit\n" +
			"    that a version endpoint reports, so that the previous release does not pass for the new\n" +
			"    one.\n" +
			"  - --timeout and --interval take durations such as 90s and 10m.",
		example: examples(
			rootName+" wait --env dev app",
			"# Wait until the server reports the commit of the deployment",
			rootName+" wait --env prod --path /api/version --contains \"$GITHUB_SHA\" --timeout 15m app",
			"# Print what it would ask",
			"# Two paths of one site, under one timeout",
			rootName+" wait --env dev client:/uptimez client:/api/uptimez",
			rootName+" wait --env dev --plan app admin",
		),
		args:    cobra.MinimumNArgs(1),
		targets: linkTargets,
		plan:    true,
		flags: func(flags *pflag.FlagSet) {
			flags.DurationVar(&options.timeout, "timeout", options.timeout,
				"how long to wait before failing")
			flags.DurationVar(&options.interval, "interval", options.interval,
				"the pause between two rounds of requests")
			flags.StringVar(&options.path, "path", "", "a path under the URL of each link")
			flags.StringVar(&options.contains, "contains", "", "text that the answer must contain")
		},
		runConfig: func(cmd *cobra.Command, args []string, config project.Effective) error {
			if options.timeout <= 0 || options.interval <= 0 {
				return usageErrorf(cmd, "--timeout and --interval must be longer than zero")
			}

			if strings.Contains(options.path, "#") {
				return usageErrorf(cmd, "--path takes a path and a query, not a fragment (#)")
			}

			targets := make([]waitTarget, 0, len(args))

			for _, argument := range slices.Compact(slices.Sorted(slices.Values(args))) {
				// LINK:/PATH asks a path of its own under the link.
				name, path, own := strings.Cut(argument, ":")

				switch {
				case !own:
					path = options.path
				case !strings.HasPrefix(path, "/") || strings.Contains(path, "#"):
					return usageErrorf(
						cmd,
						"%s: the path of a link starts with / and has no fragment (#)",
						argument,
					)
				}

				link, err := configuredLink(config, "wait", name)

				if err != nil {
					return err
				}

				address, err := underLink(link.URL, path)

				if err != nil {
					return fmt.Errorf("link %s with the path %s: %w", name, path, err)
				}

				targets = append(targets, waitTarget{Link: argument, URL: address})
			}

			if app.plan {
				return app.writeWaitPlan(config, targets, options)
			}

			return app.waitFor(cmd.Context(), targets, options)
		},
	})
}

func (app *App) writeWaitPlan(
	config project.Effective,
	targets []waitTarget,
	options waitOptions,
) error {
	plan := waitPlan{
		SchemaVersion: 1,
		ConfigPath:    config.Path,
		Environment:   config.Environment,
		Targets:       targets,
		Contains:      options.contains,
		Timeout:       options.timeout.String(),
		Interval:      options.interval.String(),
	}

	return app.writeValue(plan, func(out io.Writer) error {
		table := &ui.Table{Tones: []ui.Tone{ui.Accent, ui.Muted}}

		for _, target := range targets {
			table.Row(target.Link, ui.Arrow(), target.URL)
		}

		need := "a status from 200 to 299"

		if options.contains != "" {
			need += fmt.Sprintf(" and %q in the answer", options.contains)
		}

		return ui.Write(out,
			ui.Text(fmt.Sprintf(
				"Would ask every %s, for up to %s, until each answers with %s:",
				options.interval, options.timeout, need,
			)),
			table,
		)
	})
}

// waitFor polls targets until every one answers, or the timeout passes.
func (app *App) waitFor(ctx context.Context, targets []waitTarget, options waitOptions) error {
	client := &http.Client{
		// One address that hangs must not keep the others from being asked.
		Timeout: waitRequestTimeout,
		// A redirect to a page that answers is not the address answering.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	ctx, cancel := context.WithTimeout(ctx, options.timeout)

	defer cancel()

	for {
		waiting := 0

		for index := range targets {
			target := &targets[index]

			if target.done {
				continue
			}

			last, done := ask(ctx, client, target.URL, options.contains)

			// A request that the timeout cut says nothing about the address.
			if done || ctx.Err() == nil || target.last == "" {
				target.last, target.done = last, done
			}

			if !target.done {
				waiting++

				continue
			}

			if err := ui.Write(app.Stderr, ui.Text(fmt.Sprintf(
				"%s answers: %s", target.Link, target.URL,
			))); err != nil {
				return err
			}
		}

		if waiting == 0 {
			return nil
		}

		select {
		case <-ctx.Done():
			return waitFailure(ctx, targets, options)
		case <-time.After(options.interval):
		}
	}
}

func waitFailure(ctx context.Context, targets []waitTarget, options waitOptions) error {
	// An interrupt, as opposed to the timeout of wait itself.
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return context.Cause(ctx)
	}

	var late []string

	for _, target := range targets {
		if !target.done {
			late = append(late, fmt.Sprintf("%s (%s): %s", target.Link, target.URL, target.last))
		}
	}

	return fmt.Errorf("no answer in %s from %s", options.timeout, strings.Join(late, "; "))
}

// ask requests address once. It returns what the answer was and whether
// it is the answer that wait needs.
func ask(ctx context.Context, client *http.Client, address, contains string) (string, bool) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)

	if err != nil {
		return err.Error(), false
	}

	response, err := client.Do(request)

	if err != nil {
		var failure *url.Error

		if errors.As(err, &failure) {
			err = failure.Err
		}

		return err.Error(), false
	}

	defer response.Body.Close()

	if response.StatusCode < 200 || response.StatusCode > 299 {
		return "status " + response.Status, false
	}

	if contains == "" {
		return "status " + response.Status, true
	}

	body, err := io.ReadAll(io.LimitReader(response.Body, waitBodyLimit+1))

	if err != nil {
		return err.Error(), false
	}

	if !strings.Contains(string(body), contains) {
		where := "the answer"

		if len(body) > waitBodyLimit {
			where = "the first megabyte of the answer"
		}

		return fmt.Sprintf("status %s without %q in %s", response.Status, contains, where), false
	}

	return "status " + response.Status, true
}
