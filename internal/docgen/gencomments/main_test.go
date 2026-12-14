package main

import (
	"bytes"
	"os"
	"testing"
)

// TestCommentsAreCurrent fails when comments_gen.go does not match the doc
// comments of the configuration types.
func TestCommentsAreCurrent(t *testing.T) {
	want, err := generate("../../..")

	if err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile("../comments_gen.go")

	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf(
			"internal/docgen/comments_gen.go is stale: run `go generate ./internal/docgen` (or `make docs`) and commit",
		)
	}
}
