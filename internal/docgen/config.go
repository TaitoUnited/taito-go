package docgen

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/TaitoUnited/taito-go/internal/extension"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// configReference returns the taito.yaml and plugin manifest reference
// pages by file name.
func configReference() (map[string]string, error) {
	pages := map[string]string{}
	sections := configSections()

	var index page

	index.frontMatterLabel(
		"taito.yaml",
		"Every section and setting of taito.yaml, the project configuration of Taito Go, with a complete example.",
		"Overview",
		0,
	)
	index.paragraph(
		"`taito.yaml` configures a project for Taito Go: its environments, databases, secrets, images, deployments, " +
			"tasks and links, and the plugins that extend Taito. Taito reads the nearest `taito.yaml` from the working directory up, " +
			"so commands work from any subdirectory of the project.",
	)
	index.markdown(
		"The base configuration, at the top level, usually describes local development. The `environments` section " +
			"overrides it for remote environments such as `dev` and `prod`, which commands select with `--env`. Without `--env`, " +
			"commands run in `local`: the base configuration with the overrides of `environments.local`, if it is defined. " +
			"For a walkthrough, see [Write taito.yaml](" + SiteBase + "guides/configure/write-taito-yaml/).",
	)
	index.heading("Editor support")
	index.paragraph(
		"Editors that use the YAML language server, such as VS Code with the YAML extension, check and complete " +
			"`taito.yaml` with its JSON Schema when the file starts with this comment:",
	)
	index.code("yaml", "# yaml-language-server: $schema="+SchemaBase+"taito.schema.json")
	index.paragraph(
		"Run `" + rootName + " config validate` to check the file and every environment from the command line.",
	)
	index.heading("Parts")
	index.markdown(
		"A project can keep sections in files of their own, the parts, in the `" + project.PartsDirectory +
			"` directory next to `taito.yaml`: `" + project.PartsDirectory + "/databases.yaml` holds the `databases` " +
			"section, and `" + project.PartsDirectory + "/environments/prod.yaml` the settings of the environment " +
			"`prod`. Taito joins them with `taito.yaml` and checks the result as one configuration. `version`, `name` " +
			"and `defaults` stay in `taito.yaml`. See [Split taito.yaml into parts](" + SiteBase +
			"guides/configure/split-taito-yaml/).",
	)
	index.heading("Sections")

	var rows [][]string

	for order, section := range sections {
		file := kebab(section.name)
		description := firstSentence(environmentsDoc)

		if section.name != "environments" {
			description = firstSentence(describe(section))
		}

		rows = append(
			rows,
			[]string{
				fmt.Sprintf("[`%s`](%sreference/config/%s/)", section.name, SiteBase, file),
				cell(description),
			},
		)

		content, err := sectionPage(section, order+10)

		if err != nil {
			return nil, err
		}

		pages[file+".mdx"] = content
	}

	index.table([]string{"Section", "Description"}, rows)
	index.heading("Validation")
	index.bullets(rulesOf("project.config"))
	index.heading("Example")
	index.paragraph(
		"A project with a local Docker Compose setup, and `dev` and `prod` environments on Google Cloud and Kubernetes:",
	)
	index.code("yaml", configExample)
	index.related([]link{
		{"Write taito.yaml", "guides/configure/write-taito-yaml/"},
		{"Projects and taito.yaml", "concepts/projects-and-taito-yaml/"},
		{"Environment overrides", "guides/configure/environment-overrides/"},
		{"Validate and explain configuration", "guides/configure/validate-and-explain/"},
		{"taito-plugin.yaml reference", "reference/config/plugin-manifest/"},
	})
	pages["index.mdx"] = index.String()
	pages["plugin-manifest.mdx"] = manifestPage()

	return pages, nil
}

// configSections lists the top-level sections of taito.yaml, with
// environments after plugins.
func configSections() []field {
	var sections []field

	for _, f := range fieldsOf(project.ConfigType()) {
		sections = append(sections, f)

		if f.name == "plugins" {
			sections = append(sections, field{name: "environments"})
		}
	}

	return sections
}

func kebab(name string) string {
	var out strings.Builder

	for _, r := range name {
		if unicode.IsUpper(r) {
			out.WriteString("-")
		}

		out.WriteRune(unicode.ToLower(r))
	}

	return out.String()
}

