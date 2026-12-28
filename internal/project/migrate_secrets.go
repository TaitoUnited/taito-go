package project

import (
	"cmp"
	"fmt"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
)

// legacySecret is an entry of taito_secrets: its name, such as
// orders-dev-session.secret, its method and its namespace.
type legacySecret struct {
	name, method, namespace string
}

// legacySecrets parses the taito_secrets of an environment, with
// taito_local_secrets in local and taito_remote_secrets elsewhere, which
// the runtime of the Bash version adds: an entry is
// NAME:METHOD or METHOD:NAME, the shorter part being the method, and the
// name may end in /NAMESPACE.
func legacySecrets(environment string, settings map[string]string) []legacySecret {
	extra := "taito_remote_secrets"

	if environment == LocalEnvironment {
		extra = "taito_local_secrets"
	}

	var secrets []legacySecret

	for _, entry := range strings.Fields(settings["taito_secrets"] + " " + settings[extra]) {
		name, method := entry, entry

		if index := strings.LastIndex(entry, ":"); index >= 0 {
			name, method = entry[:index], entry[index+1:]

			if len(method) > len(name) {
				name, method = method, name
			}
		}

		namespace := settings["taito_namespace"]

		if index := strings.LastIndex(name, "/"); index >= 0 {
			name, namespace = name[:index], name[index+1:]
		}

		secrets = append(secrets, legacySecret{name: name, method: method, namespace: namespace})
	}

	return secrets
}

// split splits the name of a secret like the stores of the Bash version: underscores
// read as dashes, and the first dot separates the group from the property;
// a name without a dot is both.
func (secret legacySecret) split() (group, property string, ok bool) {
	group, property, split := strings.Cut(strings.ReplaceAll(secret.name, "_", "-"), ".")

	if !split {
		property = group
	}

	return group, property, group != "" && property != ""
}

// alias is the name of the secret in taito.yaml: its name in the Bash version without
// the PROJECT-ENV- prefix that the names of most secrets have, so that an
// environment names its own secret alike, such as session.secret for
// orders-dev-session.secret and orders-local-session.secret.
func (secret legacySecret) alias(project, environment string) string {
	group, property, _ := secret.split()

	if trimmed := strings.TrimPrefix(
		group,
		project+"-"+environment+"-",
	); project != "" &&
		trimmed != "" {
		group = trimmed
	}

	if !strings.Contains(secret.name, ".") {
		return group
	}

	return group + "." + property
}

// secretMapping is the secrets section of an environment, by alias, and
// the aliases of the Bash names, which the database roles look up.
type secretMapping struct {
	sections map[string]any
	aliases  map[string]string
}

