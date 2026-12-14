package bridge

import (
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/secret/generate"
)

const hintLine = "------------------------------------------------------------------------------"

// generateEnvironmentSecrets generates the secrets of env apply.
func (step nativeStep) generateEnvironmentSecrets() error {
	step.println(
		"Secrets are confidential values that must be kept secret. For example a database password is a secret.",
		"",
	)

	if step.getenv("taito_env") == "local" {
		step.println(
			"Dev environment secrets are used as default values for local secrets during secret generation, if you have authenticated in dev environment.",
			"",
		)
	}

	if !step.confirmed(
		"Generate secrets for "+step.getenv("taito_env")+" environment",
		defaultYes,
	) {
		return nil
	}

	return step.generateSecretsThen(true, "")
}

// generateRotatedSecrets generates the secrets that match the argument.
func (step nativeStep) generateRotatedSecrets() error {
	step.println("Creating secrets")
	return step.generateSecretsThen(false, step.first())
}

// generateZoneSecrets generates the secrets of a zone.
func generateZoneSecrets(skipConfirm bool) nativeHandler {
	return func(step nativeStep) error {
		if step.getenv("taito_secrets") == "" || !step.confirmed("Generate secrets", defaultYes) {
			return nil
		}

		return step.generateSecretsThen(skipConfirm, "")
	}
}

// generateSecretsThen generates the secrets and removes the generated files
// when the command ends, even when it fails.
func (step nativeStep) generateSecretsThen(skipConfirm bool, filter string) error {
	err := step.generateSecrets(skipConfirm, filter)

	if err != nil {
		step.deleteGeneratedFiles(true)
		return err
	}

	return step.continueWith(step.args, func() { step.deleteGeneratedFiles(true) })
}

// cleanGeneratedSecrets removes the generated secret files.
func cleanGeneratedSecrets(message string) nativeHandler {
	return func(step nativeStep) error {
		step.println(message)
		step.deleteGeneratedFiles(false)

		return nil
	}
}

// generateSecrets asks or generates a value for each secret whose name
// contains filter, and marks it changed.
func (step nativeStep) generateSecrets(skipConfirm bool, filter string) error {
	prefix := step.getenv("taito_project") + "-" + step.getenv("taito_env") + "-"

	for _, s := range chainSecrets(step.getenv) {
		if s.referenced() || !strings.Contains(s.name, filter) {
			continue
		}

		title := strings.Replace(s.name, prefix, "", 1)
		step.printTitle(title)

		if hint := step.secretHint(s.name); hint != "" {
			step.println(hint)
		}

		if !skipConfirm &&
			!step.confirmed("Update value for '"+title+"' with method "+s.origMethod, defaultYes) {
			continue
		}

		value, err := step.generateSecret(s, title)

		if err != nil {
			return err
		}

		indexed, _ := s.variable("value")
		step.set(indexed, value)

		changed, _ := s.variable("changed")
		step.set(changed, "true")
	}

	return nil
}

// secretHint returns the hints whose name the secret name contains. Each
// line of taito_global_secret_hints and taito_secret_hints is NAME=TEXT.
func (step nativeStep) secretHint(name string) string {
	var hints []string

	for _, line := range strings.Split(step.getenv("taito_global_secret_hints")+" "+step.getenv("taito_secret_hints"), "\n") {
		line = strings.Join(strings.Fields(strings.ReplaceAll(line, "*", " ")), " ")
		key, text := line, line

		if before, after, found := cutLast(line, "="); found {
			key, text = before, after
		}

		if key != "" && strings.Contains(name, key) {
			hints = append(hints, text)
		}
	}

	return strings.Join(hints, "\n")
}

