package project

import "regexp"

// credentialPatterns find the credentials in a line of a project file: the
// password of a URL, the value of a setting whose name says that it is a
// credential, and the value of a password option.
var credentialPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(://[^/\s:@]*:)[^@\s/]+(@)`),
	regexp.MustCompile(
		`(?i)([A-Z0-9_.-]*(?:PASSWORD|PASSWD|SECRET|TOKEN|API_?KEY|ACCESS_?KEY|PRIVATE_?KEY)` +
			`[A-Z0-9_.-]*["']?\s*[=:]\s*)(?:"[^"$]+"|'[^'$]+'|[^\s"'$,;]+)()`,
	),
	regexp.MustCompile(`(?i)(--?password[= ])[^\s$]+()`),
}

// MaskCredentials returns line with the credentials that it holds replaced,
// for a report or a checklist: a line of a project file is shown to find
// it, not to copy its values. A reference to a variable, such as
// $DB_PASSWORD, is no credential and stays.
func MaskCredentials(line string) string {
	for _, pattern := range credentialPatterns {
		line = pattern.ReplaceAllString(line, "${1}[secret]${2}")
	}

	return line
}