// secrets converts taito_secrets to the secrets section, where the store
// that the Bash version uses for the environment is unambiguous: the files of the
// docker-compose plugin in local; Google Secret Manager with the
// gcp-secrets plugin, and AWS Secrets Manager or the SSM Parameter Store
// with the aws-secrets or aws-secrets-ssm plugin, when it is not a backup
// and no kubectl plugin keeps the secrets too; and the Kubernetes secrets
// of the kubectl plugin, when no other plugin keeps them. Each secret gets the
// generate setting of its method, where Taito has one. taito_secrets
// stays in legacy.variables, as the Bash commands read it.
func (m *migrator) secrets(
	environment string,
	settings map[string]string,
	plugins []any,
) secretMapping {
	mapping := secretMapping{sections: map[string]any{}, aliases: map[string]string{}}
	secrets := legacySecrets(environment, settings)

	if len(secrets) == 0 {
		return mapping
	}

	project := settings["taito_project"]
	location := settings["taito_provider_secrets_location"]
	remote := !pluginEnabled(plugins, "kubectl", environment) && ValidName(location) &&
		settings["taito_provider_secrets_mode"] != "backup"
	google := remote && pluginEnabled(plugins, "gcp-secrets", environment)
	ssm := pluginEnabled(plugins, "aws-secrets-ssm", environment)
	aws := remote && !google && (ssm || pluginEnabled(plugins, "aws-secrets", environment)) &&
		ValidName(settings["taito_provider_region"])
	files := environment == LocalEnvironment &&
		pluginEnabled(plugins, "docker-compose", environment)
	// The kubectl plugin kept the secrets in Kubernetes, unless a secrets
	// plugin kept them too, and then the migration cannot tell which store
	// holds the value. A taito.yaml with a legacy section has no kubernetes
	// section, which a kubernetes store needs.
	kubectl := m.cleanMode && environment != LocalEnvironment &&
		pluginEnabled(plugins, "kubectl", environment) &&
		!otherSecretStore(environment, settings, plugins)

	var unmapped, encoded, methods, kubernetes []string

	for _, secret := range secrets {
		group, property, ok := secret.split()
		// An environment that the Bash version runs as another, such as pr-123 as dev,
		// names its secrets after that one.
		alias := secret.alias(project, cmp.Or(settings["taito_env"], environment))
		id := secret.namespace + "_" + group + "_" + property
		awsName := "/" + location + "/" + secret.namespace + "/" + group + "." + property

		var entry section

		switch {
		case !ok || !ValidName(alias) || !ValidName(group) || !ValidName(property):
			unmapped = append(unmapped, secret.name)
		case mapping.aliases[secret.name] != "" || mapping.sections[alias] != nil:
			// A secret listed twice keeps its first entry.
		case files:
			entry = section{
				"file": map[string]any{
					"path": path.Join("secrets", environment, group+"."+property),
				},
			}
		case kubectl:
			if entry = secret.kubernetesSecret(settings["taito_namespace"]); entry == nil {
				unmapped = append(unmapped, secret.name)
			} else {
				kubernetes = append(kubernetes, secret.name)
			}
		case google && ValidName(secret.namespace) && ValidName(id):
			entry = section{"google": map[string]any{"project": location, "name": id}}
		case aws && !literalMethod(secret.method):
			// The aws-secrets plugins store these values in base64, which
			// the aws store of taito.yaml does not decode.
			encoded = append(encoded, secret.name)
		case aws && ValidName(secret.namespace) && awsSecretName.MatchString(awsName):
			store := map[string]any{"region": settings["taito_provider_region"], "name": awsName}

			if profile := cmp.Or(
				settings["taito_provider_user_profile"],
				settings["taito_organization"],
			); profile != "" {
				store["profile"] = profile
			}

			if ssm {
				store["parameterStore"] = true
			}

			entry = section{"aws": store}
		default:
			unmapped = append(unmapped, secret.name)
		}

		if entry == nil {
			continue
		}

		// A provided or read/NAMESPACE secret is only read: something else
		// stores its value, so it has no generate setting. Nor has a
		// copy/NAMESPACE secret that the kubernetes store reads from
		// NAMESPACE.
		_, kube := entry["kubernetes"]

		if generate := legacyGenerate(secret.method); generate != nil {
			entry["generate"] = generate
		} else if secret.method != "provided" && !strings.HasPrefix(secret.method, "read/") &&
			(!kube || !strings.HasPrefix(secret.method, "copy/")) {
			methods = append(methods, secret.method)
		}

		mapping.sections[alias] = entry
		mapping.aliases[secret.name] = alias
	}

	if len(kubernetes) > 0 {
		m.noteWith(
			noteDetail{summary: "Kubernetes secrets: " + joinAnd(kubernetes), guide: guideSecrets},
			NoteMapped,
			"secrets",
			"from taito_secrets: "+joinAnd(
				kubernetes,
			)+", as the kubectl plugin of the Bash version "+
				"kept them: the Kubernetes secret is the name before the first dot and the key the "+
				"rest, in the namespace of the environment or in the one that a copy/NAMESPACE or "+
				"read/NAMESPACE method names; "+cliname.Command+" reads them there and copies nothing",
			environment,
		)
	}

	switch {
	case len(mapping.sections) == len(kubernetes):
	case files:
		m.noteWith(noteDetail{summary: "files under secrets/" + environment, guide: guideSecrets},
			NoteMapped, "secrets", "from taito_secrets: files under secrets/"+environment+
				", where the docker-compose plugin of the Bash version keeps them, so that both versions read the same files", environment)
	case google:
		m.noteWith(
			noteDetail{summary: "Google Secret Manager", guide: guideSecrets},
			NoteMapped,
			"secrets",
			"from taito_secrets and taito_provider_secrets_location: Google Secret Manager, "+
				"as the gcp-secrets plugin names the secrets",
			environment,
		)
	case ssm:
		m.noteWith(
			noteDetail{summary: "SSM Parameter Store", guide: guideSecrets},
			NoteMapped,
			"secrets",
			"from taito_secrets, taito_provider_secrets_location and taito_provider_region: "+
				"the SSM Parameter Store, as the aws-secrets-ssm plugin names the parameters (/LOCATION/NAMESPACE/NAME), "+
				"with the profile of taito_provider_user_profile or taito_organization",
			environment,
		)
	default:
		m.noteWith(
			noteDetail{summary: "AWS Secrets Manager", guide: guideSecrets},
			NoteMapped,
			"secrets",
			"from taito_secrets, taito_provider_secrets_location and taito_provider_region: "+
				"AWS Secrets Manager, as the aws-secrets plugin names the secrets (/LOCATION/NAMESPACE/NAME), "+
				"with the profile of taito_provider_user_profile or taito_organization",
			environment,
		)
	}

	if len(mapping.sections) > 0 {
		m.noteWith(
			noteDetail{summary: "from the methods of taito_secrets", guide: guideSecrets},
			NoteMapped,
			"secrets.NAME.generate",
			"from the methods of taito_secrets: random as a string of 48 characters, "+
				"random-N, random-words-N, random-uuid, manual or manual-N as a value that you type, and file, "+
				"htpasswd, htpasswd-plain and csrkey as they are; "+cliname.Command+" secret generate "+
				"makes a random value in local too, where the Bash version used taito_default_password",
			environment,
		)
	}

	if methods = slices.Compact(slices.Sorted(slices.Values(methods))); len(methods) > 0 {
		m.noteWith(
			noteDetail{
				summary: cliname.Command + " secret generate has no method " + joinAnd(methods) +
					": write these secrets with " + cliname.Command + " secret write.",
				guide: guideSecrets,
			},
			NoteReview,
			"secrets.NAME.generate",
			fmt.Sprintf(
				"taito_secrets uses the methods %s, which "+cliname.Command+" secret generate "+
					"does not have: the secrets have no generate setting. Render the file of a template-NAME secret "+
					"yourself and store it with "+cliname.Command+" secret write --file; for a copy/NAMESPACE secret, store the "+
					"value with "+cliname.Command+" secret write, or point the store settings of the secret at the secret "+
					"that it copies, so that both names read one value",
				strings.Join(methods, ", "),
			),
			environment,
		)
	}

	if len(encoded) > 0 {
		m.unmappedSecrets = true
		m.noteWith(
			noteDetail{
				summary: "The Bash version stores " + joinAnd(
					encoded,
				) + " in base64. Add them under secrets by hand " +
					"once their values are stored as they are.",
				guide: guideSecrets,
			},
			NoteReview,
			"secrets",
			fmt.Sprintf(
				"taito_secrets lists %s, whose values the aws-secrets plugins store in base64, "+
					"which the aws store of taito.yaml reads as they are; add them under secrets by hand once their values are stored as they are",
				strings.Join(encoded, ", "),
			),
			environment,
		)
	}

	if len(unmapped) > 0 {
		m.unmappedSecrets = true
		m.noteWith(
			noteDetail{
				summary: "The migration cannot tell the store of " + joinAnd(unmapped) +
					": add them under secrets by hand.",
				guide: guideSecrets,
			},
			NoteReview,
			"secrets",
			fmt.Sprintf("taito_secrets lists %s, whose store the migration cannot tell (only the "+
				"files of the docker-compose plugin in local, the gcp-secrets, aws-secrets and "+
				"aws-secrets-ssm plugins without kubectl, and kubectl without those, are mapped); add "+
				"them under secrets by hand", strings.Join(unmapped, ", ")),
			environment,
		)
	}

	return mapping
}

