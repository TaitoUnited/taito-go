// Package taitogo holds the files of the repository root that the taito
// binary embeds.
package taitogo

import _ "embed"

// Changelog is CHANGELOG.md: the release notes that "taito version --notes"
// prints, and the source of the version that "taito version" prints.
//
//go:embed CHANGELOG.md
var Changelog []byte
