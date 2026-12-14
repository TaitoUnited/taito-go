package bridge

import (
	"cmp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// parseLinks returns the global links and the links of the project.
func parseLinks(getenv func(string) string) []project.LinkEntry {
	return project.ParseLinkURLs(getenv("link_global_urls") + " " + getenv("link_urls"))
}

// openLink implements `open NAME` and `link NAME` for the configured links.
// A found link ends the chain; an unknown one fails it.
func (step nativeStep) openLink() error {
	mode, name, _ := strings.Cut(step.getenv("taito_command"), "-")
	quiet := step.getenv("taito_quiet") == "true"
	links := parseLinks(step.getenv)
	index := slices.IndexFunc(links, func(l project.LinkEntry) bool { return l.Command() == name })

	if index < 0 {
		if !quiet {
			step.title()
			step.println("Your configuration does not contain such link as '" + name + "'")
		}

		return ExitStatus(1)
	}

	found := links[index]
	url := convertLink(step.getenv, found.URL)

	if quiet {
		step.println("")
	} else {
		step.title()
	}

	browser := browserCommand(step.getenv, url)

	switch {
	case mode == "open" && browser == "":
		// Only web links open in a browser.
		step.println("Cannot open the link in a browser:", url)
	case mode == "open":
		if !quiet {
			step.println("Opening link " + url)
		}

		if err := step.onHost(browser); err != nil {
			return err
		}
	default:
		if !quiet {
			step.println("Showing link " + found.Label)
		}

		step.println(url)
	}

	return errStopChain
}

// convertLink makes a localhost link reachable from a Docker Toolbox host,
// like taito::convert_link.
func convertLink(getenv func(string) string, url string) string {
	if getenv("taito_host_os") == "windows" && getenv("DOCKER_HOST") != "" {
		return strings.Replace(url, "://localhost", "://192.168.99.100", 1)
	}

	return url
}

// browserCommand returns the host command that opens url, like
// taito::print_browser_command.
func browserCommand(getenv func(string) string, url string) string {
	url = convertLink(getenv, url)

	if !strings.HasPrefix(url, "https://") && !strings.HasPrefix(url, "http://") {
		return ""
	}

	browser := getenv("taito_default_browser")

	switch {
	case getenv("taito_host_os") == "windows":
		return "start " + singleQuote(cmp.Or(browser, "chrome")) + " " + singleQuote(url)
	case getenv("taito_host_os") == "macos" && browser == "chrome":
		return "open -a 'Google Chrome' " + singleQuote(url)
	case getenv("taito_host_os") == "macos" && browser != "":
		return "open -a " + singleQuote(browser) + " " + singleQuote(url)
	case getenv("taito_host_os") == "macos":
		return "open " + singleQuote(url)
	}

	// The Bash helper joined these lines with a line continuation.
	return "\n        " + cmp.Or(
		browser,
		"xdg-open",
	) + " " + singleQuote(
		url,
	) + " ||           if [ -z " + singleQuote(
		browser,
	) + " ]; then\n" +
		"            echo\n            echo TIP: You should probably install 'xdg-utils'.\n            echo\n          fi\n      "
}
