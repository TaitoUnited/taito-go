package project

import (
	"strings"
	"testing"
)

// A secret may be written as its type alone, and an environment changes
// such a secret like any other.
func TestSecretAsItsTypeAlone(t *testing.T) {
	config := `version: 1
secretDefaults:
  store: file
  file: {path: "secrets/${env.name}/${secret.name}"}
secrets:
  token: manual
  key: {type: string, length: 48}
  phrase: {type: words, length: 3}
  plain: {}
environments:
  dev:
    secrets:
      token: {file: {path: elsewhere/token}}
      key: manual
      phrase: string
      extra: words
`
	file, err := parseConfig([]byte(config))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	local, err := file.Resolve(LocalEnvironment)

	if err != nil || local.Secrets["token"].Type != "manual" ||
		local.Secrets["key"].Generate().Length != 48 || local.Secrets["plain"].Generate() != nil ||
		local.Secrets["token"].File.Path != "secrets/local/token" {
		t.Fatalf("local: %+v %v", local.Secrets, err)
	}

	dev, err := file.Resolve("dev")

	if err != nil || dev.Secrets["token"].Type != "manual" ||
		dev.Secrets["token"].File.Path != "elsewhere/token" ||
		dev.Secrets["key"].Type != "manual" || dev.Secrets["key"].File == nil ||
		dev.Secrets["extra"].Type != "words" ||
		// The type alone says all of how the value is made: the length of
		// the base entry does not stay with another type.
		dev.Secrets["key"].Length != 0 || dev.Secrets["phrase"].Type != "string" ||
		dev.Secrets["phrase"].Length != 0 {
		t.Fatalf("dev: %+v %v", dev.Secrets, err)
	}

	for change, want := range map[string]string{
		"token: manual|token: template":                   "needs a type of",
		"plain: {}|plain: {length: 12}":                   "without a type",
		"plain: {}|plain: \"\"":                           "must be a type",
		"plain: {}|plain: [manual]":                       "must be a type",
		"token: manual|token: {generate: {type: manual}}": "a secret has no generate",
		"extra: words|extra: {generate: {type: words}}":   "a secret has no generate",
		"key: {type: string, length: 48}|key: {size: 48}": "size",
	} {
		old, replacement, _ := strings.Cut(change, "|")

		if !strings.Contains(config, old) {
			t.Fatalf("the fixture lacks %q", old)
		}

		file, err := parseConfig([]byte(strings.Replace(config, old, replacement, 1)))

		if err == nil {
			err = file.Validate()
		}

		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v, want an error with %q", replacement, err, want)
		}
	}
}

// config print shows a secret as it is written, with its comment.
func TestJoinedKeepsSecretsAsWritten(t *testing.T) {
	config := "version: 1\nsecretDefaults:\n  store: file\n  file:\n    path: secrets/${secret.name}\n" +
		"secrets:\n  api: manual # typed by hand\n" +
		"  key:\n    type: string\n    length: 48\n"

	file, err := parseConfig([]byte(config))

	if err != nil {
		t.Fatal(err)
	}

	joined, err := file.Joined()

	if err != nil || string(joined) != config {
		t.Errorf("joined: %v\n%s", err, joined)
	}
}
