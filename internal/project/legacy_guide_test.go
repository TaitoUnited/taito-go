package project

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// TestGuideAnchorsExist finds the section of the migration guide that each
// note, and each next step of the report, links to among the headings of
// its page.
func TestGuideAnchorsExist(t *testing.T) {
	t.Parallel()

	page, err := os.ReadFile("../../docs/src/content/docs/legacy/migrate.mdx")

	if err != nil {
		t.Fatal(err)
	}

	// Starlight makes the anchor of a heading as github-slugger does.
	unwanted := regexp.MustCompile(`[^\p{L}\p{N}\s_-]`)
	anchors := map[string]bool{}

	for _, line := range strings.Split(string(page), "\n") {
		if heading, found := strings.CutPrefix(strings.TrimLeft(line, "#"), " "); found &&
			strings.HasPrefix(line, "#") {
			slug := unwanted.ReplaceAllString(strings.ToLower(heading), "")
			anchors[strings.ReplaceAll(slug, " ", "-")] = true
		}
	}

	for _, link := range []string{
		guidePhase, guideEnvironments, guideNamedEnvs, guideTemplate,
		guideSections, guideSecrets, guideCompose, guideDefaultPassword,
		// The next steps of the report of config migrate.
		MigrationGuide + "#phase-1-convert-the-configuration",
		MigrationGuide + "#phase-2-check-the-taito-cli-1x-commands",
	} {
		if _, anchor, _ := strings.Cut(link, "#"); !anchors[anchor] {
			t.Errorf("no heading of the guide has the anchor of %s", link)
		}
	}
}
