package bridge

import (
	"fmt"
	"io"
	"os"
	goruntime "runtime"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// hostOptions are the options of the host launcher.
type hostOptions struct {
	// mode is normal, dev, autocomplete or descriptions.
	mode string
	// shellCommand runs a shell command in the container, after --.
	shellCommand, continueFlag, admin, rootUser bool
	quiet, upgrade                              bool
	organization, project, platform             string
	userMounts                                  []string
	// options are passed on to the runtime in the container.
	options []string
}

// hostKeywords are the launcher options without a dash.
var hostKeywords = map[string]bool{"descriptions": true, "autocomplete": true, "upgrade": true}

// parseOptions reads the launcher options. The first word that is not an
// option starts the command, and everything after it belongs to the command.
func (launch *host) parseOptions(args []string) {
	launch.mode = launcherMode()
	options, command := splitLauncherArgs(
		args,
		func(word string) bool { return hostKeywords[word] },
	)

	for _, option := range options {
		switch option.name {
		case "-m", "--mount":
			launch.userMounts = append(launch.userMounts, option.value)
		case "-d", "--dev":
			launch.mode = "dev"
		case "-q", "--quiet":
			launch.quiet = true
			launch.options = append(launch.options, option.name)
		case "descriptions", "autocomplete":
			launch.mode = option.name
		case "-o", "--organization":
			launch.organization = option.value
		case "-p", "--project":
			launch.project = option.value
		case "-c", "--continue":
			launch.continueFlag = true
		case "-a", "--admin":
			launch.admin = true
		case "-r", "--root":
			launch.rootUser = true
		case "--amd64":
			launch.platform = "linux/amd64"
		case "--arm64":
			launch.platform = "linux/arm64/v8"
		case "upgrade":
			launch.upgrade = true
		case "--":
			launch.shellCommand = true
			launch.options = append(launch.options, option.name)
		default:
			launch.options = append(launch.options, option.name)
		}
	}

	launch.args = command
	setenv("taito_organization_param", launch.organization)
}

// exportHost exports the host user and operating system, and returns the
// operating system.
func (launch *host) exportHost() string {
	uid, gid := fmt.Sprint(os.Getuid()), fmt.Sprint(os.Getgid())
	uname := map[string]string{"darwin": "Darwin", "linux": "Linux"}[goruntime.GOOS]

	if uname == "" {
		uname = launch.output("uname")
	}

	hostOS := "linux"

	switch {
	case strings.Contains(uname, "_NT"):
		hostOS = "windows"
	case uname == "Darwin":
		hostOS = "macos"
	}

	for _, variable := range [][2]string{
		{"taito_host_user", uid + ":" + gid}, {"taito_host_user_uid", uid}, {"taito_host_user_gid", gid},
		{"taito_host_uname", uname}, {"taito_host_os", hostOS},
	} {
		setenv(variable[0], variable[1])
	}

	return hostOS
}

// output returns the trimmed output of a host tool, or "" on failure.
func (launch *host) output(name string) string {
	output, err := launch.runner.Output(launch.ctx, process.New("", name), io.Discard)

	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(output))
}

func dockerPlatformOption(platform string) string {
	if platform == "" {
		return ""
	}

	return "--platform " + platform
}
