package database

import (
	"fmt"
	"regexp"
)

var legacyIdentifier = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$`)

// postgresMaintenance returns the maintenance database that the statements
// on database run in: configured, or postgres by default.
func postgresMaintenance(configured, database string) (string, error) {
	maintenance := configured

	if maintenance == "" {
		maintenance = "postgres"
	}

	if !legacyIdentifier.MatchString(maintenance) || maintenance == database {
		return "", fmt.Errorf(
			"choose a valid PostgreSQL maintenance database other than %q",
			database,
		)
	}

	return maintenance, nil
}
