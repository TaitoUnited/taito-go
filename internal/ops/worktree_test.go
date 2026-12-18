package ops

import (
	"strings"
	"testing"
)

func TestSharedDatabaseName(t *testing.T) {
	if got := SharedDatabaseName("shop", "Fix-Login.2"); got != "shop__fix_login_2" {
		t.Errorf("%q", got)
	}

	long := SharedDatabaseName(strings.Repeat("a", 50), "a-long-worktree-name")
	other := SharedDatabaseName(strings.Repeat("a", 50), "a-long-worktree-nam2")

	if len(long) != 63 || long == other ||
		!strings.HasPrefix(long, strings.Repeat("a", 50)+"__a_lo") {
		t.Errorf("%q, %q", long, other)
	}

	// The names of two worktrees with two databases never meet.
	if first, second := SharedDatabaseName(
		"shop",
		"x-y",
	), SharedDatabaseName(
		"shop_x",
		"y",
	); first == second {
		t.Errorf("%q twice", first)
	}
}
