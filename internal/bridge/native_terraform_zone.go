package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/render"
	"github.com/TaitoUnited/taito-go/internal/terraform"
)

// The zone Terraform module lives in ./terraform of the zone directory.
const zoneTerraformDirectory = "terraform"

const remoteStateMarker = "TODO: ENABLE TERRAFORM BACKEND HERE"

// zoneTerraform initializes the zone Terraform module and runs operation
// with args. An empty operation only initializes.
// A failed operation can be retried after confirmation.
func (step nativeStep) zoneTerraform(initOptions, operation string, args ...string) error {
	rendered, err := renderZoneVariables()

	defer func() {
		for _, path := range rendered {
			_ = os.Remove(path)
		}
	}()

	if err != nil {
		return err
	}

	variables := step.terraformVariables(zoneTerraformDirectory, "./terraform.log")
	deployment := terraform.Deployment{
		Directory:   zoneTerraformDirectory,
		InitOptions: strings.Fields(initOptions),
	}
	initialize, err := deployment.Initialize(false, true)

	if err != nil {
		return err
	}

	for _, command := range initialize {
		command.Inherited = variables

		if err := step.run(command); err != nil {
			return err
		}
	}

	if operation == "" {
		return nil
	}

	options := append(strings.Fields(step.getenv("terraform_apply_options")), args...)
	action, err := deployment.Action(operation, options)

	if err != nil {
		return err
	}

	action.Inherited = variables

	for attempt := 1; ; attempt++ {
		err := step.run(action)

		// Without a terminal the prompt takes its default, yes, so the
		// retries are bounded.
		if err == nil || process.IsInterrupted(step.ctx, err) ||
			attempt > unattendedTerraformRetries && !terminalInput(step.stdin()) {
			return err
		}

		step.println("", "Terraform execution failed. Sometimes you can resolve problems just",
			"by running Terraform scripts again.")

		if !step.confirmed("Try again with the same configuration values", defaultYes) {
			return ExitStatus(1)
		}

		step.println("Running Terraform again...")
	}
}

// unattendedTerraformRetries is how many times a failed zone Terraform run
// is retried without a terminal to confirm the retries.
const unattendedTerraformRetries = 2

// renderZoneVariables renders each *.yaml file of the zone directory to
// *.json.tmp for the Terraform module, and returns the files to delete. The
// Bash helper deleted every *.tmp file afterwards.
func renderZoneVariables() ([]string, error) {
	sources, err := filepath.Glob("*.yaml")

	if err != nil {
		return nil, err
	}

	for _, source := range sources {
		if err := render.TerraformVariables(
			os.Stderr,
			nil,
			strings.TrimSuffix(source, ".yaml")+".json.tmp",
			source,
		); err != nil {
			return zoneTemporaryFiles(), err
		}
	}

	return zoneTemporaryFiles(), nil
}

func zoneTemporaryFiles() []string {
	files, _ := filepath.Glob("*.tmp")
	return files
}

// markFirstRunDone switches the first_run variable of the zone module off.
func markFirstRunDone() {
	_ = replaceInFile(
		filepath.Join(zoneTerraformDirectory, "variables.tf"),
		`"true" # first_run`,
		`"false"`,
	)
}

func (step nativeStep) zoneTerraformApply() error {
	return step.zoneTerraform(step.getenv("terraform_init_options"), "apply", step.args...)
}

func (step nativeStep) zoneTerraformDestroy() error {
	return step.zoneTerraform(step.getenv("terraform_init_options"), "destroy", step.args...)
}

func (step nativeStep) zoneInitTerraform() error {
	if !step.confirmed("Initialize terraform", defaultYes) {
		return nil
	}

	return step.zoneTerraform(
		strings.TrimSpace(step.getenv("terraform_init_options")+" -upgrade"),
		"",
	)
}

func (step nativeStep) zoneApplyTerraform() error {
	if !step.confirmed("Apply changes by running terraform scripts", defaultYes) {
		return nil
	}

	if err := step.zoneTerraform(step.getenv("terraform_init_options"), "apply"); err != nil {
		return err
	}

	markFirstRunDone()
	step.println("")

	if !step.confirmed("Change database master password", defaultYes) {
		return nil
	}

	step.printTitle("CHANGE DATABASE MASTER PASSWORD")
	step.println("",
		"Your database admin password was saved to Terraform state in plain text",
		"on the first run, and you may want to change it, if you have not already.",
		"You most likely can change the password on cloud provider web console.",
		"Look for 'reset password', 'modify', or 'users' in the database section.",
		"")
	link := step.linkOutput("link-databases")

	if link == "" {
		link = step.linkOutput("link-dashboard")
	}

	if link != "" {
		step.pause("Press enter to open the web console at:", link)

		if err := step.openBrowser(link); err != nil {
			return err
		}
	}

	step.pause("Press enter once the password has been changed")

	return nil
}