func sectionPage(section field, order int) (string, error) {
	var p page

	if section.name == "environments" {
		return environmentsPage(order), nil
	}

	description := describe(section)
	guide := sectionGuides[section.name]
	// The first sentence is the lede of the page, under its title; the
	// text continues from there.
	lede := firstSentence(description)
	p.frontMatter(section.name, strings.ReplaceAll(lede, "`", ""), order)

	if rest := strings.TrimSpace(strings.TrimPrefix(joinLines(description), lede)); rest != "" {
		p.paragraph(codify(rest, nil))
	}

	p.markdown(guide.intro)

	switch {
	case slices.Contains(project.RootOnly(), section.name):
		p.paragraph(
			"Only the base configuration sets `" + section.name + "`; environments cannot override it.",
		)
	case section.name == "plugins":
		p.paragraph(
			"Environments cannot change the list, but they can override the settings of a plugin; " +
				"see [environments](" + SiteBase + "reference/config/environments/).",
		)
	default:
		p.paragraph(
			"Environments can override the section; see [environments](" + SiteBase + "reference/config/environments/).",
		)
	}

	writeTables(&p, section.name, section, true)
	p.bullets(rulesOf("section." + section.name))

	if section.name == "variables" {
		writeTaitoValues(&p)
	}

	example, found := sectionExamples[section.name]

	if !found {
		return "", fmt.Errorf("section %s has no example in internal/docgen", section.name)
	}

	p.heading("Example")
	p.code("yaml", example)
	p.related(guide.related)

	return p.String(), nil
}

// writeTaitoValues lists the values that Taito provides, from
// project.TaitoValues.
func writeTaitoValues(p *page) {
	p.heading("Values that Taito provides")
	p.paragraph(
		"Next to the variables of this section, Taito provides a fixed set of values for the environment " +
			"that a command runs for. Project files read them like variables, and `taito.yaml` cannot set them. " +
			"`<DATABASE>` is the name of a database under `databases` in upper case, with every other " +
			"character than a letter or a digit as `_`: `TAITO_DATABASE_REPORT_DB_HOST` for `report-db`. " +
			"A Terraform module reads them in lower case, such as `var.taito_env`.",
	)

	rows := make([][]string, len(project.TaitoValues))

	for index, value := range project.TaitoValues {
		rows[index] = []string{"`" + value.Name + "`", value.From, value.Description}
	}

	p.table([]string{"Value", "From", "Description"}, rows)
}

func environmentsPage(order int) string {
	var p page

	guide := sectionGuides["environments"]

	lede := firstSentence(environmentsDoc)
	p.frontMatter("environments", lede, order)
	p.paragraph(
		codify(strings.TrimSpace(strings.TrimPrefix(joinLines(environmentsDoc), lede)), nil),
	)
	p.markdown(guide.intro)
	p.paragraph(
		"Commands select an environment with `--env`. Without it they run in `local`, which needs no entry: " +
			"without one, `local` is the base configuration, which usually describes local development. " +
			"`" + rootName + " config explain --env NAME` shows the result of the overrides.",
	)
	p.paragraph(
		"A key that ends in `-*`, `.*` or `_*`, such as `pr-*`, is a pattern. `--env pr-123` selects the environment of that name " +
			"if taito.yaml defines one, and otherwise the pattern that matches it: a name that starts with the part before the `*` " +
			"and has at least one character more. A pattern never matches `local`, and two patterns may not match the same names.",
	)
	p.paragraph(
		"String values, in every environment, in the base configuration and in defaults files, may use three variables: `" +
			project.NameVariable + "`, the name of the environment, such as `pr-123`; in the settings of a pattern only, `" +
			project.SuffixVariable + "`, the part that the `*` matched, such as `123`; and `" + project.ProjectVariable +
			"`, the [`name`](" + SiteBase + "reference/config/name/) of the project. Write `$${env.` or `$${project.` for a literal `${env.` " +
			"or `${project.`. Keys are never replaced. Validation checks the values after the variables are replaced; " +
			"`" + rootName + " config validate` resolves each pattern with `1` in place of its `*`, such as `pr-1`, and warns when a 30-character " +
			"name, such as `pr-` and 27 digits, breaks a limit, such as the 53 characters of a Helm release name.",
	)
	p.heading("environments")
	p.table(
		fieldHeader,
		[][]string{
			{
				"`environments`",
				"map of objects",
				"-",
				"-",
				cell("The settings of each environment, by environment name or pattern. Keys: " +
					patternOf(
						project.ConfigType(),
						"environment",
					).text + "; names: " + patternOf(project.ConfigType(), "name").text +
					". An empty or null environment has no settings of its own."),
			},
		},
	)
	p.heading("environments.NAME")
	p.paragraph(
		"An environment takes every section of the base configuration except `" + strings.Join(
			project.RootOnly(),
			"`, `",
		) +
			"`, with the same fields; settings that the base configuration sets need not be repeated. `plugins` differs: it gives plugins settings by plugin name.",
	)
	p.table(
		fieldHeader,
		[][]string{
			{
				"`extends`",
				"string",
				"-",
				"-",
				cell(extendsDoc + " It names an environment, not a pattern; " +
					"chains are allowed, cycles are not."),
			},
		},
	)
	p.heading("environments.NAME.plugins.NAME")
	p.paragraph(environmentPluginsDoc)
	p.table(fieldHeader, fieldRows(project.EnvironmentPluginType()))
	p.bullets(rulesOf("section.environments"))
	p.heading("Example")
	p.code("yaml", sectionExamples["environments"])
	p.related(guide.related)

	return p.String()
}