// literalMethod tells whether the secret plugins of the Bash version store the values
// of method as they are, rather than in base64.
func literalMethod(method string) bool {
	return method == "" || method == "provided" || strings.HasPrefix(method, "random") ||
		strings.HasPrefix(method, "manual")
}

// legacyGenerate returns the generate setting of a secret method of the
// Bash version, or nil for a method that Taito does not have: random, a
// string of 48 characters as in the Bash version; random-N; random-words
// and random-words-N; random-uuid; manual or manual-N, a value that you
// type, at least 8 or N characters long; and file, htpasswd,
// htpasswd-plain and csrkey as they are. A template-NAME, copy/NAMESPACE
// or read/NAMESPACE method has none: see unportedMethod.
func legacyGenerate(method string) map[string]any {
	switch method {
	case "file", "htpasswd", "htpasswd-plain", "csrkey":
		return map[string]any{"type": method}
	}

	kind, rest, _ := strings.Cut(method, "-")
	length := 0

	switch {
	case kind == "random" && rest == "uuid":
		return map[string]any{"type": "uuid"}
	case kind == "random" && (rest == "words" || strings.HasPrefix(rest, "words-")):
		kind, rest = "words", strings.TrimPrefix(strings.TrimPrefix(rest, "words"), "-")
	case kind == "random":
		kind, length = "string", 48
	case kind != "manual":
		return nil
	}

	if rest != "" {
		number, err := strconv.Atoi(rest)

		if err != nil || number < 1 ||
			number > map[string]int{"string": 4096, "words": 256, "manual": 4096}[kind] {
			return nil
		}

		length = number
	}

	generate := map[string]any{"type": kind}

	if length != 0 {
		generate["length"] = length
	}

	return generate
}

