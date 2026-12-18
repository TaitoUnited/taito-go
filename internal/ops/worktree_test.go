package ops

import (
	"strings"
	"testing"
)

func TestSharedDatabaseName(t *testing.T) {
	if got := SharedDatabaseName("shop", "Fix-Login.2"); got != "shop_fix_login_2" {
		t.Errorf("%q", got)
	}

	long := SharedDatabaseName(strings.Repeat("a", 50), "a-long-worktree-name")
	other := SharedDatabaseName(strings.Repeat("a", 50), "a-long-worktree-nam2")

	if len(long) != 63 || long == other ||
		!strings.HasPrefix(long, strings.Repeat("a", 50)+"_a_lon") {
		t.Errorf("%q, %q", long, other)
	}
}
