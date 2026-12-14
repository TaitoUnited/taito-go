package compose

import (
	"slices"
	"testing"
)

func TestRequiredVariables(t *testing.T) {
	file := `# A comment with ${COMMENTED} is not read.
x-common: &common
  REGION: ${REGION}
services:
  ${KEY_IS_NOT_READ}:
    image: registry/app:${IMAGE_TAG:-latest}
    environment:
      <<: *common
      DOMAIN: ${DOMAIN}
      URL: "https://$DOMAIN/${TAITO_ENV}"
      MUST: ${MUST:?set it}
      ALSO: ${ALSO?set it}
      DEFAULT: ${WITH_DEFAULT-x}
      REPLACED: ${REPLACED:+yes}
      LITERAL: $${ESCAPED} and $$BARE
      PRICE: costs $5 and ${} and ${1X}
    command: ["sh", "-c", "echo $FROM_LIST"]
`
	want := []string{"ALSO", "DOMAIN", "FROM_LIST", "MUST", "REGION", "TAITO_ENV"}

	if got, err := RequiredVariables([]byte(file)); err != nil || !slices.Equal(got, want) {
		t.Errorf("variables %v, %v; want %v", got, err, want)
	}

	if _, err := RequiredVariables([]byte("services: [")); err == nil {
		t.Error("no error for a broken file")
	}
}
