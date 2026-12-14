package bridge

import (
	"cmp"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/TaitoUnited/taito-go/internal/secret"
)

// chainSecret is a configured secret as the secret variables of the chain
// describe it, like taito::expose_secret_by_index.
type chainSecret struct {
	index        int
	name         string
	namespace    string
	value        string
	method       string
	origMethod   string
	defaultValue string
	changed      bool
}

// parseSecretSpecs reads taito_secrets: METHOD:NAME[/NAMESPACE] entries,
// or NAME:METHOD where the method is the shorter part. Secrets without a
// namespace are in namespace.
func parseSecretSpecs(specs, namespace string) ([]chainSecret, error) {
	var secrets []chainSecret

	for index, spec := range strings.Fields(specs) {
		if before, after, found := cutLast(spec, ":"); found && len(after) < len(before) {
			spec = after + ":" + before
		}

		method, suffix, found := cutLast(spec, ":")

		if !found {
			// Like Bash, a spec without a method names an unknown method
			// rather than a literal value.
			method, suffix = spec, spec
		}

		s := chainSecret{index: index, name: suffix, method: method, namespace: namespace}

		if name, other, found := cutLast(suffix, "/"); found {
			s.name, s.namespace = name, other
		} else if namespace == "" {
			return nil, errors.New("taito_namespace: parameter null or not set")
		}

		secrets = append(secrets, s)
	}

	return secrets, nil
}

// chainSecrets returns the configured secrets from the secret variables.
func chainSecrets(getenv func(string) string) []chainSecret {
	var secrets []chainSecret

	for index, name := range strings.Fields(getenv("taito_secret_names")) {
		suffix := strconv.Itoa(index)
		method := getenv("secret_method_" + suffix)
		secrets = append(secrets, chainSecret{
			index:        index,
			name:         cmp.Or(getenv("secret_name_"+suffix), name),
			namespace:    getenv("secret_namespace_" + suffix),
			value:        getenv("secret_value_" + suffix),
			method:       method,
			origMethod:   cmp.Or(getenv("secret_orig_method_"+suffix), method),
			defaultValue: getenv("default_secret_value_" + suffix),
			changed:      getenv("secret_changed_"+suffix) != "",
		})
	}

	return secrets
}

// secretValues returns the secrets that have a value and whose name
// contains filter.
func secretValues(getenv func(string) string, filter string) []chainSecret {
	return slices.DeleteFunc(chainSecrets(getenv), func(s chainSecret) bool {
		return s.value == "" || !strings.Contains(s.name, filter)
	})
}

// variable returns the name of a secret variable, such as secret_value_0,
// and its alias by secret name, such as secret_value_my_db_password.
func (s chainSecret) variable(kind string) (string, string) {
	alias := strings.NewReplacer("-", "_", ".", "_").Replace(s.name)
	return fmt.Sprintf("secret_%s_%d", kind, s.index), "secret_" + kind + "_" + alias
}

// sourceNamespace is the namespace that copy/NAMESPACE and read/NAMESPACE
// methods read from.
func (s chainSecret) sourceNamespace() string {
	if _, namespace, found := cutLast(s.origMethod, "/"); found {
		return namespace
	}

	return s.namespace
}

func (s chainSecret) copied() bool { return strings.HasPrefix(s.origMethod, "copy/") }

func (s chainSecret) referenced() bool {
	return strings.HasPrefix(s.origMethod, "read/") || s.origMethod == "provided"
}

// data returns the plain value or the contents of a secret file.
func (s chainSecret) data() ([]byte, error) {
	if path, ok := strings.CutPrefix(s.value, "secret_file:"); ok {
		return os.ReadFile(path)
	}

	if !secret.IsLiteral(s.method) {
		if data, err := base64.StdEncoding.DecodeString(s.value); err == nil {
			return data, nil
		}
	}

	return []byte(s.value), nil
}

// defaultSecretMethod guesses the method of a value that was saved without
// one.
func defaultSecretMethod(name string) string {
	for _, suffix := range []string{".key", ".cert", ".ca"} {
		if strings.HasSuffix(name, suffix) {
			return "file"
		}
	}

	return "manual"
}

// validateSecrets rejects values shorter than eight characters, except for
// copied and referenced values.
func (step nativeStep) validateSecrets(secrets []chainSecret) error {
	for _, s := range secrets {
		if s.value != "" && utf8.RuneCountInString(s.value) < 8 && !s.copied() && !s.referenced() {
			step.println("ERROR: secret " + s.namespace + "/" + s.name + " too short or not set")
			return ExitStatus(1)
		}
	}

	return nil
}

