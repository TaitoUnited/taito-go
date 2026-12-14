package bridge

import (
	"cmp"
	"errors"
	"os"
	"regexp"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// googleLink matches the query of a google.com link.
var googleLink = regexp.MustCompile(`(google\.com[^ ]*\?)`)

var helmDisabled = regexp.MustCompile(`helm_enabled.false`)

// googleAuthUser adds the authuser parameter of taito_google_authuser to
// the google.com links of the open and link commands.
func (step nativeStep) googleAuthUser() error {
	user := step.getenv("taito_google_authuser")

	for _, name := range []string{"link_global_urls", "link_urls"} {
		step.set(name, googleLink.ReplaceAllString(step.getenv(name), "${1}authuser="+user+"&"))
	}

	return nil
}

func googleAuthUserApplies(step nativeStep) bool {
	command := step.getenv("taito_command")

	return step.getenv("taito_google_authuser") != "" &&
		(strings.HasPrefix(command, "open-") || strings.HasPrefix(command, "link-"))
}

// zoneReadyTip tells what to do after a zone is applied.
func (step nativeStep) zoneReadyTip() error {
	data, err := os.ReadFile("taito-config.sh")

	if err == nil && helmDisabled.Match(data) {
		step.println(
			"TIP: Perhaps now you should:",
			"",
			"1) Enable Helm by configuring 'helm_enabled=true' in taito-config.sh",
			"2) Enable Terraform remote backend in terraform/main.tf by removing comment",
			"   markers from around it.",
			"3) Run Terraform scripts again with '"+commandName()+" zone apply'.",
			"",
			"NOTE: During '"+commandName()+" zone apply' you can skip the steps that you have already",
			"executed successfully, but you need to run Terraform again after enabling",
			"Helm. And if Terraform execution fails, try to retry once again.",
		)

		return nil
	}

	step.println("The zone is ready. Configure your projects to use it in their",
		"taito-config.sh or taito.yaml.", "")

	return nil
}

// createZone copies a zone template from the template repository into a
// new directory on the host.
func (step nativeStep) createZone() error {
	if len(step.args) == 0 || step.args[0] == "" {
		return errors.New("template not given")
	}

	template := step.args[0]
	source := cmp.Or(
		step.getenv("template_default_zone_source_git"),
		"git@github.com:TaitoUnited/taito-templates//infrastructure",
	)
	// Like ${source%//*} and ${source#*//} in Bash.
	repository, templatePath := source, template

	if first := strings.Index(source, "//"); first >= 0 {
		repository, templatePath = source[:strings.LastIndex(source, "//")], source[first+2:]+"/"+template
	}

	step.println("",
		"HINT: Some namespaces are global in cloud environments. Therefore it is best",
		"to use globally unique names to avoid naming conflicts.", "",
		"Zone name? (e.g. 'myorg-"+template+"', preferably globally unique)")
	zone := strings.TrimSpace(step.readLine())

	if zone == "" || strings.ContainsAny(zone, "/ ") {
		return errors.New("give a zone name without spaces or slashes")
	}

	quote := process.Quote
	options := step.getenv("taito_options")

	return step.onHost(`
  set -e
  export GIT_PAGER=''
  mkdir -p "${HOME}/.taito/tmp"
  rm -rf "${HOME}/.taito/tmp/"` + quote(zone) + `
  echo Cloning from ` + quote(repository) + `
  git clone -q -b master --single-branch --depth 1 ` + quote(repository) + ` "${HOME}/.taito/tmp/"` + quote(zone) + `
  echo Copying template ` + quote(templatePath) + `
  cp -r "${HOME}/.taito/tmp/"` + quote(zone+"/"+templatePath) + ` ` + quote(zone) + `
  ` + quote(commandName()) + ` ` + options + ` -- sed -i s/taito_zone=my-zone/taito_zone=` + quote(zone) + `/ ` + quote(zone+"/taito-config.sh") + `
  echo
  echo Created new directory: ` + quote(zone) + `
  echo
  echo ` + quote("1) Go to the new directory: cd "+zone) + `
  echo "2) Edit taito-config.sh and '*.yaml' files. Change at least all settings marked with 'CHANGE'"
  echo "3) Run '` + commandName() + ` upgrade' to make sure your Taito CLI installation is up-to-date and clean"
  echo "4) Authenticate with '` + commandName() + ` auth' and follow instructions"
  echo "5) Apply configuration with '` + commandName() + ` zone apply' and follow instructions"
  echo
`)
}