// passwordSecrets sets the password settings of each database, when the Bash version
// reads the password of a role from a secret that the environment maps:
// db_ALIAS_ROLE_secret, by default NAME-db-app.password and
// NAME-db-mgr.password. The secret of the connection user becomes the
// passwordSecret of the database, and that of another role with a user,
// such as the manager when the commands connect as the application, its
// connectPasswordSecret, for `taito-go database connect --user` and the
// lifecycle commands, which run as the manager. A connect password only
// connects: passwordSecret on a role would make Taito create the user and
// set its password, while the users of a migrated project exist already.
// They get the privileges of their roles in a database that Taito creates
// either way, as with the Bash version.
func (m *migrator) passwordSecrets(
	environment string,
	databases map[string]Database,
	settings map[string]string,
	mapping secretMapping,
) {
	for _, alias := range slices.Sorted(maps.Keys(databases)) {
		db := databases[alias]
		name := strings.ReplaceAll(db.Name, "_", "-")
		user := db.ConnectionUser()
		connected := db.PasswordEnv != ""

		for _, role := range []struct {
			name    string
			setting string
			role    *DatabaseRole
			secret  string
		}{
			{
				"app", "app_secret", &db.Roles.App,
				cmp.Or(settings["db_"+alias+"_app_secret"], name+"-db-app.password"),
			},
			{
				"manager", "mgr_secret", &db.Roles.Manager,
				cmp.Or(settings["db_"+alias+"_mgr_secret"], name+"-db-mgr.password"),
			},
			{"viewer", "viewer_secret", &db.Roles.Viewer, settings["db_"+alias+"_viewer_secret"]},
			{
				"default", "default_secret", &db.Roles.Default,
				settings["db_"+alias+"_default_secret"],
			},
		} {
			secret := mapping.aliases[role.secret]

			if secret != "" && m.consumed != nil {
				m.consumed["db_"+alias+"_"+role.setting] = true
			}

			switch {
			case role.role.User == "" || secret == "":
			case role.role.User == user && !connected:
				connected = true
				db.PasswordSecret = secret

				m.noteWith(
					noteDetail{summary: "secret " + secret},
					NoteMapped,
					"databases."+alias+".passwordSecret",
					fmt.Sprintf("secret %s, which holds the password of %s, "+
						"the user that the Go database commands connect as", secret, user),
					environment,
				)
			case role.role.User != user && !role.role.HasPassword():
				role.role.ConnectPasswordSecret = secret

				m.noteWith(
					noteDetail{summary: "secret " + secret},
					NoteMapped,
					"databases."+alias+".roles."+role.name+".connectPasswordSecret",
					fmt.Sprintf("secret %s, "+
						"which holds the password of %s; Taito connects as the user with it, and grants the user the "+
						"privileges of its role when it creates the database, but does not create the user", secret, role.role.User),
					environment,
				)
			}
		}

		databases[alias] = db

		if environment != LocalEnvironment && m.cleanMode && user != "" && !connected &&
			db.PasswordSecret == "" {
			m.missingPassword(alias, environment, user,
				cmp.Or(settings["db_"+alias+"_mgr_secret"], name+"-db-mgr.password"))
		}

		// The users exist where the Bash version created them, and nowhere
		// else: a new environment needs them, and Taito creates only
		// managed users.
		if db.Create != nil && *db.Create && environment != LocalEnvironment {
			m.checklist.add(ChecklistItem{
				ID:    "database-users:" + alias,
				Kind:  ItemDecide,
				Title: "Decide who creates the users of the database " + alias + " in a new environment",
				Why: "the migration writes the users as users that exist, with passwordSecret of the " +
					"database and connectPasswordSecret of a role. Taito grants such users their privileges " +
					"on a database that it creates, and does not create them. " +
					"In an environment that does not exist yet, '" + cliname.Command +
					" environment apply' then creates the database as a user that is not there, and " +
					"fails; the Bash version created the users as the master user, whose password it " +
					"asked for",
				Do: "To let Taito create them, as '" + cliname.Command + " database users' does: give " +
					"roles.manager and roles.app a passwordSecret in place of passwordSecret of the " +
					"database and connectPasswordSecret, and keep the password of masterUser in a " +
					"secret that masterPasswordSecret names. If something else creates the users, " +
					"such as Terraform, mark this as done.",
				Guide: guideDatabases,
			})
		}
	}
}

