package database

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/process"
)

func mysqlScript(connection Connection, sql string, binary bool) process.Command {
	command := clientCommand(
		"mysql",
		"",
		"",
		nil,
		connection,
	).With("--protocol=TCP", "--batch", "--skip-force")

	if binary {
		command = command.With("--binary-mode")
	}

	command.Stdin = strings.NewReader(sql)

	return command
}

func validMySQLDatabase(name string) bool {
	return validIdentifier(name) && utf8.RuneCountInString(name) <= 64 &&
		!strings.ContainsAny(name, "\\/.")
}

func mysqlIdentifier(name string) string {
	return "`" + strings.ReplaceAll(name, "`", "``") + "`"
}

// mysqlRole is a managed MySQL user and the privileges it gets on the
// database.
type mysqlRole struct {
	Credentials
	privileges string
}

// mysqlNoBackslashEscapes makes a backslash in a string literal of the
// session an ordinary character, as mysqlLiteral expects.
const mysqlNoBackslashEscapes = "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES'"

// grant returns the statement that grants role its privileges on database.
// The pattern escapes _ and %, which would otherwise match other databases.
func (role mysqlRole) grant(database string) string {
	pattern := mysqlIdentifier(strings.NewReplacer("_", "\\_", "%", "\\%").Replace(database))

	return fmt.Sprintf("GRANT %s ON %s.* TO %s", role.privileges, pattern, mysqlAccount(role.User))
}

// writeMySQLUser writes the statements that create the user of
// credentials, or give an existing one its password, to sql; they run
// after mysqlNoBackslashEscapes. They carry the caching_sha2_password hash
// of the password and not the password, so that no log, audit plugin or
// proxy sees it. MySQL 8 and later take the hash; MariaDB has no such
// plugin and refuses the statement.
func writeMySQLUser(sql *strings.Builder, credentials Credentials) error {
	hash, err := mysqlPasswordHash(credentials.Password)

	if err != nil {
		return err
	}

	account := mysqlAccount(credentials.User)
	identified := "IDENTIFIED WITH caching_sha2_password AS " + mysqlLiteral(hash)

	fmt.Fprintf(
		sql,
		"CREATE USER IF NOT EXISTS %s %s WITH MAX_USER_CONNECTIONS 40;\n",
		account,
		identified,
	)
	fmt.Fprintf(sql, "ALTER USER %s %s;\n", account, identified)

	return nil
}

func mysqlLiteral(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "''") + "'"
}

func mysqlAccount(user string) string {
	return mysqlLiteral(user) + "@'%'"
}
