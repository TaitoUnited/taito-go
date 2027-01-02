// Package pulumi builds the calls of the Pulumi CLI for a stack of a
// program.
package pulumi

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
)

// ImageTagVariable is the environment variable in which a program gets
// the image tag of a deployment.
const ImageTagVariable = "TAITO_IMAGE_TAG"

// Stack is a stack of the Pulumi program in Directory. Every command
// names the stack and the backend, and never depends on the stack that
// was selected or the backend that was logged in to earlier.
type Stack struct {
	// Directory is the absolute directory of the program.
	Directory string
	Name      string
	// Backend is the PULUMI_BACKEND_URL of the commands.
	Backend string
	// ConfigFile is the settings file of the stack, relative to Directory,
	// for a stack that does not read Pulumi.NAME.yaml.
	ConfigFile string
	// PolicyPacks are the directories of the policy packs that a preview
	// and an update check.
	PolicyPacks []string
	// ImageTag is what the program reads as TAITO_IMAGE_TAG. Without it
	// the program gets none, also when the caller has the variable.
	ImageTag string
	// Interactive tells that a person can answer Pulumi in a terminal.
	Interactive bool
}

// command returns a Pulumi call that takes its options from Taito only.
// Pulumi reads any option from PULUMI_OPTION_NAME, so that an inherited
// PULUMI_OPTION_TARGET would change what an update deploys, and
// PULUMI_OPTION_POLICY_PACK which rules it checks: the program does not
// see them, nor a stack or a backend that the caller has selected.
func (stack Stack) command(tagged bool, args ...string) process.Command {
	if !stack.Interactive {
		args = append(args, "--non-interactive")
	}

	command := process.New(stack.Directory, "pulumi").With(args...)
	command.Environment = []string{"PULUMI_BACKEND_URL=" + stack.Backend}
	// These change what a command does as an option would: they skip the
	// confirmation, make a destroy run the program, and go on after an
	// error.
	command.Unset = []string{
		"PULUMI_OPTION_*", "PULUMI_STACK", "PULUMI_BACKEND_URL",
		"PULUMI_SKIP_CONFIRMATIONS", "PULUMI_RUN_PROGRAM", "PULUMI_CONTINUE_ON_ERROR",
	}

	if tagged && stack.ImageTag != "" {
		command.Environment = append(command.Environment, ImageTagVariable+"="+stack.ImageTag)
	} else {
		command.Unset = append(command.Unset, ImageTagVariable)
	}

	return command
}

func (stack Stack) valid() error {
	switch {
	case stack.Name == "":
		return errors.New("a Pulumi command needs a stack")
	case stack.Backend == "":
		return errors.New("a Pulumi command needs a backend")
	}

	return nil
}

// checked returns the options of a preview or an update: the policy
// packs, which it must have, and the settings file.
func (stack Stack) checked() ([]string, error) {
	if err := stack.valid(); err != nil {
		return nil, err
	}

	if len(stack.PolicyPacks) == 0 {
		return nil, errors.New("a Pulumi preview or update needs a policy pack")
	}

	var options []string

	for _, pack := range stack.PolicyPacks {
		// Pulumi splits the value of the option at commas.
		if strings.Contains(pack, ",") {
			return nil, fmt.Errorf(
				"the path of the policy pack %s has a comma, at which Pulumi splits the option: "+
					"move the project to a directory without one",
				pack,
			)
		}

		options = append(options, "--policy-pack", pack)
	}

	return append(options, stack.configFile()...), nil
}

func (stack Stack) configFile() []string {
	if stack.ConfigFile == "" {
		return nil
	}

	return []string{"--config-file", stack.ConfigFile}
}

// Preview shows what an update would change, and checks the policy packs.
func (stack Stack) Preview(options []string) (process.Command, error) {
	checked, err := stack.checked()

	if err != nil {
		return process.Command{}, err
	}

	args := slices.Concat([]string{"preview", "--stack", stack.Name, "--diff"}, checked, options)

	return stack.command(true, args...), nil
}

// Up updates the stack, and checks the policy packs. Without approve
// Pulumi shows its preview and asks.
func (stack Stack) Up(approve bool, options []string) (process.Command, error) {
	checked, err := stack.checked()

	if err != nil {
		return process.Command{}, err
	}

	args := slices.Concat([]string{"up", "--stack", stack.Name}, checked)

	if approve {
		args = append(args, "--yes")
	}

	return stack.command(true, append(args, options...)...), nil
}

// Destroy deletes the resources of the stack, and keeps the stack. It
// does not run the program, so it takes no image tag and checks no
// policy pack, which pulumi destroy has no option for.
func (stack Stack) Destroy(approve bool, options []string) (process.Command, error) {
	if err := stack.valid(); err != nil {
		return process.Command{}, err
	}

	args := append([]string{"destroy", "--stack", stack.Name}, stack.configFile()...)

	if approve {
		args = append(args, "--yes")
	}

	return stack.command(false, append(args, options...)...), nil
}

// Output prints the outputs of the stack. Secret values stay hidden:
// --show-secrets is never passed.
func (stack Stack) Output(options []string) (process.Command, error) {
	if err := stack.valid(); err != nil {
		return process.Command{}, err
	}

	args := append([]string{"stack", "output", "--stack", stack.Name}, options...)

	return stack.command(false, args...), nil
}

