package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// timingsVariable turns --timings on for every command, as for the
// commands of a CI job.
const timingsVariable = "TAITO_TIMINGS"

// timingsWanted tells whether the command reports the time of its
// external programs.
func (app *App) timingsWanted(cmd *cobra.Command) bool {
	// The option decides when it is given, also as --timings=false.
	if flag := cmd.Flags().Lookup("timings"); flag != nil && flag.Changed {
		return app.timed
	}

	switch strings.ToLower(os.Getenv(timingsVariable)) {
	case "1", "true", "yes":
		return true
	}

	return false
}

// timingsReport is the report of --timings as JSON.
type timingsReport struct {
	Timings []programTiming `json:"timings"`
	// OtherSeconds is the time when no program ran: Taito itself and its
	// waits, such as the pauses between two requests.
	OtherSeconds float64 `json:"otherSeconds"`
	TotalSeconds float64 `json:"totalSeconds"`
}

type programTiming struct {
	Program string  `json:"program"`
	Runs    int     `json:"runs"`
	Seconds float64 `json:"seconds"`
}

// writeTimings prints how long the external programs of the command took,
// on stderr: as a table, or as one line of JSON where errors are JSON too.
// Programs that ran at the same time count each in full, so their sum can
// pass the total; the rest is the time when none of them ran. A command
// that ran no program has nothing to report.
func (app *App) writeTimings(started time.Time, asJSON bool) {
	if app.timings == nil || len(app.timings.Entries()) == 0 {
		return
	}

	total := time.Since(started)
	other := total - app.timings.Busy()
	report := timingsReport{Timings: []programTiming{}, TotalSeconds: seconds(total)}
	table := &ui.Table{Indent: "  ", Tones: []ui.Tone{ui.Plain, ui.Muted, ui.Plain}}

	for _, entry := range app.timings.Entries() {
		report.Timings = append(report.Timings, programTiming{
			Program: entry.Program, Runs: entry.Runs, Seconds: seconds(entry.Duration),
		})
		table.Row(entry.Program, countNoun(entry.Runs, "run"), shortSeconds(entry.Duration))
	}

	if other = max(other, 0); other >= 50*time.Millisecond {
		table.Row("other", "", shortSeconds(other))
	}

	report.OtherSeconds = seconds(other)

	table.Row("total", "", shortSeconds(total))

	if asJSON {
		if line, err := json.Marshal(report); err == nil {
			fmt.Fprintln(app.Stderr, string(line))
		}

		return
	}

	_ = ui.Write(app.Stderr, ui.Heading("Timings"), table)
}

func seconds(duration time.Duration) float64 {
	return float64(duration.Round(time.Millisecond)) / float64(time.Second)
}

func shortSeconds(duration time.Duration) string {
	return fmt.Sprintf("%.1fs", duration.Seconds())
}

// timed adds the timings to the runner of app.
func (app *App) timeRunner(cmd *cobra.Command) {
	if !app.timingsWanted(cmd) || app.plan || app.nested || app.checkOnly {
		return
	}

	app.timings = &process.Timings{}
	app.Runner = process.Timed(app.Runner, app.timings)
}