// missingPassword puts on the checklist a remote database whose commands
// connect as user without a password setting, because the secret that held
// the password in the Bash version is not in taito.yaml: the commands and
// the check would fail on the missing password. One item lists the
// environments of a database.
func (m *migrator) missingPassword(alias, environment, user, secret string) {
	if m.missingPasswords == nil {
		m.missingPasswords = map[string][]string{}
	}

	name := m.shownName(environment)

	if slices.Contains(m.missingPasswords[alias], name) {
		return
	}

	m.missingPasswords[alias] = append(m.missingPasswords[alias], name)
	environments := slices.Sorted(slices.Values(m.missingPasswords[alias]))
	id := "database-password:" + alias

	if m.checklist.items != nil {
		delete(m.checklist.items, id)
	}

	m.checklist.add(ChecklistItem{
		ID:    id,
		Kind:  ItemDecide,
		Title: "Give the database " + alias + " the secret with the password of its user",
		Why: "the database commands of " + joinAnd(environments) + " connect as " + user +
			", whose password the Bash version read from the secret " + secret + "; the " +
			"migration cannot tell where that secret is now, so taito.yaml has no password for " +
			"the user, and the commands and the check fail",
		Do: "Add the secret under secrets, with the store that holds it, and name it in " +
			"databases." + alias + ".passwordSecret, such as passwordSecret: db-mgr.password; for " +
			"another role whose password the commands need, write roles.ROLE." +
			"connectPasswordSecret. Then mark this as done.",
		Guide: guideDatabases,
	})
}
