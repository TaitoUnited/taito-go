package workload

import (
	"fmt"
	"strconv"
	"strings"
)

// Taito instance indexes are zero-based. Only a leading decimal argument
// is consumed, so other arguments are forwarded unchanged.
func TakeInstance(args []string) (int, []string, error) {
	if len(args) == 0 || args[0] == "" || strings.Trim(args[0], "0123456789") != "" {
		return 0, args, nil
	}

	index, err := strconv.ParseUint(args[0], 10, 31)

	if err != nil {
		return 0, nil, fmt.Errorf("invalid instance index %q", args[0])
	}

	return int(index), args[1:], nil
}
