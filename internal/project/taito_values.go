package project

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// TaitoValue describes one of the values that Taito provides to project
// files for the resolved environment, next to the variables section. The
// documentation and the reference are generated from TaitoValues.
type TaitoValue struct {
	// Name is the name of the value, with <DATABASE> for the name of a
	// database in the per-database values.
	Name string
	// From is the setting of taito.yaml or the option that the value comes
	// from.
	From string
	// Description tells what the value is and when it is set.
	Description string
}

// The names of the values that Taito provides.
const (
	TaitoProject        = "TAITO_PROJECT"
	TaitoEnv            = "TAITO_ENV"
	TaitoImageTag       = "TAITO_IMAGE_TAG"
	TaitoComposeProject = "TAITO_COMPOSE_PROJECT"
	TaitoNamespace      = "TAITO_NAMESPACE"
	TaitoInstance       = "TAITO_INSTANCE"
	taitoPortPrefix     = "TAITO_PORT_"
	taitoDatabasePrefix = "TAITO_DATABASE_"
	taitoLinkPrefix     = "TAITO_LINK_"
)

// DestroyImageTag is the TAITO_IMAGE_TAG of a Terraform destroy without
// --image-tag. A destroy deploys no image, but the files of its module may
// read the tag. Nothing that creates or updates gets it.
const DestroyImageTag = "none"

// TaitoValues is the fixed set of values that Taito provides, in the
// order that the documentation lists them. Everything else that a project
// file reads is a variable of the variables section.
var TaitoValues = []TaitoValue{
	{
		TaitoProject, "`name`",
		"The name of the project. Set when `taito.yaml` has a `name`.",
	},
	{
		TaitoEnv, "`--env`",
		"The name of the environment that the command runs for, such as `dev` or `pr-123`; " +
			"`local` without `--env`.",
	},
	{
		TaitoImageTag,
		"`--image-tag`",
		"The image tag given to `deploy` or an `environment` command. Set only with `--image-tag`; " +
			"without it, a Terraform destroy gets `" + DestroyImageTag + "`.",
	},
	{
		"TAITO_IMAGE_<IMAGE>",
		"`images.IMAGE.repository`",
		"The reference of an image with the tag of `--image-tag`, such as " +
			"`registry.example.com/shop/server:1.4.2` in `TAITO_IMAGE_SERVER`, for each image that has " +
			"a `repository`. `<IMAGE>` is formed as `<DATABASE>` is. Set only with `--image-tag`.",
	},
	{
		TaitoComposeProject,
		"`compose.projectName`",
		"The name of the Docker Compose project. Set when the environment sets `compose.projectName`.",
	},
	{
		TaitoInstance,
		"the git worktree",
		"The number of the linked git worktree that the local stack runs in, from 1. Not set in the " +
			"main checkout and in other environments, so read it as `${TAITO_INSTANCE:-0}`.",
	},
	{
		taitoPortPrefix + "<SERVICE>",
		"the git worktree",
		"The port of this computer that the first published port of a Compose service has in a " +
			"linked git worktree, for each service that publishes one. `<SERVICE>` is formed as `<DB>` " +
			"is. Not set in the main checkout: read it with the port of the main checkout as the " +
			"default, such as `${TAITO_PORT_WEB:-3000}`.",
	},
	{
		taitoLinkPrefix + "<LINK>",
		"`links.LINK.url`",
		"The URL of a link in the environment, such as `http://localhost:3100` in `TAITO_LINK_WEB` " +
			"in a linked git worktree, for each link that the environment has. `<LINK>` is formed as " +
			"`<DATABASE>` is. Not set in `local` for a link with `envSuffix: required`, and not for " +
			"links whose names give the same value, such as `web-app` and `web_app`.",
	},
	{
		TaitoNamespace,
		"`kubernetes.namespace`",
		"The Kubernetes namespace of the environment. Set when the environment has a `kubernetes` section.",
	},
	{
		taitoDatabasePrefix + "<DATABASE>_HOST",
		"`databases.DATABASE.host`",
		"The host of a database, as `taito.yaml` gives it: with a `local` proxy the address inside the " +
			"network of the database, such as a Compose service name.",
	},
	{
		taitoDatabasePrefix + "<DATABASE>_PORT", "`databases.DATABASE.port`",
		"The port of `host`, or the default port of the dialect.",
	},
	{
		taitoDatabasePrefix + "<DATABASE>_NAME", "`databases.DATABASE.name`",
		"The name of the database on the server.",
	},
	{
		taitoDatabasePrefix + "<DATABASE>_USER", "`databases.DATABASE.user`",
		"The user of database connections: `user`, or else `roles.default.user`, " +
			"`roles.manager.user` or the name of the database.",
	},
}