// generateSecret returns a new value for a secret by its method.
func (step nativeStep) generateSecret(s chainSecret, title string) (string, error) {
	question := "Default value exists. Use the default value for " + step.getenv("taito_env") +
		" environment?"

	if s.defaultValue != "" && !strings.HasPrefix(s.method, "random") && !s.copied() &&
		!strings.HasPrefix(s.origMethod, "read/") && s.method != "provided" &&
		!strings.Contains(s.name, "serviceaccount") && step.confirmed(question, defaultYes) {
		return s.defaultValue, nil
	}

	kind, _, _ := strings.Cut(s.origMethod, "-")

	switch kind {
	case "provided":
		return "", nil
	case "random":
		return step.randomSecret(s.method)
	case "manual":
		return step.manualSecret(s, title)
	case "file":
		step.printFileSecretHints(s.name, title)

		path := ""

		for !fileExists(path) {
			step.println("File path relative to project root folder (for example 'secret.json'):")

			var ok bool

			if path, ok = step.readAnswer(); !ok {
				return "", fmt.Errorf("no file given for secret %s", s.name)
			}
		}

		return "secret_file:" + path, nil
	case "csrkey":
		return step.certificateRequestSecret(s)
	case "htpasswd":
		return step.htpasswdSecret(s)
	case "template":
		_, name, _ := strings.Cut(s.method, "-")
		file, err := generate.WriteTemplate("./scripts", "./tmp", name, templateLookup(step.getenv))

		if err != nil {
			return "", err
		}

		step.rememberGeneratedFile(s, file)

		return "secret_file:" + file, nil
	}

	if !s.copied() && !strings.HasPrefix(s.origMethod, "read/") {
		step.println("ERROR: Unknown secret method: " + s.origMethod)
		return "", ExitStatus(1)
	}

	return "", nil
}

func templateLookup(getenv func(string) string) func(string) string {
	return func(name string) string {
		switch name {
		case "PROJECT":
			return strings.ReplaceAll(getenv("taito_project"), "-", "_")
		case "ENV":
			return strings.ReplaceAll(getenv("taito_env"), "-", "_")
		default:
			return getenv(name)
		}
	}
}

// randomSecret generates a random string, words or UUID. A suffix such as
// random-32 or random-words-4 sets the length. Local environments use the
// configured default password.
func (step nativeStep) randomSecret(method string) (string, error) {
	length := afterLast(method, "-")

	switch length {
	case "random", "string":
		length = "48"
	case "words":
		length = "6"
	}

	if step.getenv("taito_env") == "local" {
		step.println("Using the configured default password for the local environment")

		if err := step.require("taito_default_password"); err != nil {
			return "", err
		}

		return step.getenv("taito_default_password"), nil
	}

	switch {
	case strings.HasPrefix(method, "random-words"):
		value, err := generate.Random("words", []string{length})
		step.println("Random words generated (" + length + " words)")

		return value, err
	case strings.HasPrefix(method, "random-uuid"):
		value, err := generate.Random("uuid", nil)

		step.println("Random UUID generated")

		return value, err
	default:
		value, err := generate.Random("string", []string{length})
		step.println("Random string generated (" + length + " characters)")

		return value, err
	}
}

// manualSecret asks for a value twice. A suffix such as manual-12 sets the
// minimum length, which is 8 by default.
func (step nativeStep) manualSecret(s chainSecret, title string) (string, error) {
	minimum, err := strconv.Atoi(afterLast(s.method, "-"))

	if err != nil {
		minimum = 8
	}

	step.printManualSecretHints(s.name, title)

	for {
		step.printf("New secret value (min %d characters):\n", minimum)
		value, ok := step.readHiddenAnswer()
		step.println("New secret value again:")
		again, ok2 := step.readHiddenAnswer()

		if len([]rune(value)) >= minimum && value == again {
			return value, nil
		}

		if !ok || !ok2 {
			return "", fmt.Errorf("no value given for secret %s", s.name)
		}

		if value != again {
			step.eprintln("Values did not match. Try again.")
		} else {
			step.eprintln(
				fmt.Sprintf("The value must be at least %d characters. Try again.", minimum),
			)
		}
	}
}

func (step nativeStep) hint(title string, lines ...string) {
	step.println(hintLine)
	step.println(lines...)
	step.println(hintLine, "", "["+title+"]")
}

