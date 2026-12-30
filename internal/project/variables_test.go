package project

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const variablesConfig = `version: 1
name: shop
variables:
  DOMAIN: localhost
  PORT: 8080
  DEBUG: true
  RATIO: 1.50
  URL: http://${var.DOMAIN}:${var.PORT}
  BUCKET: ${project.name}-${env.name}
  LITERAL: $${var.DOMAIN}
  ONLY_LOCAL: yes
  NAMESPACE: shop-base
kubernetes:
  context: ctx
  namespace: ${var.NAMESPACE}
databases:
  report-db:
    dialect: postgres
    host: db
    name: shop_${env.name}
compose:
  projectName: shop
links:
  app: {url: "${var.URL}/"}
environments:
  local:
    variables: {NAMESPACE: shop-local}
  dev:
    variables:
      DOMAIN: dev.example.com
      URL: https://${var.DOMAIN}
      NAMESPACE: shop-dev
      ONLY_LOCAL: null
    compose: null
  stag:
    extends: dev
    variables:
      DOMAIN: stag.example.com
      NAMESPACE: shop-stag
  pr-*:
    extends: dev
    variables:
      DOMAIN: ${env.suffix}.pr.example.com
      NAMESPACE: shop-${env.name}
`

func resolveVariables(t *testing.T, config, environment string) Effective {
	t.Helper()

	file, err := parseConfig([]byte(config))

	if err != nil {
		t.Fatal(err)
	}

	resolved, err := file.Resolve(environment)

	if err != nil {
		t.Fatal(err)
	}

	return resolved
}

func TestVariablesMergePerEnvironment(t *testing.T) {
	local := resolveVariables(t, variablesConfig, "")
	want := map[string]string{
		"DOMAIN": "localhost", "PORT": "8080", "DEBUG": "true", "RATIO": "1.50",
		"URL": "http://localhost:8080", "BUCKET": "shop-local", "LITERAL": "${var.DOMAIN}",
		"ONLY_LOCAL": "yes", "NAMESPACE": "shop-local",
	}

	if !maps.Equal(local.Variables, want) {
		t.Errorf("local variables %v", local.Variables)
	}

	if local.Links["app"].URL != "http://localhost:8080/" ||
		local.Kubernetes.Namespace != "shop-local" {
		t.Errorf("local link %q, namespace %q", local.Links["app"].URL, local.Kubernetes.Namespace)
	}

	for environment, want := range map[string][3]string{
		"dev":    {"dev.example.com", "https://dev.example.com", "shop-dev"},
		"stag":   {"stag.example.com", "https://stag.example.com", "shop-stag"},
		"pr-123": {"123.pr.example.com", "https://123.pr.example.com", "shop-pr-123"},
	} {
		resolved := resolveVariables(t, variablesConfig, environment)
		got := [3]string{
			resolved.Variables["DOMAIN"],
			resolved.Variables["URL"],
			resolved.Kubernetes.Namespace,
		}

		if got != want {
			t.Errorf("%s: %v, want %v", environment, got, want)
		}

		if _, kept := resolved.Variables["ONLY_LOCAL"]; kept {
			t.Errorf("%s keeps a variable that dev sets to null", environment)
		}

		if resolved.Variables["BUCKET"] != "shop-"+environment {
			t.Errorf("%s: BUCKET %q", environment, resolved.Variables["BUCKET"])
		}
	}
}

func TestVariableSources(t *testing.T) {
	stag := resolveVariables(t, variablesConfig, "stag")

	for name, want := range map[string]string{
		"PORT":      "variables",
		"URL":       "environments.dev.variables",
		"DOMAIN":    "environments.stag.variables",
		"NAMESPACE": "environments.stag.variables",
	} {
		if got := stag.VariableSources[name]; got != want {
			t.Errorf("source of %s = %q, want %q", name, got, want)
		}
	}

	if pr := resolveVariables(t, variablesConfig, "pr-7"); pr.VariableSources["DOMAIN"] !=
		"environments.pr-*.variables" {
		t.Errorf("pattern source %q", pr.VariableSources["DOMAIN"])
	}
}