var fieldHeader = []string{"Field", "Type", "Required", "Default", "Description"}

// writeTables writes a table for the struct that f holds, through maps and
// lists, and then for the structs of its fields. top writes a table for a
// section that holds no struct.
func writeTables(p *page, path string, f field, top bool) {
	t, path := container(f.typ, path)

	if t.Kind() != reflect.Struct || t == manifestTasks || t == commandType {
		if top {
			p.heading(path)
			p.table(fieldHeader, [][]string{fieldRow(f)})
		}

		return
	}

	p.heading(path)

	if !top {
		p.paragraph(codify(describe(f), nil))
	}

	if note := keysNote(f); note != "" && path != f.name {
		p.paragraph(note)
	}

	p.table(fieldHeader, fieldRows(t))
	p.bullets(rulesOf(typeKey(t)))

	for _, child := range fieldsOf(t) {
		writeTables(p, path+"."+child.name, child, false)
	}
}

// container follows maps and lists to the type of their values, adding
// NAME and [] to path.
func container(t reflect.Type, path string) (reflect.Type, string) {
	for {
		t = elem(t)

		switch t.Kind() {
		case reflect.Map:
			t, path = t.Elem(), path+".NAME"
		case reflect.Slice:
			t, path = t.Elem(), path+"[]"
		default:
			return t, path
		}
	}
}

func keysNote(f field) string {
	switch {
	case f.rules.keys != "":
		return "Names: " + patternOf(f.owner, f.rules.keys).text + "."
	case f.rules.keyEnum != nil:
		return "Names: `" + strings.Join(f.rules.keyEnum, "`, `") + "`."
	default:
		return ""
	}
}

func fieldRows(t reflect.Type) [][]string {
	var rows [][]string

	for _, f := range fieldsOf(t) {
		rows = append(rows, fieldRow(f))
	}

	return rows
}

func fieldRow(f field) []string {
	required := "-"

	if f.rules.required {
		required = "yes"
	}

	description := strings.TrimSpace(codify(describe(f), nil) + " " + constraints(f))

	return []string{
		codeCell(f.name),
		typeName(f.typ),
		required,
		defaultCell(f.rules.def),
		cell(description),
	}
}

// defaultCell describes a default value: a single word as code, such as
// `postgres`, and a description in words as text.
func defaultCell(value string) string {
	if value != "" && !strings.ContainsAny(value, " `") {
		return codeCell(value)
	}

	return cell(value)
}

// typeName describes a type in words.
func typeName(t reflect.Type) string {
	if elem(t) == manifestTasks && t != manifestTasks {
		return "map of objects"
	}

	t = elem(t)

	switch {
	case t == commandType, t == valuePaths:
		return "string or list of strings"
	case slices.Contains(stepTypes, t):
		return "string, list of strings or object"
	}

	switch t.Kind() {
	case reflect.Struct:
		if slices.ContainsFunc(fieldsOf(t), func(f field) bool { return f.rules.short }) {
			return "string or object"
		}

		return "object"
	case reflect.String:
		return "string"
	case reflect.Int:
		return "integer"
	case reflect.Bool:
		return "boolean"
	case reflect.Slice:
		return "list of " + plural(typeName(t.Elem()))
	case reflect.Map:
		return "map of " + plural(typeName(t.Elem()))
	default:
		return "any"
	}
}

func plural(name string) string {
	if name == "any" {
		return "values"
	}

	words := strings.Fields(name)

	for index, word := range words {
		if word == "string" || word == "object" || word == "integer" || word == "boolean" ||
			word == "list" ||
			word == "map" {
			words[index] += "s"
		}

		if word == "list" || word == "map" {
			break
		}
	}

	return strings.Join(words, " ")
}

