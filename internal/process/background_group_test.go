//go:build !windows

package process

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Stop reaches a helper that the command started and that outlives it.
func TestStopReachesAHelperOfAnExitedCommand(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pid")
	background, err := Start(
		New("", "sh", "-c", `sleep 60 > /dev/null 2>&1 & echo $! > "$0"`, file), IO{},
	)

	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-background.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("the command did not exit")
	}

	data, err := os.ReadFile(file)

	if err != nil {
		t.Fatal(err)
	}

	helper, err := strconv.Atoi(strings.TrimSpace(string(data)))

	if err != nil || syscall.Kill(helper, 0) != nil {
		t.Fatalf("the helper %q is not running: %v", data, err)
	}

	background.Stop(2 * time.Second)

	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		if syscall.Kill(helper, 0) != nil {
			return
		}

		time.Sleep(20 * time.Millisecond)
	}

	_ = syscall.Kill(helper, syscall.SIGKILL)

	t.Error("the helper runs after Stop")
}
