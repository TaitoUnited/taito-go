package project

import (
	"strings"
	"testing"
)

const patternConfig = `version: 1
kubernetes: {context: dev-cluster, namespace: "orders-${env.name}"}
links: {app: {url: "https://orders.localhost"}}
legacy:
  project: orders
  variables: {db_database_name: orders_local, literal_value: "$${env.name}"}
environments:
  dev:
    links: {app: {url: "https://orders-dev.example.com"}}
    legacy: {variables: {db_database_name: orders_dev, taito_vc_branch: dev}}
  prod:
    kubernetes: {context: prod-cluster}
  pr-main: {}
  "pr-*":
    extends: dev
    links: {app: {url: "https://orders-${env.name}.example.com"}}
    legacy:
      environment: dev
      variables: {db_database_name: "orders_pr_${env.suffix}"}
`

func TestResolvePatternEnvironment(t *testing.T) {
	file, err := parseConfig([]byte(patternConfig))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("pr-123")

	if err != nil {
		t.Fatal(err)
	}

	if config.Environment != "pr-123" || config.Pattern != "pr-*" || config.Implicit {
		t.Errorf(
			"environment %q, pattern %q, implicit %v",
			config.Environment,
			config.Pattern,
			config.Implicit,
		)
	}

	if config.Kubernetes.Namespace != "orders-pr-123" ||
		config.Kubernetes.Context != "dev-cluster" {
		t.Errorf("kubernetes %+v", config.Kubernetes)
	}

	if url := config.Links["app"].URL; url != "https://orders-pr-123.example.com" {
		t.Errorf("link %q", url)
	}

	variables, err := config.BashVariables(file.Environments())

	if err != nil {
		t.Fatal(err)
	}

	// Inherited from dev through extends, then overridden by the pattern.
	for name, want := range map[string]string{"db_database_name": "orders_pr_123", "taito_vc_branch": "dev", "taito_env": "dev",
		"literal_value": "${env.name}", "taito_namespace": "orders-pr-123", "taito_environments": "dev, pr-main, prod"} {
		if name == "taito_environments" {
			want = "dev pr-main prod"
		}

		if variables[name] != want {
			t.Errorf("%s = %q; want %q", name, variables[name], want)
		}
	}

	// A name that taito.yaml defines wins over a pattern that matches it.
	exact, err := file.Resolve("pr-main")

	if err != nil || exact.Pattern != "" || exact.Kubernetes.Namespace != "orders-pr-main" ||
		exact.Links["app"].URL != "https://orders.localhost" {
		t.Errorf("pr-main: %+v, %v", exact, err)
	}

	// ${env.name} is the name of every environment, not only of patterns.
	if prod, err := file.Resolve("prod"); err != nil || prod.Kubernetes.Namespace != "orders-prod" {
		t.Errorf("prod: %+v, %v", prod.Kubernetes, err)
	}

	if local, err := file.Resolve(
		"",
	); err != nil || local.Kubernetes.Namespace != "orders-local" ||
		local.Pattern != "" {
		t.Errorf("local: %+v, %v", local.Kubernetes, err)
	}

	if base, err := file.ResolveBase(
		"zone",
	); err != nil || base.Kubernetes.Namespace != "orders-zone" ||
		base.Environment != "" {
		t.Errorf("base: %+v, %v", base, err)
	}

	if !file.Defines("pr-9") || file.Defines("pr-") || file.Defines("qa") ||
		!file.Defines("local") {
		t.Error("Defines")
	}

	if err := file.Validate(); err != nil {
		t.Errorf("validate: %v", err)
	}
}

func TestPatternEnvironmentErrors(t *testing.T) {
	file, err := parseConfig([]byte(patternConfig))

	if err != nil {
		t.Fatal(err)
	}

	// The substituted namespace must still be a DNS label.
	_, err = file.Resolve("pr-ABC")

	if err == nil ||
		!strings.Contains(
			err.Error(),
			`environment "pr-ABC" (pattern "pr-*"): kubernetes.namespace "orders-pr-ABC" must be a lowercase DNS label`,
		) {
		t.Errorf("pr-ABC: %v", err)
	}

	// Names that are not names never match a pattern.
	if _, err := file.Resolve(
		"pr-$(x)",
	); err == nil ||
		!strings.Contains(err.Error(), "is not defined") {
		t.Errorf("pr-$(x): %v", err)
	}

	_, err = file.Resolve("qa")

	if err == nil ||
		!strings.Contains(err.Error(), "defined environments: dev, pr-*, pr-main, prod;") {
		t.Errorf("qa: %v", err)
	}

	tests := map[string]string{
		"version: 1\nenvironments: {'pr-*': {}, 'pr-x-*': {}}":                           `patterns "pr-*" and "pr-x-*" both match names such as "pr-x-1"`,
		"version: 1\nenvironments: {'*': {}}":                                            `invalid environment pattern "*"`,
		"version: 1\nenvironments: {'pr*x': {}}":                                         "invalid environment name",
		"version: 1\nenvironments: {'pr-*': {extends: qa}}":                              `environment "pr-*" extends "qa", which is not defined`,
		"version: 1\nenvironments: {'pr-*': {}, 'f-*': {extends: 'pr-*'}}":               `extends "pr-*", a pattern`,
		"version: 1\nenvironments: {a: {extends: b}, b: {extends: a}}":                   `extends itself`,
		"version: 1\nenvironments: {a: {extends: [b]}}":                                  "extends must name an environment",
		"version: 1\nlegacy: {variables: {x_y: '${env.suffix}'}}":                        "${env.suffix} is only set in the settings of an environment pattern",
		"version: 1\nlegacy: {variables: {x_y: '${env.nope}'}}":                          "unknown variable ${env.nope}",
		"version: 1\nlegacy: {variables: {x_y: '${env.name'}}":                           "without a closing }",
		"version: 1\nenvironments: {dev: {legacy: {variables: {x_y: '${env.suffix}'}}}}": `taito.yaml:2:48: environment "dev": ${env.suffix} is only set`,
		"version: 1\nlegacy: {environment: 'bad name'}":                                  `invalid environment name "bad name"`,
	}

	for config, want := range tests {
		t.Run(want, func(t *testing.T) {
			if err := check(config); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("error = %v; want %q", err, want)
			}
		})
	}
}

