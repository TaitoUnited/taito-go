package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/ui"
)

// The times of the approval of a plan: how long a plan waits for the
// person, and how long an approved plan waits for the agent to run it.
const (
	planPendingLifetime  = 24 * time.Hour
	planApprovedLifetime = 15 * time.Minute
)

// planRecord is the plan of a command that an agent wants to run and a
// person has to approve.
type planRecord struct {
	ID string `json:"id"`
	// Root is the directory of the project, and Args the command line
	// without --plan.
	Root string   `json:"root"`
	Args []string `json:"args"`
	// Plan is what the command would run, as --plan prints it.
	Plan    string    `json:"plan"`
	Created time.Time `json:"created"`
	// Approved is until when the approval holds, or zero for a plan that
	// waits for the person.
	Approved time.Time `json:"approved,omitzero"`
}

var planIDPattern = regexp.MustCompile(`^[0-9a-f]{8}$`)

// planID names the plan of a command in the project directory root: the
// same directory and the same plan give the same name, so that a plan
// that changed is another plan.
func planID(root, plan string) string {
	sum := sha256.Sum256([]byte(root + "\x00" + plan))

	return hex.EncodeToString(sum[:4])
}

func planPath(id string) string {
	directory := approvalsDirectory()

	if directory == "" || !planIDPattern.MatchString(id) {
		return ""
	}

	return filepath.Join(directory, "plan-"+id+".json")
}

// readPlan returns the plan of id, if it waits and is not too old.
func readPlan(id string) (planRecord, bool) {
	var record planRecord

	path := planPath(id)

	if path == "" {
		return record, false
	}

	data, err := os.ReadFile(path) //nolint:gosec // The path is built from a checked name.

	if err != nil || json.Unmarshal(data, &record) != nil || record.ID != id {
		return record, false
	}

	if now().After(record.Created.Add(planPendingLifetime)) {
		_ = os.Remove(path)

		return record, false
	}

	return record, true
}

func writePlanRecord(record planRecord) error {
	path := planPath(record.ID)

	if path == "" {
		return fmt.Errorf("no home directory to keep the plan in")
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}

	data, err := json.Marshal(record)

	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0o600)
}

// planlessArgs is the command line args without --plan and --output, as
// far as the options of Taito go: up to a --.
func planlessArgs(args []string) []string {
	var kept []string

	for index := 0; index < len(args); index++ {
		switch arg := args[index]; {
		case arg == "--":
			return append(kept, args[index:]...)
		case arg == "--plan" || arg == "-n" || arg == "--plan=true":
		case arg == "--output" || arg == "-o":
			index++
		case strings.HasPrefix(arg, "--output=") || strings.HasPrefix(arg, "-o="):
		default:
			kept = append(kept, arg)
		}
	}

	return kept
}

// currentPlan runs the command line of app with --plan, and returns what
// it would run, as text, with the command line without --plan.
func (app *App) currentPlan(ctx context.Context) ([]string, string, error) {
	var out bytes.Buffer

	args := planlessArgs(app.args)
	sub := &App{
		Stdin: strings.NewReader(""), Stdout: &out, Stderr: io.Discard,
		Runner: app.rawRunner, Dir: app.Dir, nested: true, cachedPlugins: app.cachedPlugins,
	}

	if err := run(ctx, sub, slices.Concat([]string{"--plan"}, args)); err != nil {
		return args, "", err
	}

	return args, out.String(), nil
}

// expectPlan records the plan of the command line of app, which a person
// has to approve, and returns its name. A plan that is recorded keeps its
// state.
func (app *App) expectPlan(ctx context.Context, root string) (string, error) {
	args, plan, err := app.currentPlan(ctx)

	if err != nil {
		return "", err
	}

	id := planID(root, plan)

	if _, found := readPlan(id); found {
		return id, nil
	}

	return id, writePlanRecord(planRecord{
		ID: id, Root: root, Args: args, Plan: plan, Created: now(),
	})
}

// takePlanApproval tells whether a person approved the plan that the
// command line of app has now, and uses the approval up. id is the name
// of the plan, or empty for a command that cannot plan.
func (app *App) takePlanApproval(ctx context.Context, root string) (bool, string) {
	id, err := app.expectPlan(ctx, root)

	if err != nil {
		return false, ""
	}

	record, found := readPlan(id)

	if !found || record.Approved.IsZero() {
		return false, id
	}

	if now().After(record.Approved) {
		// The approval is too old: the plan waits for the person again.
		record.Approved = time.Time{}
		_ = writePlanRecord(record)

		return false, id
	}

	_ = os.Remove(planPath(id))

	return true, id
}