// constraints describes the schema tags of a field.
func constraints(f field) string {
	var parts []string

	r := f.rules
	add := func(format string, args ...any) { parts = append(parts, fmt.Sprintf(format, args...)) }
	list := func(values []string) string { return "`" + strings.Join(values, "`, `") + "`" }

	if r.enum != nil {
		add("One of %s.", list(r.enum))
	}

	if r.pattern != "" {
		add("Format: %s.", patternOf(f.owner, r.pattern).text)
	}

	if r.items != "" {
		add("Items: %s.", patternOf(f.owner, r.items).text)
	}

	if r.keys != "" && elem(f.typ).Kind() == reflect.Map &&
		elem(f.typ).Elem().Kind() != reflect.Struct {
		add("Names: %s.", patternOf(f.owner, r.keys).text)
	}

	if r.keyEnum != nil {
		add("Names: %s.", list(r.keyEnum))
	}

	if r.values != "" {
		add("Values: %s.", patternOf(f.owner, r.values).text)
	}

	switch {
	case r.min != nil && r.max != nil:
		add("From %d to %d.", *r.min, *r.max)
	case r.min != nil:
		add("At least %d.", *r.min)
	}

	if r.minItems != nil {
		items := fmt.Sprintf(
			"at least %d item%s",
			*r.minItems,
			map[bool]string{true: "s"}[*r.minItems != 1],
		)

		if elem(f.typ).Kind() == reflect.Map {
			add("Each list has %s.", items)
		} else {
			add("At %s.", strings.TrimPrefix(items, "at "))
		}
	}

	if r.maxLength != nil {
		add("At most %d characters.", *r.maxLength)
	}

	if r.unique {
		add("No duplicates.")
	}

	return strings.Join(parts, " ")
}

func manifestPage() string {
	var p page

	t := reflect.TypeFor[extension.Manifest]()

	p.frontMatter(
		"taito-plugin.yaml",
		"Every field of taito-plugin.yaml, the manifest that declares the tasks, commands, steps, hooks and settings of a Taito Go plugin.",
		100,
	)
	p.paragraph(
		"`taito-plugin.yaml` declares a plugin: its tasks and, in version 2, its commands, workflow steps, hooks, " +
			"providers and settings. Projects list plugins in the [`plugins`](" + SiteBase + "reference/config/plugins/) section " +
			"of `taito.yaml`. Unknown fields are errors.",
	)
	p.paragraph("Executables that start with `./` are relative to the plugin directory. " +
		"Editors that use the YAML language server check manifests with the JSON Schema when the file starts with this comment:")
	p.code("yaml", "# yaml-language-server: $schema="+SchemaBase+"taito-plugin.schema.json")
	p.heading("Manifest")
	p.table(fieldHeader, fieldRows(t))
	p.bullets(rulesOf(typeKey(t)))

	for _, child := range fieldsOf(t) {
		writeTables(&p, child.name, child, false)
	}

	p.heading("Example")
	p.code("yaml", manifestExample)
	p.related([]link{
		{"Writing a plugin", "extend/plugins/"},
		{"Plugin settings and environments", "extend/plugin-settings/"},
		{"Testing a plugin", "extend/testing-plugins/"},
		{"Extension SDK and helper commands", "extend/sdk/"},
	})

	return p.String()
}

// sectionGuide adds to the page of a section what the doc comments of the
// configuration types do not say: when to use it, and where to read more.
type sectionGuide struct {
	// intro is Markdown.
	intro   string
	related []link
}