func (step nativeStep) printManualSecretHints(name, title string) {
	project, env := step.getenv("taito_project"), step.getenv("taito_env")
	account := strings.ReplaceAll(project, "-", "") + strings.ReplaceAll(env, "-", "")

	if strings.Contains(name, "storage") {
		switch step.getenv("taito_provider") {
		case "azure":
			lines := []string{
				"You most likely can find the security credentials from one of the following webpages.",
			}

			if strings.Contains(name, "accessKey") {
				lines = append(
					lines,
					"Use the storage account name as the secret value. Most likely it is '"+account+"'.",
				)
			} else if strings.Contains(name, "secretKey") {
				lines = append(
					lines,
					"There are at least two secret keys on that page. You can use any of them as the secret value.",
				)
			}

			base := "https://portal.azure.com/#@" + step.getenv(
				"taito_provider_org_id",
			) + "/resource/subscriptions/" +
				step.getenv(
					"taito_provider_billing_account_id",
				) + "/resourceGroups/" + step.getenv(
				"taito_resource_namespace_id",
			) +
				"/providers/Microsoft.Storage/storageAccounts"
			lines = append(lines, "", base+"/"+account+"/keys",
				base+"/"+strings.ReplaceAll(step.getenv("st_bucket_name"), "-", "")+"/keys", base)
			step.hint(title, lines...)
		case "aws":
			step.hint(
				title,
				"You most likely can find the security credentials from the following webpage.",
				"Look for a user named: "+project+"-"+env+"-application",
				"",
				"https://console.aws.amazon.com/iam/home?region="+step.getenv(
					"taito_provider_region",
				)+"#/users",
			)
		case "gcp":
			step.hint(
				title,
				"You most likely can find the security credentials from the following webpage.",
				"Look for 'Access keys for service accounts' and create access keys for an",
				"appropriate service account.",
				"",
				"https://console.cloud.google.com/storage/settings;tab=interoperability?project="+step.getenv(
					"taito_resource_namespace_id",
				),
			)
		}
	}

	if strings.Contains(name, "version-control-buildbot") {
		step.hint(
			title,
			"This is most likely a secret token used for tagging git repository and",
			"publishing release notes during production release. You can find it from",
			"your version control provider ("+step.getenv(
				"taito_vc_provider",
			)+") web user interface.",
			"Note that the secret token is optional (you can enter anything).",
		)
	}
}

func (step nativeStep) printFileSecretHints(name, title string) {
	provider, zone := step.getenv("taito_provider"), step.getenv("taito_type") == "zone"

	if provider == "gcp" && strings.Contains(name, "serviceaccount") {
		project := step.getenv("taito_resource_namespace_id")

		if zone {
			project = step.getenv("taito_zone")
		}

		step.hint(title, "You most likely can download the service account key as json file from",
			"the following web page by selecting the correct service account and then",
			"pressing the 'add key' button.", "",
			googleConsoleURL(step.getenv, "apis/credentials", project))
	}

	switch {
	case !zone:
	case provider == "gcp" && strings.Contains(name, "-db-ssl."):
		step.hint(title, "You most likely can download the database SSL certificates from",
			"the following web page by navigating to the Connections -> Security page of",
			"the correct database instance and then by creating a new client certificate",
			"that will include the server CA, client cert, and client key.", "",
			googleConsoleURL(step.getenv, "sql/instances", step.getenv("taito_zone")))
	case provider == "upcloud" && strings.Contains(name, "-db-ssl."):
		step.hint(title, "You most likely can download the database SSL certificates from",
			"the following web page by navigating to the correct database",
			"and downloading the certificate from the Auth section of the overview page.", "",
			"https://hub.upcloud.com/database")
	case provider == "aws" && strings.Contains(name, "-ssl.ca"):
		step.hint(title, "This is probably a root certificate for your database. You can most",
			"likely download it from here:", "",
			"https://docs.aws.amazon.com/AmazonRDS/latest/UserGuide/UsingWithRDS.SSL.html")
	case strings.Contains(name, "-ssl."):
		step.println(hintLine,
			"This is most likely a client certificate for your database. You can probably",
			"download it from your cloud provider database settings.", hintLine)
	}
}

