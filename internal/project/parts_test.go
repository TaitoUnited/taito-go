package project

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const partsHeader = "version: 1\nname: shop\n"

// The parts of .taito are joined with taito.yaml into one configuration.
func TestPartsAreJoinedWithTheProject(t *testing.T) {
	file, directory, err := defaultsProject(t, map[string]string{
		ConfigName:          partsHeader + "variables: {DOMAIN: example.com}\n",
		".taito/links.yaml": "links:\n  app: {url: \"http://localhost:8080\"}\n",
		".taito/tasks.yml":  "tasks:\n  hello: {command: [echo, hello]}\n",
		".taito/README.md":  "The configuration of the shop.\n",
		".taito/secrets.yaml": `secretDefaults:
  store: file
  file: {path: "secrets/${secret.name}"}
secrets:
  token: {}
`,
		".taito/environments.yaml": "environments:\n  dev: {branch: dev}\n",
		".taito/environments/prod.yaml": `# Production.
branch: main
promote: {from: dev}
links:
  app: {url: "https://${var.DOMAIN}"}
`,
		".taito/environments/test.yaml": "# No overrides.\n",
	}, LoadOptions{})

	if err != nil {
		t.Fatal(err)
	}

	if err := file.Validate(); err != nil {
		t.Fatal(err)
	}

	if got, want := file.Environments(), []string{"dev", "prod", "test"}; !slices.Equal(got, want) {
		t.Errorf("environments %v, want %v", got, want)
	}

	prod, err := file.Resolve("prod")

	if err != nil {
		t.Fatal(err)
	}

	if prod.Links["app"].URL != "https://example.com" || prod.Branch != "main" ||
		prod.Promote == nil || prod.Promote.From != "dev" {
		t.Errorf(
			"prod: link %q, branch %q, promote %v",
			prod.Links["app"].URL,
			prod.Branch,
			prod.Promote,
		)
	}

	if _, found := prod.Tasks["hello"]; !found {
		t.Errorf("tasks %v lack hello", prod.Tasks)
	}

	if secret := prod.Secrets["token"]; secret.Store() != "a file" {
		t.Errorf("the secret has store %q, want the one of secretDefaults", secret.Store())
	}

	local, err := file.Resolve(LocalEnvironment)

	if err != nil || local.Links["app"].URL != "http://localhost:8080" {
		t.Errorf("local: link %q, error %v", local.Links["app"].URL, err)
	}

	var parts []string

	for _, part := range file.Parts() {
		relative, _ := filepath.Rel(directory, part)
		parts = append(parts, filepath.ToSlash(relative))
	}

	want := []string{
		".taito/environments.yaml", ".taito/environments/prod.yaml",
		".taito/environments/test.yaml", ".taito/links.yaml", ".taito/secrets.yaml",
		".taito/tasks.yml",
	}

	if !slices.Equal(parts, want) {
		t.Errorf("parts %v, want %v", parts, want)
	}
}

// A project without the directory, or with one without parts, is as
// before.
func TestProjectWithoutParts(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no directory": {ConfigName: partsHeader},
		"the organization defaults": {
			ConfigName:                          partsHeader + "defaults: {organization: .taito/organization-defaults.yaml}\n",
			".taito/organization-defaults.yaml": "version: 1\nlinks: {docs: {url: \"https://docs.example.com\"}}\n",
		},
		"no parts in it": {ConfigName: partsHeader, ".taito/notes.txt": "x", ".taito/cache/a.yaml": "x: ["},
	} {
		file, _, err := defaultsProject(t, files, LoadOptions{})

		if err != nil || len(file.Parts()) != 0 {
			t.Errorf("%s: parts %v, error %v", name, file.Parts(), err)
		}
	}
}

