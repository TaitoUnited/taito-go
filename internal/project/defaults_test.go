package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TaitoUnited/taito-go/internal/extension/remote"
)

// defaultsProject writes taito.yaml and the other files of files, by path
// relative to a new project directory, and loads it with options. The user
// defaults are user.yaml in the directory when it is among the files.
func defaultsProject(
	t *testing.T,
	files map[string]string,
	options LoadOptions,
) (File, string, error) {
	t.Helper()

	directory := t.TempDir()

	for name, content := range files {
		path := filepath.Join(directory, name)

		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	if _, found := files["user.yaml"]; found && options.UserDefaults == "" {
		options.UserDefaults = filepath.Join(directory, "user.yaml")
	}

	file, err := LoadFileWith(filepath.Join(directory, ConfigName), options)

	return file, directory, err
}

func TestDefaultsAreMergedUnderTheProject(t *testing.T) {
	file, directory, err := defaultsProject(t, map[string]string{
		"user.yaml": `version: 1
tools: {versions: {terraform: 1.5.0, helm: 3.15.0}}
links: {handbook: {url: "https://handbook.example.com"}, old: {url: "https://old.example.com"}}
`,
		"org/defaults.yaml": `version: 1
tools: {versions: {terraform: 1.9.8}}
kubernetes: {context: "dev-cluster", namespace: "${project.name}-${env.name}"}
`,
		ConfigName: `version: 1
name: shop
defaults: {organization: org/defaults.yaml}
links: {old: null, app: {url: "https://shop.localhost"}}
tools: {versions: {kubectl: 1.31.0}}
environments:
  dev: {}
`,
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	versions := config.Tools.Versions

	// The organization defaults win over the user defaults, the project
	// over both.
	if versions["terraform"] != "1.9.8" || versions["helm"] != "3.15.0" ||
		versions["kubectl"] != "1.31.0" {
		t.Fatalf("versions = %v", versions)
	}

	if config.Kubernetes.Namespace != "shop-dev" || config.Name != "shop" {
		t.Fatalf("namespace = %q, name = %q", config.Kubernetes.Namespace, config.Name)
	}

	if _, found := config.Links["old"]; found || config.Links["handbook"].URL == "" ||
		config.Links["app"].URL == "" {
		t.Fatalf("links = %v", config.Links)
	}

	kinds := []string{}

	for _, layer := range config.Layers {
		kinds = append(kinds, layer.Kind)
	}

	if strings.Join(kinds, " ") != "user organization project" {
		t.Fatalf("layers = %v", config.Layers)
	}

	user, organization := filepath.Join(
		directory,
		"user.yaml",
	), filepath.Join(
		directory,
		"org",
		"defaults.yaml",
	)

	if config.Origins["tools.versions.helm"] != user ||
		config.Origins["tools.versions.terraform"] != organization ||
		config.Origins["kubernetes.namespace"] != organization {
		t.Fatalf("origins = %v", config.Origins)
	}

	if _, found := config.Origins["tools.versions.kubectl"]; found {
		t.Fatalf("a setting of taito.yaml has an origin: %v", config.Origins)
	}
}

func TestUserFilesCanBeTurnedOff(t *testing.T) {
	file, _, err := defaultsProject(t, map[string]string{
		"user.yaml":       "version: 1\ntools: {versions: {helm: 3.15.0}}\n",
		UserOverridesName: "version: 1\ntools: {versions: {kubectl: 1.0.0}}\n",
		ConfigName:        "version: 1\ndefaults: {user: false}\n",
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	if config.Tools != nil || len(config.Layers) != 1 {
		t.Fatalf("tools = %v, layers = %v", config.Tools, config.Layers)
	}
}

func TestOverridesApplyToLocalOnly(t *testing.T) {
	file, directory, err := defaultsProject(t, map[string]string{
		UserOverridesName: "version: 1\ndatabases: {db: {port: 7000}}\n",
		ConfigName: `version: 1
databases: {db: {dialect: postgres, host: 127.0.0.1, port: 5432, name: shop, user: shop}}
environments:
  dev: {}
`,
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	local, err := file.Resolve("")

	if err != nil {
		t.Fatal(err)
	}

	dev, err := file.Resolve("dev")

	if err != nil {
		t.Fatal(err)
	}

	if local.Databases["db"].Port != 7000 || dev.Databases["db"].Port != 5432 {
		t.Fatalf("local port %d, dev port %d", local.Databases["db"].Port, dev.Databases["db"].Port)
	}

	if len(dev.Layers) != 1 ||
		local.Origins["databases.db.port"] != filepath.Join(directory, UserOverridesName) {
		t.Fatalf("dev layers %v, local origins %v", dev.Layers, local.Origins)
	}

	// Without UserOverrides, as in CI/CD, the file is not read.
	file, _, err = defaultsProject(t, map[string]string{
		UserOverridesName: "version: 1\ndatabases: {db: {port: 7000}}\n",
		ConfigName:        "version: 1\ndatabases: {db: {dialect: postgres, host: 127.0.0.1, port: 5432, name: shop, user: shop}}\n",
	}, LoadOptions{})

	if err != nil {
		t.Fatal(err)
	}

	if local, err := file.Resolve(""); err != nil || local.Databases["db"].Port != 5432 {
		t.Fatalf("port %d, %v", local.Databases["db"].Port, err)
	}
}

func TestDefaultsNeverMakeLocalRemote(t *testing.T) {
	project := `version: 1
databases: {db: {dialect: postgres, host: db, port: 5432, name: shop, user: shop}}
environments:
  dev: {}
`
	file, directory, err := defaultsProject(t, map[string]string{
		"user.yaml": `version: 1
secrets: {token: {google: {project: acme-shared, name: token}}}
`,
		UserOverridesName: "version: 1\ndatabases: {db: {host: db.example.com}}\n",
		ConfigName:        project,
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	_, err = file.Resolve("")

	if err == nil {
		t.Fatal("local resolved with a remote database and secret from the defaults")
	}

	message := err.Error()

	for _, want := range []string{
		filepath.Join(directory, UserOverridesName) + ":2:", `database "db" of local is remote (host db.example.com)`,
		filepath.Join(directory, "user.yaml") + ":2:", `secret "token" of local is in Google Secret Manager`,
	} {
		if !strings.Contains(message, want) {
			t.Errorf("error lacks %q:\n%s", want, message)
		}
	}

	// Other environments are not local.
	if _, err := file.Resolve("dev"); err != nil {
		t.Fatal(err)
	}

	// Without the files, as in CI/CD, local resolves.
	file, _, err = defaultsProject(t, map[string]string{ConfigName: project}, LoadOptions{})

	if err != nil {
		t.Fatal(err)
	}

	if _, err := file.Resolve(""); err != nil {
		t.Fatal(err)
	}
}

func TestOverridesSetOnlyTheLegacyVariables(t *testing.T) {
	file, _, err := defaultsProject(t, map[string]string{
		UserOverridesName: "version: 1\nlegacy: {variables: {db_database_port: \"6001\"}}\n",
		ConfigName:        "version: 1\nlegacy: {project: shop, variables: {db_database_port: \"5001\"}}\nenvironments: {dev: {}}\n",
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	local, err := file.Resolve("")

	if err != nil || local.Legacy.Variables["db_database_port"] != "6001" ||
		local.Legacy.Project != "shop" {
		t.Fatalf("legacy = %+v, err = %v", local.Legacy, err)
	}

	for _, overrides := range []string{"version: 1\nlegacy: {plugins: [docker]}\n", "version: 1\nplugins: []\n"} {
		_, _, err := defaultsProject(
			t,
			map[string]string{UserOverridesName: overrides, ConfigName: "version: 1\n"},
			LoadOptions{UserOverrides: true},
		)

		if err == nil || !strings.Contains(err.Error(), "cannot be set in") {
			t.Errorf("%q: err = %v", overrides, err)
		}
	}
}

func TestOverridesCannotSetComposeHost(t *testing.T) {
	file, directory, err := defaultsProject(t, map[string]string{
		UserOverridesName: "version: 1\ncompose: {host: ssh://deploy@server.example.com}\n",
		ConfigName:        "version: 1\ncompose: {}\n",
	}, LoadOptions{UserOverrides: true})

	if err != nil {
		t.Fatal(err)
	}

	_, err = file.Resolve("")

	if err == nil ||
		!strings.Contains(err.Error(), filepath.Join(directory, UserOverridesName)+":2:") ||
		!strings.Contains(err.Error(), "compose.host cannot be set for local") {
		t.Fatalf("err = %v", err)
	}
}

func TestDefaultsProblemsNameTheirFile(t *testing.T) {
	tests := map[string]struct{ defaults, want string }{
		"environments": {
			"version: 1\nenvironments: {dev: {}}\n",
			"user.yaml:2:1: environments cannot be set in the user defaults",
		},
		"version": {"tools: {versions: {helm: 3.15.0}}\n", "user.yaml:1:1: set version: 1"},
		"unknown": {"version: 1\ntools: {verions: {}}\n", "user.yaml:2:9"},
		"variable": {
			"version: 1\nlinks: {app: {url: \"https://${env.nme}.example.com\"}}\n",
			"unknown variable ${env.nme}",
		},
		"base host": {
			"version: 1\ncompose: {host: ssh://server}\n",
			"user.yaml:2:11: set compose.host under environments.ENV.compose",
		},
	}

	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, _, err := defaultsProject(
				t,
				map[string]string{
					"user.yaml": test.defaults,
					ConfigName:  "version: 1\ncompose: {}\n",
				},
				LoadOptions{},
			)

			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("err = %v, want %q", err, test.want)
			}

			if err := ValidateDefaults(
				writeTemp(t, test.defaults),
			); name != "base host" &&
				err == nil {
				t.Fatal("ValidateDefaults accepted the file")
			}
		})
	}
}

func writeTemp(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "user.yaml")

	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestValidateDefaultsAcceptsAValidFile(t *testing.T) {
	path := writeTemp(
		t,
		"version: 1\nkubernetes: {context: c, namespace: \"${project.name}-${env.name}\"}\ntools: {versions: {helm: 3.15.0}}\n",
	)

	if err := ValidateDefaults(path); err != nil {
		t.Fatal(err)
	}
}

func TestMissingUserDefaults(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "absent.yaml")

	if _, _, err := defaultsProject(
		t,
		map[string]string{ConfigName: "version: 1\n"},
		LoadOptions{UserDefaults: missing},
	); err != nil {
		t.Fatalf("a missing default file is an error: %v", err)
	}

	_, _, err := defaultsProject(
		t,
		map[string]string{ConfigName: "version: 1\n"},
		LoadOptions{UserDefaults: missing, RequireUserDefaults: true},
	)

	if err == nil || !strings.Contains(err.Error(), "absent.yaml") {
		t.Fatalf("err = %v", err)
	}
}

func TestRemoteOrganizationDefaults(t *testing.T) {
	cached := writeTemp(t, "version: 1\ntools: {versions: {helm: 3.15.0}}\n")
	located := ""
	options := LoadOptions{Defaults: func(source remote.Source) (string, error) {
		located = source.Raw
		return cached, nil
	}}

	source := "git+https://github.com/acme/taito-defaults.git#v3:defaults.yaml"
	file, _, err := defaultsProject(
		t,
		map[string]string{ConfigName: "version: 1\ndefaults: {organization: \"" + source + "\"}\n"},
		options,
	)

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil || config.Tools.Versions["helm"] != "3.15.0" || located != source ||
		config.Layers[0].Source != source {
		t.Fatalf("config %+v, located %q, err %v", config.Tools, located, err)
	}

	// A remote source must name the file.
	_, _, err = defaultsProject(
		t,
		map[string]string{
			ConfigName: "version: 1\ndefaults: {organization: \"git+https://github.com/acme/d.git#v3\"}\n",
		},
		options,
	)

	if err == nil || !strings.Contains(err.Error(), "must name the defaults file after its colon") {
		t.Fatalf("err = %v", err)
	}

	// A local path stays in the project.
	_, _, err = defaultsProject(
		t,
		map[string]string{ConfigName: "version: 1\ndefaults: {organization: ../defaults.yaml}\n"},
		options,
	)

	if err == nil || !strings.Contains(err.Error(), "relative to the project root") {
		t.Fatalf("err = %v", err)
	}
}

func TestProjectVariable(t *testing.T) {
	file, err := parseConfig(
		[]byte(
			"version: 1\nname: shop\nlinks: {app: {url: \"https://${project.name}.example.com/$${project.name}\"}}\n",
		),
	)

	if err != nil {
		t.Fatal(err)
	}

	config, err := file.Resolve("")

	if err != nil || config.Links["app"].URL != "https://shop.example.com/${project.name}" {
		t.Fatalf("url = %q, err = %v", config.Links["app"].URL, err)
	}

	_, err = parseConfig(
		[]byte("version: 1\nlinks: {app: {url: \"https://${project.name}.example.com\"}}\n"),
	)

	if err == nil || !strings.Contains(err.Error(), "set name in taito.yaml") {
		t.Fatalf("err = %v", err)
	}

	for _, config := range []string{"version: 1\nname: \"my shop\"\n", "version: 1\nenvironments: {dev: {name: other}}\n"} {
		if _, err := parseConfig([]byte(config)); err == nil {
			t.Fatalf("accepted %q", config)
		}
	}

	got := EscapeVariables("${project.name} ${env.name}")

	if got != "$${project.name} $${env.name}" {
		t.Fatalf("EscapeVariables = %q", got)
	}
}

func TestLongNameProblems(t *testing.T) {
	file, err := parseConfig([]byte(`version: 1
name: a-project-name-of-forty-characters-long1
kubernetes: {context: dev, namespace: "${project.name}-${env.name}"}
environments:
  dev: {kubernetes: {namespace: dev}}
  "pr-*": {}
`))

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	problems := file.LongNameProblems()

	if len(problems) != 1 || !strings.Contains(problems[0], "pr-999999999999999999999999999") {
		t.Fatalf("problems = %v", problems)
	}
}

// TestUserDefaultsCannotListPlugins keeps the plugins, whose hooks and
// steps change what commands do, the same on every computer and in CI/CD:
// the organization defaults may list them, the user defaults may not.
func TestUserDefaultsCannotListPlugins(t *testing.T) {
	_, _, err := defaultsProject(t, map[string]string{
		"user.yaml": "version: 1\nplugins: [git+https://github.com/me/hooks.git#v1]\n",
		ConfigName:  "version: 1\n",
	}, LoadOptions{})

	if err == nil || !strings.Contains(err.Error(), "plugins cannot be set in the user defaults") {
		t.Errorf("err = %v", err)
	}

	// The organization defaults may list one; this one does not exist.
	_, _, err = defaultsProject(t, map[string]string{
		"org.yaml": "version: 1\nplugins: [plugins/acme]\n",
		ConfigName: "version: 1\ndefaults: {organization: org.yaml}\n",
	}, LoadOptions{})

	if err == nil || strings.Contains(err.Error(), "cannot be set") ||
		!strings.Contains(err.Error(), "plugins/acme") {
		t.Errorf("organization plugins: err = %v", err)
	}
}