// approveHint tells an agent how the person approves the plan of id.
func approveHint(id string) string {
	return fmt.Sprintf(
		"Show the person the plan, with --plan, and ask them to run '%s approve %s' in their own "+
			"terminal. Then run the command again, within %d minutes.",
		rootName, id, int(planApprovedLifetime.Minutes()),
	)
}

// notePlan tells an agent that planned a command which a person has to
// approve how the person approves the plan.
func (app *App) notePlan(cmd *cobra.Command, args []string) {
	if !app.plan || app.nested || app.checkOnly {
		return
	}

	if agent, _ := agentDetected(environ()); !agent {
		return
	}

	app.plan = false
	verdict := app.agentVerdict(cmd, args)
	app.plan = true

	if verdict.Decision != agentAsk {
		return
	}

	if id, err := app.expectPlan(cmd.Context(), verdict.root); err == nil {
		writeNote(
			app.Stderr,
			ui.Muted,
			"Plan %s needs the approval of a person: ask them to run '%s approve %s' in their own "+
				"terminal, and then run the command without --plan, within %d minutes.",
			id, rootName, id, int(planApprovedLifetime.Minutes()),
		)
	}
}

func (app *App) approveCommand() *cobra.Command {
	return app.command(spec{
		use:   "approve [PLAN]",
		short: "Approve the plan of a command for an AI agent",
		args:  cobra.MaximumNArgs(1),
		long: "Approve lets an AI agent run one command that the policy for agents makes a person approve.\n" +
			"The agent gets the name of the plan, such as a41f9c2e, when it plans the command or when the\n" +
			"command is refused. Approve shows the project, the command and what it would run, and asks.\n\n" +
			"After a yes the agent runs the command once, within 15 minutes, and only while its plan is the\n" +
			"same: a change of taito.yaml, of an option or of what the command would run makes another plan,\n" +
			"which needs its own approval. Without PLAN it lists the plans that wait.\n\n" +
			"Approve needs a terminal and a person: an agent cannot run it.",
		example: examples(
			rootName+" approve a41f9c2e",
			rootName+" approve",
		),
		run: func(cmd *cobra.Command, args []string) error {
			if agent, _ := agentDetected(environ()); agent {
				return agentRefusal{
					kind:    errorDenied,
					message: "agents may not approve a plan",
					hint:    "Ask the person to run the command in their own terminal.",
				}
			}

			if len(args) == 0 {
				return app.listPlans()
			}

			record, found := readPlan(args[0])

			if !found {
				return fmt.Errorf(
					"no plan %s waits for approval: plans are kept for a day; let the agent plan the command again",
					args[0],
				)
			}

			if !stdinIsTerminal(app.Stdin) {
				return usageErrorf(cmd, "approve needs a terminal: a person approves a plan")
			}

			fields := &ui.Fields{}
			fields.Add("Project", record.Root)
			fields.Add("Command", rootName+" "+strings.Join(record.Args, " "))

			if err := ui.Write(app.Stderr,
				fields, ui.Text(strings.TrimRight(record.Plan, "\n")),
			); err != nil {
				return err
			}

			approved, err := app.ask(cmd, question{
				text: "Let an AI agent run this command once?", terminal: true,
			})

			if err != nil {
				return err
			}

			if !approved {
				_ = ui.Write(app.Stderr, ui.Status{Tone: ui.Warn, Text: "Cancelled"})

				return errCancelled
			}

			record.Approved = now().Add(planApprovedLifetime)

			if err := writePlanRecord(record); err != nil {
				return err
			}

			return ui.Write(app.Stdout, ui.Status{
				Tone: ui.Good,
				Text: fmt.Sprintf("Approved plan %s for %d minutes",
					record.ID, int(planApprovedLifetime.Minutes())),
			})
		},
	})
}

// listPlans prints the plans that wait for approval.
func (app *App) listPlans() error {
	directory := approvalsDirectory()
	entries, _ := os.ReadDir(directory)
	table := ui.Table{Header: []string{"Plan", "State", "Project", "Command"}}
	waiting := 0

	for _, entry := range entries {
		id := strings.TrimSuffix(strings.TrimPrefix(entry.Name(), "plan-"), ".json")
		record, found := readPlan(id)

		if !found {
			continue
		}

		state := "waits"

		if !record.Approved.IsZero() && now().Before(record.Approved) {
			state = "approved"
		}

		waiting++

		table.Row(record.ID, state, record.Root, rootName+" "+strings.Join(record.Args, " "))
	}

	if waiting == 0 {
		return ui.Write(app.Stdout, ui.Text("No plan waits for approval."))
	}

	return ui.Write(app.Stdout, &table)
}