// Every section, and every environment, is set in one file, and a problem
// names the file and the line that it is in.
func TestPartProblems(t *testing.T) {
	for name, test := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"a section in taito.yaml too": {
			map[string]string{
				ConfigName:          partsHeader + "links: {}\n",
				".taito/links.yaml": "links:\n  app: {url: \"http://localhost\"}\n",
			},
			[]string{".taito/links.yaml:1:1: links is also set in", "taito.yaml at line 3"},
		},
		"another section in a part": {
			map[string]string{
				ConfigName:          partsHeader,
				".taito/links.yaml": "links: {}\ntasks: {}\n",
			},
			[]string{
				".taito/links.yaml:2:1: tasks cannot be set in this part, which is for links",
				".taito/tasks.yaml or taito.yaml",
			},
		},
		"the header in a part": {
			map[string]string{
				ConfigName:              partsHeader,
				".taito/variables.yaml": "version: 1\nvariables: {}\n",
			},
			[]string{".taito/variables.yaml:1:1: version cannot be set in this part", "set it in taito.yaml"},
		},
		"a file that is no section": {
			map[string]string{ConfigName: partsHeader, ".taito/database.yaml": "databases: {}\n"},
			[]string{"database.yaml: database is not a section of taito.yaml", "databases"},
		},
		"the header as a part": {
			map[string]string{ConfigName: partsHeader, ".taito/name.yaml": "name: shop\n"},
			[]string{"name.yaml: name is not a section"},
		},
		"both extensions": {
			map[string]string{
				ConfigName:          partsHeader,
				".taito/links.yaml": "links: {}\n",
				".taito/links.yml":  "links: {}\n",
			},
			[]string{"links.yml: the section links is also in", "links.yaml"},
		},
		"an empty part": {
			map[string]string{ConfigName: partsHeader, ".taito/links.yaml": "# Later.\n"},
			[]string{"links.yaml: the part is empty; set links: in it"},
		},
		"a part that is no mapping": {
			map[string]string{ConfigName: partsHeader, ".taito/links.yaml": "- app\n"},
			[]string{"links.yaml:1:1: the file must be a mapping"},
		},
		"a key twice in a part": {
			map[string]string{
				ConfigName:          partsHeader,
				".taito/links.yaml": "links:\n  app: {url: a}\n  app: {url: b}\n",
			},
			[]string{"links.yaml", "already defined"},
		},
		"a wrong setting in a part": {
			map[string]string{
				ConfigName:          partsHeader,
				".taito/links.yaml": "links:\n  app:\n    url: \"http://localhost\"\n    colour: red\n",
			},
			[]string{".taito/links.yaml:4:5: field colour is not allowed here"},
		},
		"an environment in two files": {
			map[string]string{
				ConfigName:                      partsHeader + "environments:\n  prod: {}\n",
				".taito/environments/prod.yaml": "branch: main\n",
			},
			[]string{
				"environments/prod.yaml: the environment prod is also set in", "taito.yaml at line 4",
			},
		},
		"an environment in the part and in the directory": {
			map[string]string{
				ConfigName:                      partsHeader,
				".taito/environments.yaml":      "environments:\n  prod: {}\n",
				".taito/environments/prod.yaml": "branch: main\n",
			},
			[]string{"the environment prod is also set in", ".taito/environments.yaml at line 2"},
		},
		"a wrong setting of an environment": {
			map[string]string{
				ConfigName:                      partsHeader,
				".taito/environments/dev.yaml":  "branch: dev\n",
				".taito/environments/prod.yaml": "branch: main\npromote:\n  from: test\n",
			},
			[]string{".taito/environments/prod.yaml:3:3:", "test is not an environment"},
		},
		"an environment name that is not one": {
			map[string]string{
				ConfigName:                        partsHeader,
				".taito/environments/My Env.yaml": "branch: main\n",
			},
			[]string{"My Env.yaml"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			file, _, err := defaultsProject(t, test.files, LoadOptions{})

			if err == nil {
				err = file.Validate()
			}

			if err == nil {
				t.Fatal("no error")
			}

			for _, want := range test.want {
				if !strings.Contains(filepath.ToSlash(err.Error()), want) {
					t.Errorf("error lacks %q:\n%v", want, err)
				}
			}
		})
	}
}

func TestPartSections(t *testing.T) {
	sections := PartSections()

	for _, want := range []string{"variables", "databases", "secrets", "cloudRun", "environments"} {
		if !slices.Contains(sections, want) {
			t.Errorf("sections %v lack %s", sections, want)
		}
	}

	for _, header := range []string{"version", "name", "defaults", "legacy"} {
		if slices.Contains(sections, header) {
			t.Errorf("%s stays in %s", header, ConfigName)
		}
	}
}