// config validate resolves each pattern with its sample name.
func TestValidateResolvesPatternSamples(t *testing.T) {
	err := check(
		"version: 1\nkubernetes: {context: c, namespace: n}\nenvironments: {'F-*': {kubernetes: {namespace: '${env.name}'}}}",
	)

	if err == nil || !strings.Contains(err.Error(), `environment "F-1" (pattern "F-*")`) {
		t.Errorf("error = %v", err)
	}
}

// The prefix of a pattern ends in a separator, so that d* cannot take
// database for an environment.
func TestPatternNeedsASeparator(t *testing.T) {
	for _, key := range []string{"d*", "pr*", "lo*"} {
		if err := check(
			"version: 1\nenvironments: {'" + key + "': {}}",
		); err == nil ||
			!strings.Contains(err.Error(), "ends in -, . or _") {
			t.Errorf("%s: %v", key, err)
		}
	}

	for _, key := range []string{"pr-*", "f.*", "h_*"} {
		if err := check("version: 1\nenvironments: {'" + key + "': {}}"); err != nil {
			t.Errorf("%s: %v", key, err)
		}
	}
}

func TestExpandVariables(t *testing.T) {
	vars := environmentName{name: "pr-12", pattern: "pr-*", suffix: "12"}

	for value, want := range map[string]string{
		"plain $HOME ${HOME} $$":        "plain $HOME ${HOME} $$",
		"${env.name}/${env.suffix}":     "pr-12/12",
		"$${env.name}":                  "${env.name}",
		"$$${env.name}":                 "$${env.name}",
		"a${env.name}b$${env.suffix}c":  "apr-12b${env.suffix}c",
		EscapeVariables("x${env.name}"): "x${env.name}",
		EscapeVariables("$${env.y}"):    "$${env.y}",
	} {
		if got, err := vars.expand(value); err != nil || got != want {
			t.Errorf("expand(%q) = %q, %v; want %q", value, got, err, want)
		}
	}
}

// TestSubstitutedValuesAreValidated resolves a pattern whose settings
// reach a shell, ssh, aws or SQL with names that a pattern matches and
// that look hostile: dots and dashes, and underscores, which the registry
// refuses. The values are
// validated after substitution like literal ones.
func TestSubstitutedValuesAreValidated(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
databases:
  main:
    dialect: postgres
    host: db.example.com
    name: shop
secrets:
  token: {file: {path: secrets/token}}
environments:
  pr-*:
    databases:
      main:
        name: "shop_${env.name}"
        proxy: {ssh: {server: "deploy@${env.suffix}.example.com"}}
        roles:
          manager: {user: "${env.name}_mgr", passwordSecret: token}
    secrets:
      token: {file: null, aws: {region: eu-west-1, name: "/demo/${env.name}/token"}}
      key: {google: {project: demo, name: "${env.suffix}-key"}}
    compose:
      host: "ssh://deploy@${env.suffix}.example.com"
      secrets: {directory: "/srv/demo/${env.suffix}"}
      registry: {server: "${env.suffix}.registry.example.com", username: u, passwordSecret: token}
`))

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("pr-a.b-c9")

	if err != nil {
		t.Fatal(err)
	}

	db := config.Databases["main"]

	for got, want := range map[string]string{
		db.Name: "shop_pr-a.b-c9", db.Roles.Manager.User: "pr-a.b-c9_mgr", db.Proxy.SSH.Server: "deploy@a.b-c9.example.com",
		config.Secrets["token"].AWS.Name: "/demo/pr-a.b-c9/token", config.Secrets["key"].Google.Name: "a.b-c9-key",
		config.Compose.Host: "ssh://deploy@a.b-c9.example.com", config.Compose.Secrets.Directory: "/srv/demo/a.b-c9",
		config.Compose.Registry.Server: "a.b-c9.registry.example.com",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}

	// The * matches a suffix that starts with a letter or digit: never
	// "..", which would leave the secrets directory, or "-x", an option.
	for _, name := range []string{"pr-..", "pr--x", "pr-.x", "pr-_x"} {
		if _, err := file.Resolve(
			name,
		); err == nil ||
			!strings.Contains(
				err.Error(),
				"is not defined: pattern pr-* matches only names whose part after pr- starts with a letter or digit",
			) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// A suffix that a setting does not accept fails like a literal value.
	for _, name := range []string{"pr-x_y"} {
		if _, err := file.Resolve(name); err == nil {
			t.Errorf("%s resolves", name)
		}
	}
}