// rememberGeneratedFile records a generated file for clean up.
func (step nativeStep) rememberGeneratedFile(s chainSecret, file string) {
	step.set(fmt.Sprintf("taito_generated_secret_file_%d", s.index), file)
}

// certificateRequestSecret creates a private key and a certificate signing
// request, and returns the key.
func (step nativeStep) certificateRequestSecret(s chainSecret) (string, error) {
	ask := func(prompt string) string {
		step.printf("%s", prompt)
		return step.readLine()
	}
	domain := ""

	for domain == "" {
		step.printf("Domain name: ")

		var ok bool

		if domain, ok = step.readAnswer(); !ok {
			return "", fmt.Errorf("no domain given for secret %s", s.name)
		}
	}

	subject := pkix.Name{}

	for _, field := range []struct {
		prompt string
		value  *[]string
	}{
		{"Country (optional): ", &subject.Country},
		{"State or province (optional): ", &subject.Province},
		{"City (optional): ", &subject.Locality},
		{"Organization (optional): ", &subject.Organization},
		{"Organizational unit (optional): ", &subject.OrganizationalUnit},
	} {
		if answer := ask(field.prompt); answer != "" {
			*field.value = []string{answer}
		}
	}

	email := ask("Email (optional): ")
	directory, err := generate.CSR{Domain: domain, Subject: subject, Email: email}.Write("./tmp")

	if err != nil {
		return "", err
	}

	key := filepath.Join(directory, "private.key")
	step.rememberGeneratedFile(s, key)
	step.println(
		"Send '" + filepath.Join(directory, "request.csr") + "' to the certificate authority.",
	)

	return "secret_file:" + key, nil
}

// htpasswdSecret asks for users and passwords until an empty username.
func (step nativeStep) htpasswdSecret(s chainSecret) (string, error) {
	plain := s.method == "htpasswd-plain"

	if plain {
		step.println("NOTE: This method stores passwords in plain text.")
	}

	if err := os.MkdirAll("tmp", 0o700); err != nil {
		return "", err
	}

	file, err := os.CreateTemp("tmp", "taito-htpasswd.")

	if err != nil {
		return "", err
	}

	_ = file.Close()
	path := filepath.Join("tmp", filepath.Base(file.Name()))
	step.rememberGeneratedFile(s, path)
	step.println("Enter an empty username when you are done.")

	for {
		step.printf("Username: ")
		username, ok := step.readAnswer()

		if username == "" {
			break
		}

		step.printf("Password: ")
		password := step.readHiddenLine()
		step.printf("Repeat password: ")
		again := step.readHiddenLine()

		if !ok {
			break
		}

		if password != again {
			step.eprintln("Passwords did not match.")
			continue
		}

		if err := generate.WriteHtpasswd(path, username, []byte(password), plain); err != nil {
			// The file itself failed; asking again would not help.
			if errors.As(err, new(*fs.PathError)) {
				return "", err
			}

			step.eprintln(
				"ERROR: User " + username + " was not added: " + err.Error() + ". Try again.",
			)
		}
	}

	return "secret_file:" + path, nil
}

// deleteGeneratedFiles removes the files that secret generation created
// under ./tmp, and their directories, but never files that the user gave.
func (step nativeStep) deleteGeneratedFiles(quiet bool) {
	for _, variable := range step.environ() {
		name, value, _ := strings.Cut(variable, "=")

		if !strings.HasPrefix(name, "taito_generated_secret_file_") {
			continue
		}

		file := "./" + strings.TrimPrefix(filepath.Clean(value), "./")

		if !strings.HasPrefix(file, "./tmp/") || !fileExists(file) {
			continue
		}

		if !quiet {
			step.println("Deleting generated secret file '" + file + "'")
		}

		if err := os.Remove(file); err != nil {
			continue
		}

		if directory := filepath.Dir(
			file,
		); strings.HasPrefix(
			filepath.Base(directory),
			"taito-secret-",
		) {
			_ = os.Remove(directory)
		}
	}
}
