package ui

import (
	"os"
	"testing"
)

// The symbols of styled output depend on the locale.
func TestMain(m *testing.M) {
	_ = os.Setenv("LC_ALL", "C.UTF-8")

	os.Exit(m.Run())
}