var sectionGuides = map[string]sectionGuide{
	"version": {
		intro: "Every `taito.yaml` starts with `version: 1`, so that a later format can be told apart.",
		related: []link{
			{"Write taito.yaml", "guides/configure/write-taito-yaml/"},
			{"Projects and taito.yaml", "concepts/projects-and-taito-yaml/"},
		},
	},
	"name": {
		intro: "Name the project when settings or tasks need its name. Settings use it as `" + project.ProjectVariable +
			"`, which lets organization defaults name Kubernetes namespaces, Helm releases and secrets after the project; " +
			"tasks get it in `TAITO_PROJECT`. Environments and defaults files cannot set it.",
		related: []link{
			{"User and organization defaults", "guides/configure/user-and-organization-defaults/"},
			{"Environment overrides", "guides/configure/environment-overrides/"},
		},
	},
	"defaults": {
		intro: "`taito.yaml` is merged onto defaults: the user defaults in `~/.taito/defaults.yaml`, then the organization " +
			"defaults that this section names. Environments override the result, and each developer's `taito.user.yaml` " +
			"overrides `local` last. In CI/CD only the organization defaults are read. " +
			"[`" + rootName + " config explain`](" + SiteBase + "reference/cli/config/) lists the files and the settings that each one set.",
		related: []link{
			{"User and organization defaults", "guides/configure/user-and-organization-defaults/"},
			{"Validate and explain configuration", "guides/configure/validate-and-explain/"},
		},
	},
	"plugins": {
		intro: "Use plugins for tasks, commands and workflow steps that several projects share. A plugin is a directory with " +
			"a `taito-plugin.yaml` manifest, in the project itself or in a git repository or archive that is pinned to a " +
			"version. `" + rootName + " extension fetch` downloads remote plugins into the cache.",
		related: []link{
			{"Providers and plugins", "concepts/providers-and-plugins/"},
			{"Remote plugins", "extend/remote-plugins/"},
			{"Plugin settings and environments", "extend/plugin-settings/"},
			{"taito-plugin.yaml reference", "reference/config/plugin-manifest/"},
		},
	},
	"environments": {
		intro: "Use environments for the settings that differ between local development and remote environments, " +
			"such as database hosts and proxies, Kubernetes contexts, secret projects and link URLs.",
		related: []link{
			{"Environments and overrides", "concepts/environments/"},
			{"Environment overrides", "guides/configure/environment-overrides/"},
			{"Validate and explain configuration", "guides/configure/validate-and-explain/"},
		},
	},
	"variables": {
		intro: "Use `variables` for what the files of the project need and `taito.yaml` has no setting for: " +
			"a domain name, the region of a cloud project, a feature switch. Docker Compose files read them as " +
			"`${NAME}`, tasks and plugins as environment variables, Terraform modules as input variables, and " +
			"rendered values files as `${NAME}`. Settings of `taito.yaml` itself read them as `${var.NAME}`. " +
			"[`" + rootName + " config explain`](" + SiteBase + "reference/cli/config/) prints each variable of an " +
			"environment with where its value comes from.",
		related: []link{
			{"Variables", "concepts/variables/"},
			{"Environment overrides", "guides/configure/environment-overrides/"},
			{"Docker Compose", "providers/docker-compose/"},
			{"Terraform modules", "guides/deploy/terraform/"},
		},
	},
	"databases": {
		intro: "Each database is a target of the [`" + rootName + " database`](" + SiteBase + "reference/cli/database/) commands, " +
			"which connect to its `host` and `port`. Locally it is usually a Docker Compose service; in a remote environment, " +
			"override `host`, `port` and `proxy` to reach it through the Cloud SQL Auth Proxy or a Kubernetes pod.",
		related: []link{
			{"Connect and proxy", "guides/databases/connect/"},
			{"TLS and database proxies", "guides/databases/tls-and-proxies/"},
			{"Database users and roles", "guides/databases/users-and-roles/"},
			{"Schema migrations", "guides/databases/migrations/"},
		},
	},
	"secrets": {
		intro: "Name the secrets that the project needs, such as database passwords and API tokens, and where each one is " +
			"stored. Databases (`passwordSecret`) and tasks (`secretRefs`) refer to them by name, and " +
			"[`" + rootName + " secret`](" + SiteBase + "reference/cli/secret/) reads and writes them.",
		related: []link{
			{"Secrets model", "concepts/secrets/"},
			{"Secret stores", "guides/secrets/secret-stores/"},
			{"Read and write secrets", "guides/secrets/read-and-write/"},
		},
	},
	"secretDefaults": {
		intro: "Use `secretDefaults` when the secrets of an environment are in one store and their names follow one pattern, " +
			"such as `my-project-dev-api-key` in the Google Cloud project `my-project-dev`. Name the store and its shared " +
			"settings once, with `" + project.SecretNameVariable + "` where each secret's name goes, and each secret needs " +
			"only its name: `api-key: {}`. Override `secretDefaults` for each environment, such as a `file` store for " +
			"`local` and another project for `prod`. A secret that sets its store, or one setting of it, keeps what it sets. " +
			"[`" + rootName + " config explain`](" + SiteBase + "reference/cli/config/) shows where each secret resolves to.",
		related: []link{
			{"Secrets model", "concepts/secrets/"},
			{"Secret stores", "guides/secrets/secret-stores/"},
			{"Environment overrides", "guides/configure/environment-overrides/"},
		},
	},
	"images": {
		intro: "Describe how to build each container image with Docker Bake, and where to copy it when it is released. " +
			"[`" + rootName + " image`](" + SiteBase + "reference/cli/image/) `bake` and `promote` use these settings.",
		related: []link{
			{"Build and bake images", "guides/build-and-release/build-images/"},
			{"Promote images between environments", "guides/build-and-release/promote-images/"},
		},
	},
	"deployments": {
		intro: "Describe the Terraform modules, Helm releases and Pulumi programs of the project, and combine them with tasks into workflows. " +
			"[`" + rootName + " deploy`](" + SiteBase + "reference/cli/deploy/) runs a workflow by name, and the " +
			"[`" + rootName + " environment`](" + SiteBase + "reference/cli/environment/) commands run the workflows that `lifecycle` names.",
		related: []link{
			{"Deployment workflows", "guides/deploy/workflows/"},
			{"Terraform modules", "guides/deploy/terraform/"},
			{"Helm releases", "guides/deploy/helm/"},
			{"Pulumi programs", "guides/deploy/pulumi/"},
			{"Create an environment", "guides/environments/create/"},
		},
	},
	"cloudRun": {
		intro: "Name the Google Cloud Run services of the project, usually for each environment, for the " +
			"[`" + rootName + " cloud-run`](" + SiteBase + "reference/cli/cloud-run/) commands.",
		related: []link{
			{"Cloud Run services", "guides/deploy/cloud-run/"},
			{"Google Cloud Run", "providers/google-cloud-run/"},
		},
	},
	"kubernetes": {
		intro: "Name the cluster and namespace of the project, usually for each environment, and the workloads that the " +
			"[`" + rootName + " kubernetes`](" + SiteBase + "reference/cli/kubernetes/) commands address. Helm releases, Kubernetes " +
			"secrets and Kubernetes database proxies use the same context and namespace.",
		related: []link{
			{"Kubernetes operations", "guides/deploy/kubernetes/"},
			{"Targets", "concepts/targets/"},
			{"Kubernetes", "providers/kubernetes/"},
		},
	},
	"compose": {
		intro: "Describe the Docker Compose project that [`" + rootName + " compose`](" + SiteBase + "reference/cli/compose/) runs " +
			"for local development; without this section those commands refuse to run. Remote environments usually " +
			"turn it off with `compose: null`.",
		related: []link{
			{"Start, stop and restart", "guides/local-development/start-and-stop/"},
			{"Logs, shell and exec", "guides/local-development/logs-shell-exec/"},
			{"Docker Compose", "providers/docker-compose/"},
		},
	},
	"tasks": {
		intro: "Use tasks for the project commands that developers and CI/CD run, such as linting, loading test data or " +
			"publishing, so that everyone runs them the same way with [`" + rootName + " task run`](" + SiteBase + "reference/cli/task/).",
		related: []link{
			{"Project tasks", "extend/tasks/"},
			{"Read and write secrets", "guides/secrets/read-and-write/"},
		},
	},
	"links": {
		intro: "Name the URLs that developers need, such as the application, admin pages and dashboards, and override them " +
			"for each environment. [`" + rootName + " links`](" + SiteBase + "reference/cli/links/) lists them and `" + rootName + " open` opens one.",
		related: []link{
			{"Project links", "guides/links-and-tools/links/"},
		},
	},
	"branch": {
		intro: "Name the Git branch of an environment when CI/CD deploys the environment on a push to that branch. " +
			"[`" + rootName + " promote`](" + SiteBase + "reference/cli/promote/) reads it to know which branches to compare and move. " +
			"Set it under `environments.NAME`; other commands do not use it.",
		related: []link{
			{
				"Promote a branch to the next environment",
				"guides/build-and-release/promote-branches/",
			},
			{rootName + " promote", "reference/cli/promote/"},
		},
	},
	"promote": {
		intro: "Describe how the branch of another environment is promoted to the branch of this one: where from, which " +
			"changes need a second look, and what CI/CD must tell first. " +
			"[`" + rootName + " promote`](" + SiteBase + "reference/cli/promote/) checks all of it and then moves the branch. " +
			"Set it under `environments.NAME`, next to `branch`. It is not `images.NAME.promote`, which copies an image.",
		related: []link{
			{
				"Promote a branch to the next environment",
				"guides/build-and-release/promote-branches/",
			},
			{rootName + " promote", "reference/cli/promote/"},
		},
	},
	"agents": {
		intro: "Set what an AI agent, such as Claude Code or Codex, may change with the commands of Taito: the environments " +
			"that it may change, those where a person approves each change, and those that it never changes. " +
			"Without the section an agent may change `local`, and a person approves every change of another environment.",
		related: []link{
			{"Limit what an agent may change", "ai/agent-policy/"},
			{"What commands change", "ai/command-effects/"},
		},
	},
	"tools": {
		intro: "Pin the tool versions that the project needs, so that everyone finds out when theirs differ, and name the " +
			"tools image for developers who run the tools in a container. " +
			"[`" + rootName + " doctor`](" + SiteBase + "reference/cli/doctor/) lists the tools, and `" + rootName + " doctor --strict` fails when an installed version differs.",
		related: []link{
			{"Containers and tools", "concepts/containers-and-tools/"},
		},
	},
	"zone": {
		intro: "A zone is the shared infrastructure that projects deploy into, such as a cloud project with a Kubernetes " +
			"cluster and database servers. A `taito.yaml` with a `zone` section describes a zone, not a project. " +
			"[`" + rootName + " zone`](" + SiteBase + "reference/cli/zone/) runs the workflows of its `deployments.lifecycle`.",
		related: []link{
			{"Infrastructure zones", "concepts/zones/"},
			{rootName + " zone", "reference/cli/zone/"},
			{"Create a zone", "guides/zones/create/"},
			{"Maintain and upgrade a zone", "guides/zones/maintain/"},
		},
	},
}

