package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/ui"
)

// TestUserDefaultsReport lists each group of settings with what to do.
func TestUserDefaultsReport(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	_, groups := project.MigrateUserDefaults(map[string]string{"taito_image": "x", "foo": "1"})
	blocks := userDefaultsReport("/home/me/.taito/taito-config.sh",
		"/home/me/.taito/defaults.yaml", 2, groups, true, false)

	if err := ui.Write(&out, blocks...); err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{
		"defaults.yaml  /home/me/.taito/defaults.yaml\n",
		"• Settings of the Bash version (1)\n" +
			"  The Go version does not read them: there is nothing to move.\n" +
			"  taito_image\n",
		"• Other variables (1)\n",
		"2. Check the file: taito-go config validate --defaults /home/me/.taito/defaults.yaml\n",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, out.String())
		}
	}
}