// TaitoDatabaseSegment is the part of the per-database values that names
// the database: its name under databases in upper case, with every
// character other than a letter or a digit as `_`, such as REPORT_DB for
// report-db.
func TaitoDatabaseSegment(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		case r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		}

		return '_'
	}, name)
}

// TaitoValues returns the values that Taito provides for the
// configuration, by name, without TAITO_IMAGE_TAG, which a command adds
// when it has an image tag.
func (config Effective) TaitoValues() map[string]string {
	values := map[string]string{TaitoEnv: config.Environment}

	if config.Name != "" {
		values[TaitoProject] = config.Name
	}

	if config.Compose != nil && config.Compose.ProjectName != "" {
		values[TaitoComposeProject] = config.Compose.ProjectName
	}

	if config.Kubernetes != nil && config.Kubernetes.Namespace != "" {
		values[TaitoNamespace] = config.Kubernetes.Namespace
	}

	if config.Worktree != nil {
		values[TaitoInstance] = strconv.Itoa(config.Worktree.Instance)

		for service, port := range config.Worktree.Ports {
			values[taitoPortPrefix+TaitoDatabaseSegment(service)] = strconv.Itoa(port)
		}
	}

	for value, name := range linkValues(config.Links) {
		link := config.Links[name]

		// Local has no URL for such a link: see the open command.
		if link.EnvSuffix == "required" && config.Environment == LocalEnvironment {
			continue
		}

		values[value] = link.URL
	}

	for name, db := range config.Databases {
		prefix := taitoDatabasePrefix + TaitoDatabaseSegment(name)
		values[prefix+"_HOST"] = db.Host
		values[prefix+"_PORT"] = strconv.Itoa(db.TCPPort())
		values[prefix+"_NAME"] = db.Name
		values[prefix+"_USER"] = db.ConnectionUser()
	}

	return values
}

// ProjectValues returns the variables of the environment and the values
// that Taito provides, by name: what project files read. imageTag adds
// TAITO_IMAGE_TAG when it is not empty, and the reference of each image
// with a repository, such as TAITO_IMAGE_SERVER.
func (config Effective) ProjectValues(imageTag string) map[string]string {
	values := maps.Clone(config.Variables)

	if values == nil {
		values = map[string]string{}
	}

	maps.Copy(values, config.TaitoValues())

	if imageTag != "" {
		values[TaitoImageTag] = imageTag

		for name, image := range config.Images {
			if reference := image.Reference(imageTag); reference != "" {
				values[TaitoImageVariable(name)] = reference
			}
		}
	}

	return values
}

// validateTaitoValues refuses databases whose names give the same
// TAITO_DATABASE_ values, such as report-db and report_db, and links whose
// names give the same TAITO_LINK_ value.
func (data config) validateTaitoValues() error {
	segments := map[string]string{}

	var problems []error

	for _, name := range slices.Sorted(maps.Keys(data.Databases)) {
		segment := TaitoDatabaseSegment(name)

		if other, taken := segments[segment]; taken {
			problems = append(
				problems,
				entry(
					fmt.Errorf(
						"databases %q and %q both get the values %s%s_*; rename one of them",
						other,
						name,
						taitoDatabasePrefix,
						segment,
					),
					"databases",
					name,
				),
			)

			continue
		}

		segments[segment] = name
	}

	return errors.Join(problems...)
}

// linkValues returns the TAITO_LINK_ value of each link, by the name of
// the value. Links whose names give the same value, such as web-app and
// web_app, get none, as nothing tells which of them a reader means.
func linkValues(links map[string]Link) map[string]string {
	values, shared := map[string]string{}, map[string]bool{}

	for name := range links {
		value := taitoLinkPrefix + TaitoDatabaseSegment(name)

		if _, taken := values[value]; taken {
			shared[value] = true
		}

		values[value] = name
	}

	for value := range shared {
		delete(values, value)
	}

	return values
}

// LinkWarnings names the links that get no TAITO_LINK_ value, as the
// name of another link gives the same one.
func (file File) LinkWarnings() []string {
	base, _ := file.ResolveBase("")
	groups := map[string][]string{}

	for _, name := range slices.Sorted(maps.Keys(base.Links)) {
		value := taitoLinkPrefix + TaitoDatabaseSegment(name)
		groups[value] = append(groups[value], name)
	}

	var warnings []string

	for _, value := range slices.Sorted(maps.Keys(groups)) {
		if names := groups[value]; len(names) > 1 {
			warnings = append(warnings, fmt.Sprintf(
				"the links %s would all get the value %s, so none of them gets it: rename them to use it",
				strings.Join(names, ", "),
				value,
			))
		}
	}

	return warnings
}
