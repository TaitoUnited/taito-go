package database

import (
	"strings"
	"testing"
)

// The vectors of the specification of the SHA-256 scheme of crypt.
func TestSHA256Crypt(t *testing.T) {
	for _, test := range []struct {
		password, salt string
		rounds         int
		want           string
	}{
		{"Hello world!", "saltstring", 5000, "5B8vYYiY.CVt1RlTTf8KbXBH3hsxY/GNooZaBBGWEc5"},
		{
			"Hello world!", "saltstringsaltst", 10000,
			"3xv.VbSHBb41AL9AvLeujZkZRBAwqFMz2.opqey6IcA",
		},
		{
			"This is just a test", "toolongsaltstrin", 5000,
			"Un/5jzAHMgOGZ5.mWJpuVolil07guHPvOW8mGRcvxa5",
		},
	} {
		got := sha256Crypt([]byte(test.password), []byte(test.salt), test.rounds)

		if got != test.want {
			t.Errorf("%q with %q: %s, want %s", test.password, test.salt, got, test.want)
		}
	}
}

func TestMySQLPasswordHash(t *testing.T) {
	first, err := mysqlPasswordHash("secret1234")
	second, _ := mysqlPasswordHash("secret1234")

	if err != nil || len(first) != len("$A$005$")+mysqlSaltLength+43 ||
		!strings.HasPrefix(first, "$A$005$") || first == second ||
		strings.ContainsAny(first[7:], "$'\\") {
		t.Errorf("hash %q, %q: %v", first, second, err)
	}
}
