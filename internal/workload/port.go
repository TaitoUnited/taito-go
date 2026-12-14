package workload

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
)

const MaxTCPPort = 65535

func ParseTCPPort(value string) (string, error) {
	port, err := strconv.ParseUint(value, 10, 16)

	if err != nil || port == 0 {
		return "", fmt.Errorf("invalid TCP port %q, expected 1–%d", value, MaxTCPPort)
	}

	return strconv.FormatUint(port, 10), nil
}

var forwardInstance = regexp.MustCompile(`^[0-9]{1,9}$`)

// ParseForward parses the arguments of forward: [INDEX] LOCAL_PORT
// [REMOTE_PORT]. With two
// arguments, a one-digit first argument is the instance index.
func ParseForward(args []string) (instance int, local, remote string, err error) {
	if len(args) == 3 ||
		len(args) == 2 && len(args[0]) == 1 && args[0][0] >= '0' && args[0][0] <= '9' {
		if !forwardInstance.MatchString(args[0]) {
			return 0, "", "", errors.New("forward instance must be a non-negative index")
		}

		instance, _ = strconv.Atoi(args[0])
		args = args[1:]
	}

	if len(args) < 1 || len(args) > 2 {
		return 0, "", "", errors.New(
			"expected forward:TARGET[:ENV] [INDEX] LOCAL_PORT [REMOTE_PORT]",
		)
	}

	local, err = ParseTCPPort(args[0])

	if err == nil {
		remote, err = ParseTCPPort(args[len(args)-1])
	}

	if err != nil {
		return 0, "", "", errors.New("forward ports must be between 1 and 65535")
	}

	return instance, local, remote, nil
}