func TestVariablesOfDefaultsAndUserFiles(t *testing.T) {
	file, directory, err := defaultsProject(t, map[string]string{
		"user.yaml": "version: 1\nvariables: {REGION: europe-north1, EDITOR_PORT: 9000}\n",
		"org/defaults.yaml": "version: 1\n" +
			"variables: {REGION: europe-west1, REGISTRY: \"registry.example.com/${project.name}\"}\n" +
			"kubernetes: {context: c, namespace: \"${var.NAMESPACE}\"}\n",
		ConfigName: "version: 1\nname: shop\ndefaults: {organization: org/defaults.yaml}\n" +
			"variables: {NAMESPACE: \"shop-${env.name}\", PORT: 1}\n" +
			"environments: {dev: {variables: {PORT: 2}}}\n",
		UserOverridesName: "version: 1\nvariables: {PORT: 3, REGISTRY: null}\n",
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	local, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	want := map[string]string{
		"REGION": "europe-west1", "EDITOR_PORT": "9000", "NAMESPACE": "shop-local", "PORT": "3",
	}

	if !maps.Equal(local.Variables, want) {
		t.Errorf("local variables %v", local.Variables)
	}

	for name, suffix := range map[string]string{
		"REGION":      "org/defaults.yaml",
		"EDITOR_PORT": "user.yaml",
		"NAMESPACE":   "variables",
		"PORT":        UserOverridesName,
	} {
		if got := local.VariableSources[name]; !strings.HasSuffix(got, suffix) {
			t.Errorf("source of %s = %q, want %s (project %s)", name, got, suffix, directory)
		}
	}

	dev, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	// taito.user.yaml applies to local only, and the organization
	// defaults read a variable of the project.
	if dev.Variables["PORT"] != "2" || dev.Variables["REGISTRY"] != "registry.example.com/shop" ||
		dev.Kubernetes.Namespace != "shop-dev" {
		t.Errorf("dev variables %v, namespace %q", dev.Variables, dev.Kubernetes.Namespace)
	}
}

func TestVariableProblems(t *testing.T) {
	for config, want := range map[string]string{
		"version: 1\nvariables: [a]":                                                 "taito.yaml:2:12: variables must map variable names to values",
		"version: 1\nvariables: {1A: x}":                                             `taito.yaml:2:13: invalid variable name "1A": use letters, digits and _`,
		"version: 1\nvariables: {a-b: x}":                                            `invalid variable name "a-b"`,
		"version: 1\nvariables: {TAITO_ENV: x}":                                      "are reserved for the values that Taito provides",
		"version: 1\nvariables: {taito_env: x}":                                      "are reserved for the values that Taito provides",
		"version: 1\nvariables: {PATH: x}":                                           "the tools that get the variables read PATH themselves",
		"version: 1\nvariables: {COMPOSE_FILE: x}":                                   "read the COMPOSE_ variables themselves",
		"version: 1\nvariables: {TF_LOG: x}":                                         "read the TF_ variables themselves",
		"version: 1\nvariables: {A: [1, 2]}":                                         "taito.yaml:2:16: variable A must be a string, a number or a boolean",
		"version: 1\nvariables: {A: {b: c}}":                                         "variable A must be a string, a number or a boolean",
		"version: 1\nvariables: {A: \"${var.B}\"}":                                   "taito.yaml:2:16: unknown variable ${var.B}: define B under variables",
		"version: 1\nvariables: {DOMAIN: x, A: \"${var.DOMAINS}\"}":                  `did you mean "DOMAIN"?`,
		"version: 1\nvariables: {A: \"${var.B}\", B: \"${var.C}\", C: \"${var.A}\"}": "variable A refers to itself through A → B → C → A",
		"version: 1\nvariables: {A: \"${var.A}\"}":                                   "variable A refers to itself through A → A",
		"version: 1\nvariables: {A: \"${var.B\"}":                                    "without a closing }",
		"version: 1\nvariables: {A: \"${var.a-b}\"}":                                 "invalid variable ${var.a-b}",
		"version: 1\nlinks: {app: {url: \"https://${var.DOMAIN}\"}}":                 "taito.yaml:2:20: unknown variable ${var.DOMAIN}: define DOMAIN under variables",
		"version: 1\nvariables: {A: x}\nenvironments: {dev: {variables: {A: null}, links: {app: {url: \"https://${var.A}\"}}}}": `environment "dev": unknown variable ${var.A}`,
		"version: 1\ndatabases: {a-b: {dialect: postgres, host: h, name: n}, a_b: {dialect: postgres, host: h, name: n}}":       `databases "a-b" and "a_b" both get the values TAITO_DATABASE_A_B_*`,
	} {
		if err := check(config); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\nerror %v\nwant  %s", config, err, want)
		}
	}
}

func TestVariableOnlyInAnEnvironmentNeedsABaseValue(t *testing.T) {
	// The base settings are checked as local.
	config := "version: 1\nlinks: {app: {url: \"https://${var.DOMAIN}\"}}\n" +
		"environments: {dev: {variables: {DOMAIN: dev.example.com}}}\n"

	if err := check(config); err == nil ||
		!strings.Contains(err.Error(), "unknown variable ${var.DOMAIN}") {
		t.Fatalf("error %v", err)
	}

	if err := check(
		strings.Replace(config, "links:", "variables: {DOMAIN: localhost}\nlinks:", 1),
	); err != nil {
		t.Fatal(err)
	}
}

func TestVariableWarnings(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
variables:
  DOMAIN: example.com
  API_TOKEN: abc
  db_password_secret_name: db-password
  KEY_FILE: keys/dev.pem
  db_database_app_secret: db-app
  db_database_mgr_secret: db-mgr.password
  db_other_secret: orders-dev-db-other.password
  db_database_ssl_ca_secret: common-postgres-db-ssl.ca
  API_SECRET: not a name
  db_database_ssl_key_secret: ""
  STRIPE: ` + "sk_" + `live_0123456789abcdefghijklmn
secrets:
  db-app.password: {file: {path: secrets/app}}
  db-mgr.password: {file: {path: secrets/mgr}}
  db-other.password: {file: {path: secrets/other}}
environments:
  local:
    variables:
      local_password: secret1234
  dev:
    variables:
      default_password: secret1234
`))

	if err != nil {
		t.Fatal(err)
	}

	warnings := strings.Join(file.VariableWarnings(), "\n")

	for _, want := range []string{
		"variable API_TOKEN: its name looks like a credential",
		"variable API_SECRET: its name looks like a credential",
		"variable default_password: its name looks like a credential",
		"variable STRIPE: its value looks like a credential",
	} {
		if !strings.Contains(warnings, want) {
			t.Errorf("warnings lack %q:\n%s", want, warnings)
		}
	}

	for _, unwanted := range []string{
		"DOMAIN", "db_password_secret_name", "KEY_FILE",
		"db_database_app_secret", "db_database_mgr_secret", "db_other_secret", "local_password",
	} {
		if strings.Contains(warnings, "variable "+unwanted) {
			t.Errorf("warning about %s:\n%s", unwanted, warnings)
		}
	}
}

func TestTaitoValues(t *testing.T) {
	local := resolveVariables(t, variablesConfig, "")
	want := map[string]string{
		"TAITO_PROJECT":                 "shop",
		"TAITO_ENV":                     "local",
		"TAITO_COMPOSE_PROJECT":         "shop",
		"TAITO_NAMESPACE":               "shop-local",
		"TAITO_DATABASE_REPORT_DB_HOST": "db",
		"TAITO_DATABASE_REPORT_DB_PORT": "5432",
		"TAITO_DATABASE_REPORT_DB_NAME": "shop_local",
		"TAITO_DATABASE_REPORT_DB_USER": "shop_local",
		"TAITO_LINK_APP":                "http://localhost:8080/",
	}

	if got := local.TaitoValues(); !maps.Equal(got, want) {
		t.Errorf("values %v", got)
	}

	dev := resolveVariables(t, variablesConfig, "dev")
	values := dev.ProjectValues("1.2.3")

	if _, set := values["TAITO_COMPOSE_PROJECT"]; set || values["TAITO_IMAGE_TAG"] != "1.2.3" ||
		values["TAITO_ENV"] != "dev" || values["DOMAIN"] != "dev.example.com" {
		t.Errorf("dev values %v", values)
	}

	if _, set := dev.ProjectValues("")["TAITO_IMAGE_TAG"]; set {
		t.Error("TAITO_IMAGE_TAG is set without an image tag")
	}
}

// Every value that TaitoValues returns is documented in the fixed set.
func TestTaitoValuesAreTheDocumentedSet(t *testing.T) {
	var documented []string

	for _, value := range TaitoValues {
		documented = append(documented, strings.NewReplacer(
			"<DATABASE>", "REPORT_DB", "<SERVICE>", "WEB_APP", "<IMAGE>", "API_SERVER",
			"<LINK>", "APP",
		).Replace(value.Name))

		if !strings.HasPrefix(value.Name, TaitoPrefix) || value.From == "" ||
			value.Description == "" {
			t.Errorf("incomplete value %+v", value)
		}
	}

	config := resolveVariables(t, variablesConfig, "")
	// The values of a linked git worktree.
	config.Worktree = &Worktree{Instance: 1, Ports: map[string]int{"web-app": 3100}}
	config.Images = map[string]Image{"api-server": {Repository: "registry.example.com/api"}}
	values := config.ProjectValues("tag")

	for name := range values {
		if strings.HasPrefix(name, TaitoPrefix) && !slices.Contains(documented, name) {
			t.Errorf("%s is not in TaitoValues", name)
		}
	}

	for _, name := range documented {
		if _, set := values[name]; !set {
			t.Errorf("TaitoValues documents %s, which the configuration does not get", name)
		}
	}
}

func TestPluginSettingsReadVariables(t *testing.T) {
	root := writeProject(t, map[string]string{
		ConfigName: `version: 1
variables: {ADDRESS: "https://vault.localhost"}
plugins:
  - path: vault.yaml
    settings: {address: "${var.ADDRESS}", mount: base}
environments:
  dev:
    variables: {ADDRESS: "https://vault.example.com", MOUNT: dev-mount}
    plugins:
      vault: {settings: {mount: "${var.MOUNT}"}}
`,
		"vault.yaml": "version: 2\nname: vault\nsettings:\n  address: {type: string, description: a}\n  mount: {type: string, description: m}\n",
	})

	file, err := LoadFrom(root)

	if err != nil {
		t.Fatal(err)
	}

	for environment, want := range map[string][2]string{
		"":    {"https://vault.localhost", "base"},
		"dev": {"https://vault.example.com", "dev-mount"},
	} {
		resolved, err := file.Resolve(environment)

		if err != nil {
			t.Fatal(err)
		}

		settings := resolved.Plugins[0].Settings

		if got := [2]string{settings["address"].(string), settings["mount"].(string)}; got != want {
			t.Errorf("%q: settings %v, want %v", environment, got, want)
		}
	}
}

func TestTerraformVariableSettings(t *testing.T) {
	base := "version: 1\nvariables: {REGION: r}\nsecrets: {token: {file: {path: t}}}\n" +
		"deployments: {terraform: {main: {directory: infra, "

	for settings, want := range map[string]string{
		"variables: {1a: x}}}}":                             `invalid Terraform variable name "1a"`,
		"variables: {count: 1}}}}":                          `the variable name "count" is reserved by Terraform`,
		"variables: {a: null}}}}":                           "variables.a: the variable has no value",
		"projectVariables: [NOPE]}}}":                       "projectVariables names NOPE, which is not under variables",
		"projectVariables: [REGION, REGION]}}}":             "projectVariables lists each name",
		"secretVariables: {key: nope}}}}":                   `secretVariables.key references unknown secret "nope"`,
		"variables: {a: 1}, secretVariables: {a: token}}}}": "sets a in both variables and secretVariables",
		"backend: {\"a b\": x}}}}":                          `invalid backend setting name "a b"`,
		"backend: {a: [x]}}}}":                              "backend.a must be a string, a number or a boolean",
		"render: {files: []}}}}":                            "needs at least one file in render.files",
		"render: {files: [../x.yaml]}}}}":                   `invalid render file path "../x.yaml"`,
		"render: {files: [x.yaml], output: /o}}}}":          "needs a render.output relative to the project root",
	} {
		if err := check(base + settings); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s\nerror %v\nwant  %s", settings, err, want)
		}
	}

	valid := base + "variables: {zones: [a, b], labels: {team: \"${var.REGION}\"}, n: 3, on: true}, " +
		"projectVariables: [\"*\"], secretVariables: {api_token: token}, " +
		"backend: {bucket: \"state-${env.name}\", lock: true}, " +
		"render: {files: [a.yaml, \"a-${env.name}.yaml\"], output: scripts/merged.json}}}}\n"
	module := resolveVariables(t, valid, "").Deployments.Terraform["main"]

	if got := module.BackendSettings(); !slices.Equal(
		got,
		[]string{"bucket=state-local", "lock=true"},
	) {
		t.Errorf("backend %v", got)
	}

	for name, want := range map[string]string{
		"zones": `["a","b"]`, "labels": `{"team":"r"}`, "n": "3", "on": "true",
	} {
		if got, err := TerraformValue(module.Variables[name]); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %s", name, got, err, want)
		}
	}

	if module.Render.Files[1] != "a-local.yaml" {
		t.Errorf("render files %v", module.Render.Files)
	}
}

func TestHelmRenderSettings(t *testing.T) {
	base := "version: 1\nkubernetes: {context: c, namespace: n}\n" +
		"deployments: {helm: {app: {name: app, chart: chart, "

	if err := check(base + "render: {files: [/abs.yaml]}}}}"); err == nil ||
		!strings.Contains(err.Error(), `invalid render file path "/abs.yaml"`) {
		t.Errorf("error %v", err)
	}

	if err := check(base + "render: {files: [scripts/helm.yaml]}}}}"); err != nil {
		t.Error(err)
	}
}

// Links whose names give the same value get none, with a warning, and a
// link that local has no URL for gets none there.
func TestLinkValues(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
name: shop
links:
  api-docs: {url: "https://example.com/a"}
  api_docs: {url: "https://example.com/b"}
  logs: {url: "https://example.com/logs", envSuffix: required}
  web: {url: "http://localhost:3000"}
environments:
  dev: {}
`))

	if err != nil {
		t.Fatal(err)
	}

	local, _ := file.Resolve(LocalEnvironment)
	dev, _ := file.Resolve("dev")
	values := local.TaitoValues()

	if _, set := values["TAITO_LINK_API_DOCS"]; set || values["TAITO_LINK_WEB"] == "" {
		t.Errorf("local: %v", values)
	}

	if _, set := values["TAITO_LINK_LOGS"]; set || dev.TaitoValues()["TAITO_LINK_LOGS"] == "" {
		t.Errorf("a link without a local URL: %v, %v", values, dev.TaitoValues())
	}

	if warnings := file.LinkWarnings(); len(warnings) != 1 ||
		!strings.Contains(warnings[0], "api-docs, api_docs") {
		t.Errorf("warnings: %q", warnings)
	}
}