// rulesOf returns the validation rules of a type or section that the
// schema tags do not express.
func rulesOf(key string) []string { return validationRules[key] }

var validationRules = map[string][]string{
	"section.variables": {
		"A value is a string, a number or a boolean, and is passed on as it is written: `5432`, `true`. " +
			"A list or a mapping for a Terraform module goes in `deployments.terraform.NAME.variables`.",
		"A string value reads another variable as `${var.NAME}`, and `${env.name}`, `${env.suffix}` and " +
			"`${project.name}` like every setting. `$${var.` is a literal `${var.`. A variable that refers to " +
			"itself, directly or through others, is an error.",
		"`${var.NAME}` of a variable that the environment does not define is an error. The base settings " +
			"are also checked on their own, so a variable that they read needs a value in the base `variables` " +
			"or in a defaults file, which environments then override.",
		"An environment sets a variable to `null` to remove it.",
		"`" + rootName + " config validate` warns about a variable whose name or value looks like a credential.",
	},
	"project.config": {
		"`version` is required and must be 1.",
		"Unknown fields are errors, also in environments.",
		"`deployments.helm`, Kubernetes secrets and Kubernetes database proxies require the `kubernetes` section.",
		"`" + rootName + " config validate` checks every environment; other commands check the base configuration and the selected environment.",
	},
	"project.Database": {
		"`passwordSecret` must name a secret of `secrets`, and cannot be combined with `passwordEnv`.",
		"`maintenanceDatabase` and `postgresTLS` are for `postgres`, `mysqlTLS` for `mysql`.",
		"`mysqlTLS` requires `ca` or `caSecret`.",
		"A Kubernetes proxy must name a target of `kubernetes.targets`.",
	},
	"project.DatabaseProxy": {
		"Set exactly one of `cloudSQL`, `kubernetes`, `local` and `ssh`.",
		"`ssh.server` is `[USER@]HOST`; a host with `:` must be an IPv6 address.",
	},
	"project.DatabaseTLS": {
		"Set `certificate` or `certificateSecret` together with `key` or `keySecret`.",
		"Set each file as a path or as a secret, not both: `ca` or `caSecret`, `certificate` or `certificateSecret`, `key` or `keySecret`.",
		"`caSecret`, `certificateSecret` and `keySecret` must name secrets of `secrets`.",
	},
	"project.PostgresTLS": {
		"Set `certificate` or `certificateSecret` together with `key` or `keySecret`.",
		"Set each file as a path or as a secret, not both: `ca` or `caSecret`, `certificate` or `certificateSecret`, `key` or `keySecret`.",
		"`caSecret`, `certificateSecret` and `keySecret` must name secrets of `secrets`.",
	},
	"project.Secret": {
		"Set at most one of `kubernetes`, `google`, `aws`, `file` and `plugin`; a secret that sets none is stored in `secretDefaults.store`, which it then needs. Write such a secret as `NAME: {}`: `null` removes a secret in an environment.",
		"The settings of the store that a secret does not set come from `secretDefaults`, and the result needs every required setting of the store, such as `google.project` and `google.name`.",
		"Store settings may use `" + project.SecretNameVariable + "`, the name of the entry, and `" + project.SecretGroupVariable + "` and `" + project.SecretPropertyVariable + "`, its parts before and after the first `.` (a name without a dot is both); `$${secret.` is a literal `${secret.`.",
		"Kubernetes secrets are read from the namespace of the `kubernetes` section, which they require.",
		"`length`, `domain` and `subject` need `type`. A secret that sets only `type` may be written as the type alone, such as `api-key: manual`. The type alone has no length, domain or subject: in an environment, `api-key: uuid` replaces all four of the base entry and keeps its store, while `api-key: { type: uuid }` changes the type and keeps the rest.",
	},
	"section.secretDefaults": {
		"`store` is one of `kubernetes`, `google`, `aws`, `file` and `plugin`, and the settings of that store must be set too.",
		"Settings may use `" + project.SecretNameVariable + "`, `" + project.SecretGroupVariable + "` and `" + project.SecretPropertyVariable + "`; each secret gets them replaced with its own name, after `${env.name}`, `${env.suffix}` and `${project.name}`.",
		"`config validate` resolves every secret of every environment, and each pattern with a sample name and a 30-character name, so a template that makes an invalid name is reported there.",
	},
	"project.Image": {
		"Set `bakeFile`, `promote` or both.",
		"`bakeFile` requires `bakeTarget`.",
		"`promote.from` and `promote.to` must differ.",
	},
	"project.Deployments": {
		"Each workflow of `lifecycle` must be defined in `workflows`.",
		"`helm` requires the `kubernetes` section.",
	},
	"project.DeploymentStep": {
		"Set exactly one of `terraform`, `helm`, `pulumi`, `compose` and `task`.",
		"`terraform`, `helm` and `pulumi` must name an entry of `deployments.terraform`, `deployments.helm` or `deployments.pulumi`; `task` a task of `tasks` or of a plugin that is enabled in the environment.",
		"Terraform steps take the actions `apply`, `plan`, `destroy` and `output`; Helm steps `upgrade`, `uninstall` and `status`; Pulumi steps `up`, `preview`, `destroy` and `output`; task steps take no action.",
		"A `destroy` or `uninstall` step makes the workflow ask for confirmation, unless `--yes` is given.",
	},
	"project.PulumiProgram": {
		"The options cannot set what Taito manages: `--stack`, `--cwd`, `--config-file`, `--policy-pack`, `--policy-pack-config`, `--yes`, `--skip-preview`, `--show-secrets`, `--remove`, `--secrets-provider` and `--non-interactive`.",
		"`policyPacks` cannot be an empty list: every preview and update checks a policy pack.",
		"A command fails for an environment without `backend`.",
		"Pulumi support is experimental: it is not verified against a real cloud project yet.",
	},
	"project.TerraformModule": {
		"The options cannot set `-chdir`, `-state`, `-state-out` or `-backend-config`, which Taito manages.",
	},
	"project.Task": {
		"`secretEnv` and `secretRefs` cannot name the same variable.",
		"`secretRefs` must name secrets of `secrets`.",
		"A project task cannot have the name of a plugin task.",
	},
	"project.PluginEntry": {
		"Local manifests are relative to the project root; remote sources must be pinned to a ref or checksum.",
		"`environments` must name environments of `environments`.",
		"`settings` must match the settings that the manifest declares, and give every required one.",
		"Two plugins cannot have the same name.",
	},
	"section.zone": {
		"A zone requires `deployments.lifecycle`, the workflows of the zone commands, and cannot configure `cloudRun`.",
	},
	"section.environments": {
		"Environment names: " + projectPatternTexts["name"] + "; a pattern is a prefix that ends in `-`, `.` or `_`, and a trailing `*`.",
		"Two patterns may not match the same names, such as `pr-*` and `pr-x-*`.",
		"`extends` names a defined environment, not a pattern, and may not form a cycle.",
		"A pattern matches a name whose part after the prefix, `${env.suffix}`, starts with a letter or digit: `pr-*` matches `pr-123`, not `pr--x` or `pr-..`.",
		"`${env.suffix}` is only set in the settings of a pattern.",
		"An environment can give settings only to the plugins of `plugins`.",
	},
	"extension.Manifest": {"Version 1 manifests declare only `tasks`."},
	"extension.Step":     {"Set `after` or `before`, not both."},
	"extension.Hook": {
		"Set `run` or `service`, not both.",
		"A service runs for the whole command: it has no `phase`, `plan` or `secretEnv`.",
		"`ready` requires `service`.",
	},
	"extension.Setting": {
		"A required setting has no default.",
		"`default` has the type of the setting.",
	},
	"extension.Providers": {"Each secret store needs a provider command line."},
}