// Create creates the stack when it does not exist, with secretsProvider
// to encrypt its secret values: without one Pulumi would use a
// passphrase. It also selects the stack in the workspace of the caller,
// which no command of Taito reads.
func (stack Stack) Create(secretsProvider string) (process.Command, error) {
	if err := stack.valid(); err != nil {
		return process.Command{}, err
	}

	if secretsProvider == "" {
		return process.Command{}, errors.New("a new Pulumi stack needs a secrets provider")
	}

	return stack.command(
		false,
		"stack", "select", "--stack", stack.Name, "--create", "--secrets-provider", secretsProvider,
	), nil
}

// Remove removes the stack, which Pulumi refuses while it has resources.
// The settings file of the stack stays: it may be one that is in Git.
func (stack Stack) Remove() (process.Command, error) {
	if err := stack.valid(); err != nil {
		return process.Command{}, err
	}

	return stack.command(
		false, "stack", "rm", "--stack", stack.Name, "--yes", "--preserve-config",
	), nil
}

// List lists the stacks of the program in the backend, as JSON.
func (stack Stack) List() (process.Command, error) {
	if stack.Backend == "" {
		return process.Command{}, errors.New("a Pulumi command needs a backend")
	}

	return stack.command(false, "stack", "ls", "--output", "json"), nil
}

// Asks returns the action, up or destroy, of the first pulumi command of
// commands that asks for a confirmation, as it has no --yes, or nothing.
func Asks(commands []process.Command) string {
	for _, command := range commands {
		arguments := command.Arguments

		if len(arguments) >= 2 && arguments[0] == "pulumi" &&
			(arguments[1] == "up" || arguments[1] == "destroy") &&
			!slices.Contains(arguments, "--yes") {
			return arguments[1]
		}
	}

	return ""
}

// PolicyPack finds the policy pack name for the program in directory,
// inside root, the project directory. A name that starts with ./ is a
// directory of the project. Any other is an npm package, found as Node.js
// finds one: in the node_modules of directory or of a directory above it,
// up to the root of the file system, as a workspace of a package manager
// may keep it above the project.
func PolicyPack(root, directory, name string) (string, error) {
	if strings.HasPrefix(name, "./") {
		path := filepath.Join(root, name)

		if !isPolicyPack(path) {
			return "", fmt.Errorf(
				"the policy pack %s is not there: %s has no PulumiPolicy.yaml", name, path,
			)
		}

		return path, nil
	}

	for current := directory; ; current = filepath.Dir(current) {
		path := filepath.Join(current, "node_modules", filepath.FromSlash(name))

		if isPolicyPack(path) {
			return path, nil
		}

		if _, err := os.Stat(path); err == nil {
			return "", fmt.Errorf(
				"%s is not a policy pack: it has no PulumiPolicy.yaml; "+
					"build the package or install the dependencies again",
				path,
			)
		}

		if current == filepath.Dir(current) {
			break
		}
	}

	return "", fmt.Errorf(
		"the policy pack %s is not installed: no node_modules/%s in %s or in a directory "+
			"above it. Install the dependencies of the program first, with the package manager "+
			"of the project, such as 'npm ci'",
		name, name, directory,
	)
}

func isPolicyPack(path string) bool {
	info, err := os.Stat(filepath.Join(path, "PulumiPolicy.yaml"))

	return err == nil && info.Mode().IsRegular()
}

var (
	stackConfigDirLine  = regexp.MustCompile(`(?m)^stackConfigDir:[ \t]*["']?([^\s"'#]+)`)
	secretsProviderLine = regexp.MustCompile(`(?m)^secretsprovider:[ \t]*["']?([^\s"'#]+)`)
	encryptionSaltLine  = regexp.MustCompile(`(?m)^encryptionsalt:`)
)

// SettingsFile is where Pulumi looks for the settings file of the stack,
// relative to the directory of the program: Pulumi.NAME.yaml, in the
// stackConfigDir of Pulumi.yaml when the program sets one.
func (stack Stack) SettingsFile() string {
	file := "Pulumi." + stack.Name + ".yaml"
	data, err := os.ReadFile(filepath.Join(stack.Directory, "Pulumi.yaml"))

	if err != nil {
		return file
	}

	if match := stackConfigDirLine.FindSubmatch(data); match != nil {
		return filepath.Join(string(match[1]), file)
	}

	return file
}

// SecretsProvider reads the secrets provider of a stack from its settings
// file: the secretsprovider of the file, or passphrase for a file with an
// encryptionsalt. It returns nothing for a file that names neither or
// cannot be read.
func SecretsProvider(file string) string {
	data, err := os.ReadFile(file)

	if err != nil {
		return ""
	}

	if match := secretsProviderLine.FindSubmatch(data); match != nil {
		return string(match[1])
	}

	if encryptionSaltLine.Match(data) {
		return "passphrase"
	}

	return ""
}

// EncryptionKey names the setting of a settings file that holds the
// encryption key of a stack with secretsProvider: the salt of a
// passphrase, or the key that a cloud provider encrypted.
func EncryptionKey(secretsProvider string) string {
	if secretsProvider == "passphrase" {
		return "encryptionsalt"
	}

	return "encryptedkey"
}

// HasSetting tells whether the settings file data has the top-level
// setting name.
func HasSetting(data []byte, name string) bool {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(name) + `:[ \t]*\S`).Match(data)
}
