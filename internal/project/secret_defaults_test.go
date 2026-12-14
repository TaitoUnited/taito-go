package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExpandSecretVariables(t *testing.T) {
	for _, test := range []struct{ value, name, want string }{
		{"shop-${secret.name}", "api-key", "shop-api-key"},
		{"${secret.group}_${secret.property}", "storage.accessKeyId", "storage_accessKeyId"},
		{"${secret.group}.${secret.property}", "api-key", "api-key.api-key"},
		{"${secret.group}/${secret.property}", "a.b.c", "a/b.c"},
		{"$${secret.name}-${secret.name}", "x", "${secret.name}-x"},
		{"no variables ${env.name}", "x", "no variables ${env.name}"},
	} {
		if got, err := expandSecretVariables(
			test.value,
			test.name,
		); err != nil ||
			got != test.want {
			t.Errorf(
				"expand %q for %s = %q, %v; want %q",
				test.value,
				test.name,
				got,
				err,
				test.want,
			)
		}
	}

	for value, want := range map[string]string{
		"${secret.key}":   "unknown variable ${secret.key}",
		"${secret.name":   "without a closing }",
		"a-${secret.nam}": "use ${secret.name}, ${secret.group} or ${secret.property}",
	} {
		if _, err := expandSecretVariables(
			value,
			"x",
		); err == nil ||
			!strings.Contains(err.Error(), want) {
			t.Errorf("expand %q: %v; want %q", value, err, want)
		}
	}
}

const secretDefaultsConfig = `version: 1
name: shop
kubernetes: {context: ctx, namespace: shop}
secretDefaults:
  store: file
  file: {path: 'secrets/local/${secret.name}'}
  google:
    project: shop-dev
    name: ${project.name}-${env.name}-${secret.group}_${secret.property}
  aws: {region: eu-west-1, profile: acme, name: '/shop/${env.name}/${secret.name}'}
secrets:
  api-key: {}
  storage.accessKeyId:
    generate: {type: words}
  explicit:
    kubernetes: {name: shop, key: EXPLICIT}
  literal:
    file: {path: 'secrets/$${secret.name}'}
  partial:
    google: {name: partial-name}
  parameter:
    aws: {profile: null, parameterStore: true}
environments:
  dev:
    secretDefaults: {store: google}
  prod:
    secretDefaults:
      store: google
      google: {project: shop-prod}
  pr-*:
    extends: dev
    secretDefaults:
      google: {name: 'shop-pr-${env.suffix}-${secret.name}'}
`

func TestSecretDefaults(t *testing.T) {
	file, err := parseConfig([]byte(secretDefaultsConfig))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	resolve := func(name string) Effective {
		t.Helper()

		config, err := file.Resolve(name)

		if err != nil {
			t.Fatal(err)
		}

		return config
	}

	local := resolve("")

	if ref := local.Secrets["api-key"]; ref.File == nil ||
		ref.File.Path != "secrets/local/api-key" ||
		!slices.Equal(ref.FromDefaults, []string{"store", "file.path"}) {
		t.Errorf("local api-key %+v", ref)
	}

	if ref := local.Secrets["literal"]; ref.File == nil ||
		ref.File.Path != "secrets/${secret.name}" ||
		len(ref.FromDefaults) > 0 {
		t.Errorf("an escaped variable: %+v", ref)
	}

	// A secret that sets its store takes the settings of that store that it
	// does not set, whatever the default store.
	if ref := local.Secrets["partial"]; ref.Google == nil || ref.Google.Project != "shop-dev" ||
		ref.Google.Name != "partial-name" || !slices.Equal(ref.FromDefaults, []string{"google.project"}) {
		t.Errorf("partial %+v", ref.Google)
	}

	// null removes a setting of the defaults; false or true replace it.
	if ref := local.Secrets["parameter"]; ref.AWS == nil || ref.AWS.Profile != "" ||
		!ref.AWS.ParameterStore || ref.AWS.Name != "/shop/local/parameter" || ref.AWS.Region != "eu-west-1" {
		t.Errorf("parameter %+v", ref.AWS)
	}

	// A secret with all its settings resolves as it always has.
	if ref := local.Secrets["explicit"]; ref.Kubernetes == nil ||
		ref.Kubernetes.Key != "EXPLICIT" ||
		len(ref.FromDefaults) > 0 {
		t.Errorf("explicit %+v", ref)
	}

	for name, want := range map[string]string{
		"dev":    "shop-dev shop-dev-storage_accessKeyId",
		"prod":   "shop-prod shop-prod-storage_accessKeyId",
		"pr-123": "shop-dev shop-pr-123-storage.accessKeyId",
	} {
		config := resolve(name)
		ref := config.Secrets["storage.accessKeyId"]

		if ref.Google == nil || ref.Google.Project+" "+ref.Google.Name != want ||
			ref.Generate == nil || ref.Generate.Type != "words" {
			t.Errorf("%s: storage.accessKeyId %+v", name, ref)
		}

		if config.SecretDefaults == nil || config.SecretDefaults.Store != "google" {
			t.Errorf("%s: secretDefaults %+v", name, config.SecretDefaults)
		}
	}
}