// linkOutput returns the non-blank lines that a nested link command prints.
func (step nativeStep) linkOutput(command string) string {
	output, _ := step.output(step.taitoCommand([]string{"-q"}, command), io.Discard)

	var lines []string

	for line := range strings.Lines(output) {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, strings.TrimRight(line, "\n"))
		}
	}

	return strings.Join(lines, "\n")
}

func (step nativeStep) zoneDestroyTerraform() error {
	if !step.confirmed("Destroy zone by running terraform scripts", defaultYes) {
		return nil
	}

	return step.zoneTerraform(step.getenv("terraform_init_options"), "destroy")
}

// zoneContinueTerraform enables the remote state backend after the first
// run, or applies the module again.
func (step nativeStep) zoneContinueTerraform() error {
	main := filepath.Join(zoneTerraformDirectory, "main.tf")
	data, err := os.ReadFile(main)

	if err == nil && strings.Contains(string(data), remoteStateMarker) &&
		step.confirmed("Enable remote state by running terraform scripts again", defaultYes) {
		var kept strings.Builder

		for line := range strings.Lines(string(data)) {
			if !strings.Contains(line, remoteStateMarker) {
				kept.WriteString(line)
			}
		}

		//nolint:gosec // Terraform sources stay readable.
		if err := os.WriteFile(main, []byte(kept.String()), 0o644); err != nil {
			return err
		}

		markFirstRunDone()

		if err := step.zoneTerraform(step.getenv("terraform_init_options"), "apply"); err != nil {
			return err
		}

		return removeAll(filepath.Join(zoneTerraformDirectory, "terraform.tfstate"),
			filepath.Join(zoneTerraformDirectory, "terraform.tfstate.backup"))
	}

	if !step.confirmed("Apply changes by running terraform scripts", defaultYes) {
		return nil
	}

	return step.zoneTerraform(step.getenv("terraform_init_options"), "apply")
}

// zoneMoveBastionKeys moves the bastion SSH keys that Terraform generated to
// ~/.ssh and adds the bastion host to the SSH configuration.
func (step nativeStep) zoneMoveBastionKeys() error {
	private := filepath.Join(zoneTerraformDirectory, "id_rsa")

	if !fileExists(private) || !fileExists(private+".pub") ||
		!step.confirmed("Move bastion host SSH keys from ./terraform to ~/.ssh?", defaultYes) {
		return nil
	}

	if err := step.require("taito_zone"); err != nil {
		return err
	}

	ip := step.terraformOutput("bastion_public_ip")
	zone := step.getenv("taito_zone")
	ssh, err := homePath(".ssh")

	if err != nil {
		return err
	}

	key := filepath.Join(ssh, zone+"_rsa")
	step.println("Moving bastion host key: " + zone + "_rsa")

	for _, suffix := range []string{"", ".pub"} {
		if err := moveFile(private+suffix, key+suffix, 0o600); err != nil {
			return err
		}
	}

	config := filepath.Join(ssh, "config")

	if fileExists(config + ".taito") {
		config += ".taito"
	}

	existing, err := os.ReadFile(config)

	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}

	if ip == "" || strings.Contains(string(existing), ip) {
		return nil
	}

	step.println("Adding bastion host " + ip + " to " + config)
	file, err := os.OpenFile(config, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)

	if err != nil {
		return err
	}

	_, err = fmt.Fprintf(file, "\nHost %s\n    IdentityFile ~/.ssh/%s_rsa\n\n", ip, zone)

	return errors.Join(err, file.Close())
}

func (step nativeStep) zoneTerraformOutput() error {
	return step.run(process.New(zoneTerraformDirectory, "terraform", "output"))
}

func (step nativeStep) zoneShowTerraformDetails() error {
	step.println("Displaying some zone details.")
	return step.zoneTerraformOutput()
}

// terraformOutput returns a zone module output. Lists and maps are joined
// with spaces; a missing output is empty.
func (step nativeStep) terraformOutput(name string) string {
	output, err := step.output(
		process.New(zoneTerraformDirectory, "terraform", "output", "-json", name),
		io.Discard,
	)

	if err != nil {
		return ""
	}

	data := []byte(output)

	var value any

	if json.Unmarshal(data, &value) != nil {
		return strings.TrimSpace(string(data))
	}

	var words []string

	switch value := value.(type) {
	case []any:
		for _, item := range value {
			words = append(words, fmt.Sprint(item))
		}
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			words = append(words, fmt.Sprint(value[key]))
		}
	case nil:
	default:
		words = []string{fmt.Sprint(value)}
	}

	return strings.Join(strings.Fields(strings.Join(words, " ")), " ")
}

// zoneConfigFiles are the zone configuration files that hold placeholders.
var zoneConfigFiles = []string{"taito-config.sh", "taito.yaml"}

