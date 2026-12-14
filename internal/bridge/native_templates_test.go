package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoogleAuthUser(t *testing.T) {
	env := map[string]string{
		"taito_command":         "open-logs",
		"taito_google_authuser": "me@example.com",
		"link_urls":             "logs=https://console.cloud.google.com/logs?project=p other=https://example.com/?a=1",
		"link_global_urls":      "",
	}
	step, _, _ := testStep(t, env)
	step.state = newChainState()

	if !googleAuthUserApplies(step) {
		t.Fatal("does not apply to open commands")
	}

	if err := step.googleAuthUser(); err != nil {
		t.Fatal(err)
	}

	urls, _ := step.state.lookup("link_urls")

	if want := "logs=https://console.cloud.google.com/logs?authuser=me@example.com&project=p other=https://example.com/?a=1"; urls != want {
		t.Fatalf("link_urls %q", urls)
	}

	env["taito_command"] = "status"

	if googleAuthUserApplies(step) {
		t.Fatal("applies to other commands")
	}
}

func TestZoneReadyTip(t *testing.T) {
	t.Chdir(t.TempDir())
	step, out, _ := testStep(t, nil)

	if err := step.zoneReadyTip(); err != nil ||
		!strings.HasPrefix(out.String(), "The zone is ready.") {
		t.Fatalf("%q, %v", out.String(), err)
	}

	if err := os.WriteFile(
		filepath.Join(".", "taito-config.sh"),
		[]byte("helm_enabled=false\n"),
		0o600,
	); err != nil {
		t.Fatal(err)
	}

	out.Reset()

	if err := step.zoneReadyTip(); err != nil || !strings.Contains(out.String(), "Enable Helm") {
		t.Fatalf("%q, %v", out.String(), err)
	}
}

func TestCreateZone(t *testing.T) {
	step, out, runner := testStep(t, map[string]string{"taito_options": "-q"}, "gcp")
	step.streams.Stdin = strings.NewReader("acme-gcp\n")

	if err := step.createZone(); err != nil {
		t.Fatal(err)
	}

	if !strings.Contains(out.String(), "e.g. 'myorg-gcp'") || len(runner.Calls) != 1 {
		t.Fatalf("output %q, calls %v", out.String(), runner.Lines())
	}

	script := strings.Join(runner.Calls[0].Arguments, " ")

	for _, want := range []string{
		"git clone -q -b master --single-branch --depth 1 git@github.com:TaitoUnited/taito-templates",
		`cp -r "${HOME}/.taito/tmp/"acme-gcp/infrastructure/gcp acme-gcp`,
		"taito-go -q -- sed -i s/taito_zone=my-zone/taito_zone=acme-gcp/ acme-gcp/taito-config.sh",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("script lacks %q:\n%s", want, script)
		}
	}

	step.streams.Stdin = strings.NewReader("bad name\n")

	if err := step.createZone(); err == nil {
		t.Fatal("accepted a zone name with a space")
	}
}
