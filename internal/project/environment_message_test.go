package project

import (
	"strings"
	"testing"
)

func TestUndefinedEnvironmentListsTheDefinedOnes(t *testing.T) {
	file := File{environments: nil}

	if err := file.undefinedEnvironment(
		"dev",
	); !strings.Contains(
		err.Error(),
		`environment "dev" is not defined`,
	) ||
		!strings.Contains(err.Error(), "defines no environments") {
		t.Fatalf("no environments: %v", err)
	}

	file, err := parseConfig(
		[]byte("version: 1\nenvironments:\n  dev: {}\n  stage: {}\n  prod: {}\n"),
	)

	if err != nil {
		t.Fatal(err)
	}

	_, err = file.Resolve("prd")

	for _, want := range []string{`environment "prd" is not defined; did you mean "prod"?`, "defined environments: dev, prod, stage; add"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("prd: %v lacks %q", err, want)
		}
	}

	if _, err := file.Resolve("qa"); err == nil || strings.Contains(err.Error(), "did you mean") {
		t.Errorf("qa: %v", err)
	}
}
