package database

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMySQLOptionFileKeepsTheClientFromAsking(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	unset := func(string) (string, bool) { return "", false }

	if MySQLOptionFile(unset) {
		t.Fatal("found an option file in an empty home directory")
	}

	if !MySQLOptionFile(func(name string) (string, bool) { return "", name == "MYSQL_PWD" }) {
		t.Error("MYSQL_PWD does not count")
	}

	if err := os.WriteFile(
		filepath.Join(home, ".my.cnf"),
		[]byte("[client]\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	if !MySQLOptionFile(unset) {
		t.Error("~/.my.cnf does not count")
	}

	connection := Connection{
		Host:        "db",
		Port:        "3306",
		Name:        "shop",
		Credentials: Credentials{User: "app"},
	}

	if command := clientCommand(
		"mysql", "connect", "", nil, connection,
	); !slices.Contains(command.Arguments, "-p") {
		t.Errorf("no prompt without a password: %v", command.Arguments)
	}

	connection.OptionFile = true

	if command := clientCommand(
		"mysql", "connect", "", nil, connection,
	); slices.Contains(command.Arguments, "-p") {
		t.Errorf("a prompt hides the password of the option file: %v", command.Arguments)
	}
}
