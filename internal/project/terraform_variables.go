package project

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// AllVariables in projectVariables passes every variable of the variables
// section to the Terraform module.
const AllVariables = "*"

// backendSetting is the name of a setting of a Terraform backend.
var backendSetting = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_-]*$`)

// terraformReserved are the names that Terraform does not accept for an
// input variable.
var terraformReserved = []string{
	"source", "version", "providers", "count", "for_each", "lifecycle", "depends_on", "locals",
}

// validateRenderFiles checks the files of a render setting of the entry name
// of section.
func validateRenderFiles(section, name string, files []string) error {
	if len(files) == 0 {
		return fmt.Errorf("%s entry %q needs at least one file in render.files", section, name)
	}

	for _, path := range files {
		if !localPath(path) {
			return fmt.Errorf("%s entry %q has an invalid render file path %q", section, name, path)
		}
	}

	return nil
}

// validateVariables checks the variables, projectVariables,
// secretVariables and backend settings of the module name. Whether
// projectVariables and secretVariables name what taito.yaml defines is
// checked with the configuration, by validateReferences.
func (module TerraformModule) validateVariables(name string) error {
	for _, variable := range slices.Sorted(maps.Keys(module.Variables)) {
		if err := terraformVariableName(variable); err != nil {
			return fmt.Errorf("deployments.terraform entry %q: variables: %w", name, err)
		}

		if _, err := TerraformValue(module.Variables[variable]); err != nil {
			return fmt.Errorf(
				"deployments.terraform entry %q: variables.%s: %w",
				name,
				variable,
				err,
			)
		}
	}

	for _, variable := range slices.Sorted(maps.Keys(module.SecretVariables)) {
		if err := terraformVariableName(variable); err != nil {
			return fmt.Errorf("deployments.terraform entry %q: secretVariables: %w", name, err)
		}

		if _, both := module.Variables[variable]; both {
			return fmt.Errorf(
				"deployments.terraform entry %q sets %s in both variables and secretVariables",
				name,
				variable,
			)
		}
	}

	for index, variable := range module.ProjectVariables {
		if variable != AllVariables && VariableNameProblem(variable) != "" ||
			slices.Index(module.ProjectVariables, variable) != index {
			return fmt.Errorf(
				"deployments.terraform entry %q: projectVariables lists each name of the variables "+
					"section once, or \"*\" for all of them, not %q",
				name,
				variable,
			)
		}

		if variable != AllVariables && slices.Contains(terraformReserved, variable) {
			return fmt.Errorf(
				"deployments.terraform entry %q: projectVariables: Terraform reserves the name %s; "+
					"pass the variable under another name in variables, as ${var.%s}",
				name,
				variable,
				variable,
			)
		}
	}

	for _, setting := range slices.Sorted(maps.Keys(module.Backend)) {
		if !backendSetting.MatchString(setting) {
			return fmt.Errorf(
				"deployments.terraform entry %q has an invalid backend setting name %q",
				name,
				setting,
			)
		}

		// The settings become arguments of terraform init, which a plan
		// prints and other users of the computer can read.
		if backendCredential.MatchString(setting) {
			return fmt.Errorf(
				"deployments.terraform entry %q: backend.%s is a credential, which an argument "+
					"of terraform would show; give it with the environment variable of the backend",
				name,
				setting,
			)
		}

		if _, err := scalarText(module.Backend[setting]); err != nil {
			return fmt.Errorf(
				"deployments.terraform entry %q: backend.%s must be a string, a number or a boolean; "+
					"write other backend settings in a file of backendConfigs",
				name,
				setting,
			)
		}
	}

	return nil
}

// backendCredential matches the whole name of a backend setting that
// holds a credential: password, access_key, secret_key, sas_token,
// client_secret, credentials, encryption_key, conn_str and the like. A
// setting that names where a credential or a key is, such as
// kms_encryption_key, secret_suffix, shared_credentials_file or
// oidc_token_file_path, is none.
var backendCredential = regexp.MustCompile(
	`(?i)^(?:(?:.*_)?password|(?:.*_)?token|(?:.*_)?secret|secret_key|access_key|` +
		`credentials|encryption_key|sse_customer_key|client_key|conn_str|http_auth)$`,
)

func terraformVariableName(name string) error {
	switch {
	case !environmentVariableName.MatchString(name):
		return fmt.Errorf(
			"invalid Terraform variable name %q: use letters, digits and _, not starting with a digit",
			name,
		)
	case slices.Contains(terraformReserved, name):
		return fmt.Errorf("the variable name %q is reserved by Terraform", name)
	}

	return nil
}

// scalarText returns a string, number or boolean of taito.yaml as text.
func scalarText(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		if strings.ContainsRune(typed, 0) {
			return "", fmt.Errorf("the value contains a null byte")
		}

		return typed, nil
	case bool:
		return strconv.FormatBool(typed), nil
	case int:
		return strconv.Itoa(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case uint64:
		return strconv.FormatUint(typed, 10), nil
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), nil
	default:
		return "", fmt.Errorf("not a string, a number or a boolean")
	}
}

// TerraformValue returns value, a value of deployments.terraform.NAME
// .variables, as Terraform reads it from a TF_VAR_ environment variable:
// a string, number or boolean as text, and a list or a mapping as JSON.
func TerraformValue(value any) (string, error) {
	switch value.(type) {
	case nil:
		return "", fmt.Errorf("the variable has no value; remove it, or give it one")
	case []any, map[string]any:
		encoded, err := json.Marshal(value)

		if err != nil {
			return "", fmt.Errorf("the value cannot be written as JSON: %w", err)
		}

		if strings.Contains(string(encoded), `\u0000`) {
			return "", fmt.Errorf("the value contains a null byte")
		}

		return string(encoded), nil
	default:
		return scalarText(value)
	}
}

// BackendSettings returns the backend settings of the module as the
// NAME=VALUE arguments of -backend-config, in name order.
func (module TerraformModule) BackendSettings() []string {
	var settings []string

	for _, name := range slices.Sorted(maps.Keys(module.Backend)) {
		if value, err := scalarText(module.Backend[name]); err == nil {
			settings = append(settings, name+"="+value)
		}
	}

	return settings
}

// validateTerraformReferences checks that projectVariables and
// secretVariables of the Terraform modules name variables and secrets of
// the configuration.
func (data config) validateTerraformReferences() []error {
	var problems []error

	variables := slices.Sorted(maps.Keys(data.Variables))

	for _, name := range slices.Sorted(maps.Keys(data.Deployments.Terraform)) {
		module := data.Deployments.Terraform[name]

		for _, variable := range module.ProjectVariables {
			if _, defined := data.Variables[variable]; variable != AllVariables && !defined {
				problems = append(
					problems,
					entry(
						fmt.Errorf(
							"deployments.terraform entry %q: projectVariables names %s, which is not under variables%s",
							name,
							variable,
							suggestion(variable, variables),
						),
						"deployments", "terraform", name,
					),
				)
			}
		}

		for _, variable := range slices.Sorted(maps.Keys(module.SecretVariables)) {
			if _, defined := data.Secrets[module.SecretVariables[variable]]; !defined {
				problems = append(
					problems,
					entry(
						fmt.Errorf(
							"deployments.terraform entry %q: secretVariables.%s references unknown secret %q",
							name,
							variable,
							module.SecretVariables[variable],
						),
						"deployments", "terraform", name,
					),
				)
			}
		}
	}

	return problems
}
