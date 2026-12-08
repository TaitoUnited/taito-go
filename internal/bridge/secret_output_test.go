package bridge

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestSecretOutputDoesNotExposeFileValuesUnlessRequested(t *testing.T) {
	t.Setenv("taito_secret_names", "fixture-token fixture-cert")
	t.Setenv("taito_quiet", "true")
	t.Setenv("secret_method_0", "provided")
	t.Setenv("secret_value_0", "synthetic-token")
	t.Setenv("secret_method_1", "file")
	t.Setenv("secret_value_1", base64.StdEncoding.EncodeToString([]byte("synthetic-cert\n")))

	var out bytes.Buffer

	if err := runSecretOutput(&out, []string{"false", ""}); err != nil {
		t.Fatal(err)
	}

	if out.String() != "synthetic-token\nFILE\n" {
		t.Fatalf("unexpected secret output: %q", out.String())
	}

	out.Reset()

	if err := runSecretOutput(&out, []string{"true", "cert"}); err != nil {
		t.Fatal(err)
	}

	if out.String() != "synthetic-cert\n" {
		t.Fatalf("unexpected filtered file output: %q", out.String())
	}
}

func TestMalformedSecretDoesNotWriteEncodedValue(t *testing.T) {
	t.Setenv("taito_secret_names", "fixture-file")
	t.Setenv("secret_name_0", "fixture-file")
	t.Setenv("secret_method_0", "file")
	t.Setenv("secret_value_0", "synthetic invalid base64")

	var out bytes.Buffer

	err := runSecretOutput(&out, []string{"true", ""})

	if err == nil || !strings.Contains(err.Error(), "fixture-file") || out.Len() != 0 {
		t.Fatalf("unexpected error or output: %v, %q", err, out.String())
	}
}
