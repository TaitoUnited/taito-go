package bridge

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCheckAnchors(t *testing.T) {
	root := writeExtension(t, `version: 2
name: acme
commands:
  vault login:
    run: [./login]
steps:
  - workflow: secret show
    name: vault.show
    after: secrets.show
    run: [./show]
  - workflow: secret show
    before: kubectl/secrets.fetch
    run: [./first]
  - workflow: secret show
    after: vault.show
    run: [./after-extension]
  - workflow: secret show
    after: secrets.shwo
    run: [./typo]
  - workflow: secret show
    after: kubectl/secret.show
    run: [./plugin-typo]
  - workflow: env apply
    after: gcp-secrets/secrets.save
    order: 25
    run: [./migrated]
  - workflow: env apply
    before: aws-secrets/secrets.save
    run: [./disabled]
  - workflow: vault logn
    run: [./unknown]
  - workflow: vault login
    run: [./own]
  - workflow: env apply
    after: nothing
    run: [./nothing]
`, nil)
	builtin := filepath.Join(t.TempDir(), "plugins")
	problems, err := CheckAnchors(
		[]string{"kubectl:dev", "acme", "basic"},
		[]string{root, builtin},
		nil,
	)

	if err != nil {
		t.Fatal(err)
	}

	manifest := filepath.Join(root, "acme", "taito-plugin.yaml")
	want := []string{
		`error steps[3]: no step "secrets.shwo" in the secret-show workflow; did you mean "secrets.show"?`,
		`error steps[4]: no step "kubectl/secret.show" in the secret-show workflow; did you mean "kubectl/secrets.show"?`,
		`warning steps[5]: no step "gcp-secrets/secrets.save" in the env-apply workflow: plugin gcp-secrets is not enabled, so the step runs at order 25`,
		`error steps[6]: no step "aws-secrets/secrets.save" in the env-apply workflow: plugin aws-secrets is not enabled, so env-apply fails; enable the plugin or set order`,
		`error steps[7]: workflow "vault logn" is not a built-in command or a command of an enabled extension, so the step never runs`,
		`error steps[9]: no step "nothing" in the env-apply workflow; see taito-go --plan env-apply`,
	}

	var got []string

	for _, problem := range problems {
		severity := "warning"

		if problem.Error {
			severity = "error"
		}

		if problem.Manifest != manifest {
			t.Fatalf("manifest %s", problem.Manifest)
		}

		got = append(got, severity+" "+strings.TrimPrefix(problem.String(), manifest+": "))
	}

	if !slices.Equal(got, want) {
		t.Fatalf("problems\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}

	// The planner fails with the same words.
	_, err = discoverChain(
		"env-apply",
		"dev",
		[]string{"kubectl", "acme"},
		[]string{root, builtin},
		nil,
	)

	if err == nil ||
		!strings.Contains(
			err.Error(),
			manifest+`: steps[6]: no step "aws-secrets/secrets.save" in the env-apply workflow; see taito-go --plan env-apply`,
		) {
		t.Fatalf("error %v", err)
	}

	// Extensions that the project does not enable are not checked.
	if problems, err := CheckAnchors(
		[]string{"kubectl"},
		[]string{root, builtin},
		nil,
	); err != nil ||
		len(problems) != 0 {
		t.Fatalf("problems %v, error %v", problems, err)
	}

	// Plugins of taito.yaml are checked like those of taito_plugins.
	if found, err := CheckAnchors(
		[]string{"kubectl:dev"},
		[]string{builtin},
		[]string{manifest},
	); err != nil ||
		len(found) != len(want) {
		t.Fatalf("problems %v, error %v", found, err)
	}
}

func TestRequiredSettingsNeedTaitoYAML(t *testing.T) {
	root := writeExtension(
		t,
		"version: 2\nname: acme\nsettings:\n  region: {type: string, required: true}\n  zone: {type: string, required: true}\n"+
			"  size: {type: number, default: 1}\nsteps: [{workflow: status, run: [./status]}]\n",
		nil,
	)
	builtin := filepath.Join(t.TempDir(), "plugins")
	manifest := filepath.Join(root, "acme", "taito-plugin.yaml")
	want := manifest + ": extension acme requires settings region, zone, which taito_plugins cannot give; " +
		"add it under plugins: in taito.yaml with path: and settings: instead"

	if _, err := discoverChain(
		"status",
		"dev",
		[]string{"acme"},
		[]string{root, builtin},
		nil,
	); err == nil ||
		err.Error() != want {
		t.Fatalf("error %v, want %q", err, want)
	}

	problems, err := CheckAnchors([]string{"acme"}, []string{root, builtin}, nil)

	if err != nil || len(problems) != 1 || !problems[0].Error || problems[0].String() != want {
		t.Fatalf("problems %v, error %v", problems, err)
	}

	// The plugins of taito.yaml give the settings, also to a plugin that
	// taito_plugins enables too.
	if _, err := discoverChain(
		"status",
		"dev",
		[]string{"acme"},
		[]string{root, builtin},
		[]string{manifest},
	); err != nil {
		t.Fatal(err)
	}

	if problems, err := CheckAnchors(
		[]string{"acme"},
		[]string{root, builtin},
		[]string{manifest},
	); err != nil ||
		len(problems) != 0 {
		t.Fatalf("problems %v, error %v", problems, err)
	}
}

func TestAnchorsUseTheManifestName(t *testing.T) {
	// taito_plugins enables the directory acme, whose manifest is vault.
	root := writeExtension(t, `version: 2
name: vault
steps:
  - {workflow: secret show, name: first, run: [./first]}
  - {workflow: secret show, after: vault/first, run: [./second]}
  - {workflow: secret show, after: acme/first, run: [./third]}
`, nil)
	builtin := filepath.Join(t.TempDir(), "plugins")
	problems, err := CheckAnchors([]string{"acme"}, []string{root, builtin}, nil)

	if err != nil || len(problems) != 1 || problems[0].Step != 2 ||
		!strings.HasPrefix(
			problems[0].Message,
			`no step "acme/first" in the secret-show workflow`,
		) {
		t.Fatalf("problems %v, error %v", problems, err)
	}

	if _, err := discoverChain(
		"secret-show",
		"dev",
		[]string{"acme"},
		[]string{root, builtin},
		nil,
	); err == nil {
		t.Fatal("planned an anchor to the directory name")
	}
}