// zoneReplacePlaceholders replaces the example values of a new zone in its
// configuration and Terraform sources.
func (step nativeStep) zoneReplacePlaceholders() error {
	if !step.confirmed(
		"Replace placeholders with real values in taito_config.sh and terraform/*",
		defaultYes,
	) {
		return nil
	}

	if !fileExists(zoneTerraformDirectory) {
		return fmt.Errorf("the zone has no %s directory", zoneTerraformDirectory)
	}

	if err := step.require("taito_organization"); err != nil {
		return err
	}

	sources, err := filepath.Glob(filepath.Join(zoneTerraformDirectory, "*.tf"))

	if err != nil {
		return err
	}

	replace := func(placeholder, value string, files []string) error {
		step.println(placeholder)

		for _, file := range files {
			if err := replaceInFile(file, placeholder, value); err != nil {
				return err
			}
		}

		return nil
	}

	hexchars := step.regionHexchars()
	step.println("Replacing hardcoded example values in taito_config and terraform/*")
	zone, region := step.getenv("taito_zone"), step.getenv("taito_provider_region")
	replacements := []struct {
		placeholder, value string
		files              []string
		when               bool
	}{
		{
			"TAITO_PROVIDER_TAITO_ZONE_ID",
			step.terraformOutput("taito_provider_taito_zone_id"),
			zoneConfigFiles,
			true,
		},
		{"TAITO_ORGANIZATION", step.getenv("taito_organization"), sources, true},
		{
			"TAITO_PROVIDER_REGION_HEXCHARS",
			hexchars,
			append(slices.Clone(sources), zoneConfigFiles...),
			hexchars != "",
		},
		{"TAITO_PROVIDER_REGION", region, sources, true},
		{
			"TAITO_STATE_BUCKET",
			step.getenv("taito_state_bucket"),
			sources,
			step.getenv("taito_state_bucket") != "",
		},
		{
			"MYSQL_INSTANCES",
			step.getenv("mysql_instances"),
			sources,
			step.getenv("mysql_instances") != "",
		},
		{
			"POSTGRES_INSTANCES",
			step.getenv("postgres_instances"),
			sources,
			step.getenv("postgres_instances") != "",
		},
		{"TAITO_ZONE_ABBR", strings.ReplaceAll(zone, "-", ""), sources, true},
		{"TAITO_ZONE", zone, sources, true},
	}

	for _, replacement := range replacements {
		if !replacement.when {
			continue
		}

		if err := replace(
			replacement.placeholder,
			replacement.value,
			replacement.files,
		); err != nil {
			return err
		}
	}

	for _, output := range []struct{ placeholder, name, file string }{
		{"TAITO_BASTION_PUBLIC_IP", "bastion_public_ip", ""},
		{"POSTGRES_HOST", "postgres_hosts", ""},
		{"POSTGRES_HOST", "postgres_hosts", "databases.yaml"},
		{"MYSQL_HOST", "mysql_hosts", ""},
		{"MYSQL_HOST", "mysql_hosts", "databases.yaml"},
		{"POSTGRES_HOSTS", "postgres_hosts", ""},
		{"MYSQL_HOSTS", "mysql_hosts", ""},
	} {
		files := zoneConfigFiles

		if output.file != "" {
			files = []string{output.file}
		}

		var containing []string

		for _, file := range files {
			if data, err := os.ReadFile(
				file,
			); err == nil &&
				strings.Contains(string(data), output.placeholder) {
				containing = append(containing, file)
			}
		}

		if len(containing) == 0 {
			continue
		}

		step.println("Determining " + output.name)

		if value := step.terraformOutput(output.name); value != "" {
			if err := replace(output.placeholder, value, containing); err != nil {
				return err
			}
		}
	}

	step.println("")

	return nil
}

// regionHexchars determines the hexadecimal string that AWS adds to database
// endpoints of a region, when the zone configuration still has a placeholder.
func (step nativeStep) regionHexchars() string {
	hexchars := step.getenv("taito_provider_region_hexchars")

	if step.getenv("taito_provider") != "aws" || hexchars != "TAITO_PROVIDER_REGION_HEXCHARS" {
		return hexchars
	}

	var database, instance string

	for _, candidate := range []struct{ database, names string }{
		{"postgres", "postgres_default_name postgres_default_instance"},
		{"mysql", "mysql_default_name mysql_default_instance"},
		{"postgres", "postgres_instances"},
		{"mysql", "mysql_instances"},
	} {
		for _, name := range strings.Fields(candidate.names) {
			if instance == "" {
				instance = step.getenv(name)
			}
		}

		if instance != "" {
			database = candidate.database
			break
		}
	}

	if database == "" {
		return hexchars
	}

	region := step.getenv("taito_provider_region")
	step.println("Detemining hexadecimal string for region " + region)
	endpoint := step.terraformOutput(database + "_instance_endpoint")
	pattern := regexp.MustCompile(
		"^" + regexp.QuoteMeta(instance) + `\.(.*)\.` + regexp.QuoteMeta(region),
	)
	match := pattern.FindStringSubmatch(endpoint)

	if match == nil || match[1] == "" {
		step.println("WARNING: Could not determine hexadecimal string", "")
		return hexchars
	}

	step.println(match[1], "")

	return match[1]
}