func TestSecretDefaultsProblems(t *testing.T) {
	for _, test := range []struct{ config, want string }{
		{
			"secrets: {a: {}}",
			`secrets entry "a" needs a store: set one of kubernetes, google, aws, file and plugin, or secretDefaults.store`,
		},
		{"secrets: {a: }", `secrets entry "a" is empty: write a: {}`},
		{"secretDefaults: {store: vault}\nsecrets: {a: {}}", "secretDefaults.store must be one of"},
		{"secretDefaults: {store: google}\nsecrets: {a: {}}", "secretDefaults.store is google, but secretDefaults.google is not set"},
		{
			"secretDefaults: {store: google, google: {project: p, name: '${secret.key}'}}\nsecrets: {a: {}}",
			"secretDefaults.google.name: unknown variable ${secret.key}",
		},
		{
			"secretDefaults: {store: google, google: {project: p, name: 'x/${secret.name}'}}\nsecrets: {a: {}}",
			`secrets entry "a" needs a valid Google project and secret name (with secretDefaults.google: project "p", name "x/a")`,
		},
		{
			"secretDefaults: {google: {project: p}}\nsecrets: {a: {google: {}}}",
			`secrets entry "a" needs google.name: set it on the secret or in secretDefaults.google`,
		},
		{
			"secrets: {a: {file: {path: 'x/${secret.nam}'}}}",
			`secrets entry "a", file.path: unknown variable ${secret.nam}`,
		},
		{
			"secrets: {a: {file: {path: a}, google: {project: p, name: n}}}",
			`secrets entry "a" sets more than one store (google, file); keep one`,
		},
	} {
		_, err := parseConfig([]byte("version: 1\n" + test.config + "\n"))

		if err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s:\n%v\nwant %q", test.config, err, test.want)
		}
	}

	// A pattern whose long names break a name is reported by its long
	// sample.
	file, err := parseConfig([]byte(`version: 1
secretDefaults:
  store: kubernetes
  kubernetes: {name: '${env.name}-${secret.group}', key: '${secret.property}'}
kubernetes: {context: ctx, namespace: ns}
secrets: {token.value: {}}
environments:
  pr-*: {}
`))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("pr-" + strings.Repeat("9", 27))

	if err != nil ||
		config.Secrets["token.value"].Kubernetes.Name != "pr-999999999999999999999999999-token" {
		t.Errorf("long sample %+v, %v", config.Secrets, err)
	}
}

// TestSecretDefaultsShared checks that secrets that resolve to the same
// store through the defaults are shared, and that local inherits a remote
// default store as it inherits a remote secret.
func TestSecretDefaultsShared(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
secretDefaults:
  store: google
  google: {project: shop-dev, name: 'shop-dev-${secret.name}'}
secrets:
  token: {}
environments:
  dev: {}
  stag: {}
  prod:
    secretDefaults:
      google: {project: shop-prod}
  test:
    secretDefaults:
      store: file
      file: {path: 'secrets/${secret.name}'}
`))

	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]struct {
		inherited bool
		shared    string
	}{
		"local": {true, "dev, stag"},
		"dev":   {true, "local, stag"},
		"prod":  {false, ""},
		"test":  {false, ""},
	} {
		config, err := file.Resolve(name)

		if err != nil {
			t.Fatal(err)
		}

		file.MarkShared(&config)

		if ref := config.Secrets["token"]; ref.Inherited != want.inherited ||
			ref.SharedWith != want.shared {
			t.Errorf("%s: inherited %t, shared with %q", name, ref.Inherited, ref.SharedWith)
		}
	}
}

func TestSecretDefaultsNeverMakeLocalRemote(t *testing.T) {
	file, directory, err := defaultsProject(t, map[string]string{
		"user.yaml": `version: 1
secretDefaults:
  store: google
  google: {project: acme-shared, name: '${secret.name}'}
`,
		ConfigName: "version: 1\nsecrets: {token: {}}\nenvironments:\n  dev: {}\n",
	}, LoadOptions{})

	if err != nil {
		t.Fatal(err)
	}

	_, err = file.Resolve("")

	if err == nil || !strings.Contains(err.Error(), filepath.Join(directory, "user.yaml")+":3:") ||
		!strings.Contains(
			err.Error(),
			`secret "token" of local is in Google Secret Manager, which the user defaults set`,
		) {
		t.Fatalf("local: %v", err)
	}

	if _, err := file.Resolve("dev"); err != nil {
		t.Fatal(err)
	}
}

func TestValidateDefaultsChecksSecretDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "defaults.yaml")
	content := "version: 1\nsecretDefaults:\n  google: {name: '${secret.nam}'}\n"

	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := ValidateDefaults(
		path,
	); err == nil ||
		!strings.Contains(err.Error(), "unknown variable ${secret.nam}") {
		t.Errorf("ValidateDefaults: %v", err)
	}
}
