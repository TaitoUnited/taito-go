package cli

import (
	"context"
	"fmt"
	"sync"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// secretCheckWorkers is how many secrets are looked up in their stores at
// the same time: each lookup of a remote store is a call of its tool, which
// takes about a second.
var secretCheckWorkers = 8

// secretsWithValues tells which of items have a value in their stores and
// which have none, both in the order of items. Looking up secrets of remote
// stores takes a while, so it says first how many it checks, with hint
// after the count, such as the option that leaves the check out, and
// returns announced. With
// --verbose it looks them up one by one, so that the commands are printed
// in order.
func (app *App) secretsWithValues(
	ctx context.Context,
	config project.Effective,
	items []secretMethod,
	hint string,
) (existing, missing []secretMethod, announced bool, err error) {
	remote := 0

	for _, item := range items {
		if item.ref.RemoteStore() != "" {
			remote++
		}
	}

	announced = remote > 0

	if announced {
		if err := ui.Write(app.Stderr, ui.Status{Text: fmt.Sprintf(
			"Checking the values of %s of %s%s...",
			countNoun(len(items), "secret"),
			config.Environment,
			hint,
		)}); err != nil {
			return nil, nil, false, err
		}
	}

	workers := secretCheckWorkers

	if app.verbose {
		workers = 1
	}

	providers := app.providers()
	found := make([]bool, len(items))
	problems := make([]error, len(items))
	slots := make(chan struct{}, max(workers, 1))

	var group sync.WaitGroup

	for index, item := range items {
		group.Add(1)

		slots <- struct{}{}

		go func() {
			defer group.Done()
			defer func() { <-slots }()

			_, found[index], problems[index] = providers.FindSecret(ctx, config, item.alias)
		}()
	}

	group.Wait()

	for index, item := range items {
		switch {
		case problems[index] != nil:
			return nil, nil, announced, problems[index]
		case found[index]:
			existing = append(existing, item)
		default:
			missing = append(missing, item)
		}
	}

	return existing, missing, announced, nil
}