// saveSecrets saves the changed secrets. Copied
// secrets are read from their source namespace, except for backups.
func (step nativeStep) saveSecrets(store secretStore, backup bool) error {
	secrets := chainSecrets(step.getenv)

	if err := step.validateSecrets(secrets); err != nil {
		return err
	}

	log, done := step.verboseOutput()

	defer done()

	for _, s := range secrets {
		copied := s.copied() && !backup

		if !s.changed || s.value == "" && !copied {
			continue
		}

		if strings.Contains(s.name, "_") {
			step.note("WARNING: Secret name '"+s.name+"' contains an underscore (_).",
				"It's best to avoid underscores in secret names.")
		}

		if s.referenced() {
			continue
		}

		var data []byte
		var err error

		if copied {
			_, _ = fmt.Fprintf(log, "Read secret %s for copy\n", s.name)
			data, err = step.readSecretData(store, s)
		} else {
			data, err = s.data()
		}

		if err != nil {
			return fmt.Errorf("read secret %s: %w", s.name, err)
		}

		_, _ = fmt.Fprintf(log, "Save secret %s\n", s.name)

		if len(data) == 0 {
			step.eprintln("WARNING! " + s.name + " value is empty")
		}

		if err := store.write(s.namespace, s.name, s.method, data); err != nil {
			return fmt.Errorf("save secret %s: %w", s.name, err)
		}
	}

	return nil
}

// readSecretData reads the value of a secret from its source namespace as
// plain bytes.
func (step nativeStep) readSecretData(store secretStore, s chainSecret) ([]byte, error) {
	method, err := store.read(s.sourceNamespace(), s.name+".METHOD", "manual")

	if err != nil {
		return nil, err
	}

	method = cmp.Or(method, defaultSecretMethod(s.name))
	value, err := store.read(s.sourceNamespace(), s.name, method)

	if err != nil || secret.IsLiteral(method) {
		return []byte(value), err
	}

	return base64.StdEncoding.DecodeString(value)
}

// exportSecrets reads the secrets whose name contains filter and sets their
// value and method variables, like taito::export_secrets. With saveToDisk it
// also saves each value to taito_tmp_secrets_dir.
func (step nativeStep) exportSecrets(
	store secretStore,
	saveToDisk bool,
	filter string,
	set func(name, value string),
) error {
	if err := step.require("taito_project_path", "taito_env"); err != nil {
		return err
	}

	directory := step.getenv("taito_tmp_secrets_dir")

	if saveToDisk {
		if err := step.require("taito_tmp_secrets_dir"); err != nil {
			return err
		}

		if err := os.MkdirAll(directory, 0o700); err != nil {
			return err
		}
	}

	log, done := step.verboseOutput()

	defer done()

	for _, s := range chainSecrets(step.getenv) {
		if !strings.Contains(s.name, filter) {
			continue
		}

		_, _ = fmt.Fprintf(log, "Exporting secret %s\n", s.name)
		method := s.origMethod

		if strings.HasPrefix(method, "copy/") || strings.HasPrefix(method, "read/") {
			stored, err := store.read(s.sourceNamespace(), s.name+".METHOD", "manual")

			if err != nil {
				return err
			}

			method = stored
		}

		if method == "" {
			method = defaultSecretMethod(s.name)
			step.eprintln(
				"WARNING: Secret method not set for "+s.name+". Using '"+method+"' as method.",
				"",
			)
		}

		_, _ = fmt.Fprintf(
			log,
			"Secret details: %s %s %s %s\n",
			step.getenv("taito_zone"),
			s.sourceNamespace(),
			s.name,
			method,
		)
		value, err := store.read(s.sourceNamespace(), s.name, method)

		if err != nil {
			return err
		}

		if value == "" {
			_, _ = fmt.Fprintln(log, "Secret value not found")
			continue
		}

		_, _ = fmt.Fprintln(log, "Secret value found")

		if saveToDisk {
			if value, err = step.saveSecretFile(directory, s.name, value, method); err != nil {
				return err
			}
		}

		for _, variable := range [][2]string{{"value", value}, {"method", method}, {"orig_method", s.method}} {
			indexed, alias := s.variable(variable[0])
			set(indexed, variable[1])
			set(alias, variable[1])
		}
	}

	return nil
}

// saveSecretFile saves a secret to directory and returns its value as a
// file reference for file secrets.
func (step nativeStep) saveSecretFile(directory, name, value, method string) (string, error) {
	file := filepath.Join(directory, name)

	if step.ci() {
		step.println("Saving secret to " + file)
	} else {
		log, done := step.verboseOutput()
		_, _ = fmt.Fprintln(log, "Saving secret to "+file)

		done()
	}

	if err := writeSecretFile(
		directory,
		name,
		strings.NewReader(value),
		secret.IsLiteral(method),
	); err != nil {
		return "", err
	}

	ownByTaito(file)

	if !secret.IsLiteral(method) {
		return "secret_file:" + file, nil
	}

	return value, nil
}

// writeSecretFile saves a secret value to directory/name. File values are
// base64 encoded and saved decoded.
func writeSecretFile(directory, name string, value io.Reader, literal bool) error {
	if !literal {
		value = base64.NewDecoder(base64.StdEncoding, value)
	}

	return secret.WriteFile(directory, name, func(out io.Writer) error {
		_, err := io.Copy(out, value)
		return err
	})
}

