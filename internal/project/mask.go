package project

import (
	"regexp"
	"strings"
)

// credentialPatterns find the credentials in a line of a project file: the
// password of a URL, the value of a setting whose name says that it is a
// credential, and the value of a password option.
var (
	urlPassword = regexp.MustCompile(`(://[^/\s:@]*:)[^@\s/]+(@)`)
	setting     = regexp.MustCompile(
		`(?i)([A-Z0-9_.-]*(?:PASSWORD|PASSWD|SECRET|TOKEN|API_?KEY|ACCESS_?KEY|PRIVATE_?KEY)` +
			`[A-Z0-9_.-]*)(["']?\s*[=:]\s*)("[^"]*"|'[^']*'|[^\s"',;]+)`,
	)
	// variableValue matches a value that starts with a reference to a variable
	// or with a command substitution, which is how a value that is no
	// literal credential is told: $DB_PASSWORD, "${project}-${env}-db".
	variableValue  = regexp.MustCompile(`^["']?\$[A-Za-z_{(]`)
	passwordOption = regexp.MustCompile(`(?i)(--?password[= ])[^\s$]+()`)
)

// describesCredential matches the end of a setting name that says
// something about a credential and is none: token_expiry, secret_name,
// aws_access_key_id, password_file.
var describesCredential = regexp.MustCompile(
	`(?i)[_.-](?:EXPIRY|EXPIRES|EXPIRATION|TTL|TIMEOUT|LIFETIME|LENGTH|SIZE|FILE|PATH|DIR|` +
		`NAME|NAMES|ID|TYPE|METHOD|ENABLED|REQUIRED|ALGORITHM|VERSION|HEADER|URL|ENDPOINT)$`,
)

// MaskCredentials returns line with the credentials that it holds replaced,
// for a report, a checklist or an error: a line of a project file is shown
// to find it, not to copy its values. A reference to a variable, such as
// $DB_PASSWORD, is no credential and stays, and so does the value of a
// setting that describes a credential, such as token_expiry. A value with
// a dollar sign elsewhere, such as pa$$word, is taken as a credential.
func MaskCredentials(line string) string {
	line = urlPassword.ReplaceAllString(line, "${1}[secret]${2}")
	line = setting.ReplaceAllStringFunc(line, func(match string) string {
		parts := setting.FindStringSubmatch(match)

		if describesCredential.MatchString(parts[1]) || parts[3] == "" ||
			variableValue.MatchString(parts[3]) {
			return match
		}

		return parts[1] + parts[2] + "[secret]"
	})

	return passwordOption.ReplaceAllString(line, "${1}[secret]${2}")
}

// MaskCredentialLines is MaskCredentials for each line of text.
func MaskCredentialLines(text string) string {
	lines := strings.Split(text, "\n")

	for i, line := range lines {
		lines[i] = MaskCredentials(line)
	}

	return strings.Join(lines, "\n")
}