// ownByTaito gives a file that root saved to the taito user.
func ownByTaito(path string) {
	if os.Geteuid() != 0 {
		return
	}

	if account, err := user.Lookup("taito"); err == nil {
		if uid, err := strconv.Atoi(account.Uid); err == nil {
			_ = os.Chown(path, uid, 0)
		}
	}
}

// deleteSecrets deletes the secrets that the environment owns.
func (step nativeStep) deleteSecrets(store secretStore) error {
	if err := step.require("taito_secret_names"); err != nil {
		return err
	}

	for _, s := range chainSecrets(step.getenv) {
		if s.referenced() {
			continue
		}

		if err := store.delete(s.namespace, s.name); err != nil {
			return fmt.Errorf("delete secret %s: %w", s.name, err)
		}
	}

	step.println("")

	return nil
}

// secretRequest tells which secrets a command needs before it runs.
type secretRequest struct {
	fetch      bool
	saveToDisk bool
	purpose    string
	filter     string
}

// requiredSecrets decides which secrets a command needs.
func (step nativeStep) requiredSecrets(refetch bool) secretRequest {
	if step.getenv("taito_command_requires_secrets") != "true" ||
		step.getenv("taito_secrets_retrieved") == "true" && !refetch {
		return secretRequest{}
	}

	command := step.getenv("taito_command")

	switch {
	case command == "build-prepare" || command == "build-release":
		names := step.getenv("taito_secret_names")
		// git.github.build and github-buildbot are older names.
		filter := "version-control"

		for _, name := range []string{"git.github.build", "github-buildbot"} {
			if strings.Contains(names, name) {
				filter = name
				break
			}
		}

		return secretRequest{true, true, "version control release", filter}
	case command != "db-proxy" && (usesDatabase(step.getenv("taito_commands_only_chain")) || command == "db-details"):
		return secretRequest{true, true, "database access", "db"}
	case testingSecrets(command, step.getenv("taito_env")):
		// Kept for backwards compatibility.
		return secretRequest{true, true, "test suites", ""}
	}

	return secretRequest{}
}

// usesDatabase reports whether the command handlers include a database
// plugin, such as postgres-db.
func usesDatabase(handlers string) bool {
	return slices.ContainsFunc(
		chainPlugins(handlers),
		func(plugin string) bool { return pluginHasSuffix(plugin, "db") },
	)
}

// testingSecrets reports whether a test command reads the secrets for
// taito-testing-config.sh, which is kept for backwards compatibility.
func testingSecrets(command, env string) bool {
	return command == "test" && fileExists("taito-testing-config.sh") && !productionLike(env)
}

func (step nativeStep) secretSource(provider string) string {
	env := step.getenv("taito_env")

	if provider == "docker-compose" {
		return "./secrets/" + env
	}

	return secretProviderLabel(provider) + " (" + env + ")"
}

// fetchSecrets exports the secrets that the command needs, and the proxy
// secret for CI/CD tests when proxy is set.
func (step nativeStep) fetchSecrets(
	provider string,
	refetch, proxy bool,
	set func(name, value string),
) error {
	if err := step.require("taito_command", "taito_mode", "taito_env"); err != nil {
		return err
	}

	store := step.secretStore(provider)

	if request := step.requiredSecrets(refetch); request.fetch {
		step.title()
		step.println(
			"Getting secrets from " + step.secretSource(provider) + " for " + request.purpose,
		)

		if err := step.exportSecrets(store, request.saveToDisk, request.filter, set); err != nil {
			return err
		}

		set("taito_secrets_retrieved", "true")
	}

	if proxy && step.getenv("taito_command") == "test" && step.ci() {
		return step.saveProxySecret(store, set)
	}

	return nil
}

// saveProxySecret saves the service account key of the CI/CD database proxy
// to tmp/secrets/proxy_credentials.json.
func (step nativeStep) saveProxySecret(store secretStore, set func(name, value string)) error {
	if err := step.require("taito_project_path"); err != nil {
		return err
	}

	// taito_proxy_credentials_file is no longer used by the templates.
	directory := filepath.Join(step.getenv("taito_project_path"), "tmp", "secrets")
	file := filepath.Join(directory, "proxy_credentials.json")

	set("taito_proxy_credentials_file", "/project/tmp/secrets/proxy_credentials.json")
	set("taito_proxy_credentials_local_file", file)

	namespace, name := "common", "cicd-proxy-serviceaccount.key"
	step.println("Reading proxy secret (" + namespace + "/" + name + ")")
	value, err := store.read(namespace, name, "file")

	if err == nil && value != "" {
		_, err = step.saveSecretFile(directory, filepath.Base(file), value, "file")
	}

	if err != nil {
		step.println(
			"WARNING: Failed to get the proxy secret from " + secretProviderLabel(store.provider),
		)
	}

	if info, statErr := os.Stat(file); statErr != nil || info.Size() == 0 {
		step.println(
			"WARNING: Proxy secret not set (" + namespace + "/" + strings.TrimSuffix(
				name,
				".key",
			) + ")",
		)
	}

	return nil
}
