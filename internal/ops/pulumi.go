package ops

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/process"
	"github.com/TaitoUnited/taito-go/internal/project"
	"github.com/TaitoUnited/taito-go/internal/pulumi"
)

// PulumiOptions are the options of a run of a Pulumi program.
type PulumiOptions struct {
	// ImageTag is what the program reads as TAITO_IMAGE_TAG in a preview
	// and an update.
	ImageTag string
	// Approve passes --yes to pulumi up and destroy, so that Pulumi does
	// not ask for the confirmation that the caller has given already.
	Approve bool
	// Interactive tells that a person can answer Pulumi in a terminal;
	// without it the commands get --non-interactive.
	Interactive bool
	// Extra are options of Pulumi for this run only, after those of the
	// program, such as --exclude.
	Extra []string
}

// PulumiStack is the stack of the program alias for the environment of
// config, and the program itself.
func PulumiStack(
	config project.Effective,
	alias string,
	options PulumiOptions,
) (pulumi.Stack, project.PulumiProgram, error) {
	stack, program, err := pulumiStack(config, alias, options)

	if err != nil || program.ConfigFile == "" {
		return stack, program, err
	}

	if _, err := os.Stat(filepath.Join(stack.Directory, program.ConfigFile)); err != nil {
		return pulumi.Stack{}, program, fmt.Errorf(
			"Pulumi program %q: the configFile %s is not in %s",
			alias, program.ConfigFile, stack.Directory,
		)
	}

	return stack, program, nil
}

// pulumiStack is PulumiStack for a command that reads no settings file,
// so that it does not need the configFile of the program.
func pulumiStack(
	config project.Effective,
	alias string,
	options PulumiOptions,
) (pulumi.Stack, project.PulumiProgram, error) {
	program, ok := config.Deployments.Pulumi[alias]

	if !ok {
		configured := ""

		if names := slices.Sorted(maps.Keys(config.Deployments.Pulumi)); len(names) > 0 {
			configured = " (configured: " + strings.Join(names, ", ") + ")"
		}

		return pulumi.Stack{}, program, fmt.Errorf(
			"configure Pulumi program %q in %s%s", alias, config.Path, configured,
		)
	}

	name := cmp.Or(program.Stack, config.Environment)
	setting := fmt.Sprintf("deployments.pulumi.%s", alias)

	if config.Environment != "" {
		setting = fmt.Sprintf("environments.%s.%s", config.Environment, setting)
	}

	switch {
	case name == "":
		return pulumi.Stack{}, program, fmt.Errorf(
			"Pulumi program %q has no stack: run the command with --env, or set %s.stack",
			alias, setting,
		)
	case program.Backend == "":
		// Without it Pulumi would use the backend that the person logged
		// in to last, which may be that of another environment.
		return pulumi.Stack{}, program, fmt.Errorf(
			"Pulumi program %q has no backend for %s: set %s.backend in %s, "+
				"such as gs://acme-dev-pulumi-state",
			alias, name, setting, config.Path,
		)
	}

	directory := filepath.Join(config.Directory, program.Directory)

	if info, err := os.Stat(filepath.Join(directory, "Pulumi.yaml")); err != nil || info.IsDir() {
		return pulumi.Stack{}, program, fmt.Errorf(
			"Pulumi program %q: %s has no Pulumi.yaml", alias, directory,
		)
	}

	return pulumi.Stack{
		Directory:   directory,
		Name:        name,
		Backend:     program.Backend,
		ConfigFile:  program.ConfigFile,
		ImageTag:    options.ImageTag,
		Interactive: options.Interactive,
	}, program, nil
}

// Pulumi plans an operation for a configured program: up, preview,
// destroy or output. A preview and an update always check the policy
// packs of the program, and fail when one is not installed.
func Pulumi(
	config project.Effective,
	alias, operation string,
	options PulumiOptions,
) ([]process.Command, error) {
	switch operation {
	case "up", "preview", "destroy", "output":
	default:
		return nil, fmt.Errorf("unknown Pulumi program action %q", operation)
	}

	if err := project.PulumiOptions(operation, options.Extra); err != nil {
		return nil, fmt.Errorf("Pulumi program %q: %w", alias, err)
	}

	stack, program, err := PulumiStack(config, alias, options)

	if err != nil {
		return nil, err
	}

	fail := func(err error) ([]process.Command, error) {
		return nil, fmt.Errorf("Pulumi program %q: %w", alias, err)
	}

	if operation == "up" || operation == "preview" {
		for _, name := range program.Packs() {
			pack, err := pulumi.PolicyPack(config.Directory, stack.Directory, name)

			if err != nil {
				return fail(err)
			}

			stack.PolicyPacks = append(stack.PolicyPacks, pack)
		}
	}

	var commands []process.Command

	// A destroy that only previews changes nothing, and one of a part of
	// the stack leaves resources, with which Pulumi removes no stack.
	destroyOptions := slices.Concat(program.DestroyOptions, options.Extra)
	previews := project.PulumiOptionsHave(destroyOptions, "preview-only")
	partial := previews || project.PulumiOptionsHave(
		destroyOptions, "target", "t", "exclude", "x", "exclude-protected",
	)

	// A stack that Taito creates exists before an update, and before a
	// destroy, which then has a stack to remove also when nothing was
	// deployed. A preview changes nothing, so it creates none.
	if program.CreateStack && (operation == "up" || operation == "destroy" && !previews) {
		create, err := pulumiCreate(stack, program)

		if err != nil {
			return fail(err)
		}

		commands = append(commands, create)
	}

	var command process.Command

	switch operation {
	case "up":
		command, err = stack.Up(options.Approve, slices.Concat(program.UpOptions, options.Extra))
	case "preview":
		command, err = stack.Preview(slices.Concat(program.PreviewOptions, options.Extra))
	case "destroy":
		command, err = stack.Destroy(options.Approve, destroyOptions)
	case "output":
		command, err = stack.Output(options.Extra)
	}

	if err != nil {
		return fail(err)
	}

	commands = append(commands, command)

	if program.CreateStack && operation == "destroy" && !partial {
		remove, err := stack.Remove()

		if err != nil {
			return fail(err)
		}

		commands = append(commands, remove)
	}

	return commands, nil
}

// pulumiCreate returns the command that creates the stack when it does
// not exist. The stack needs a settings file with an encryption key: its
// own, or the configFile. Without one Pulumi would make a key and write
// it to a file that the next checkout does not have, and the stack could
// not be read again. The secrets provider is that of the file. With a
// configFile, the stack is created with a copy of that file as its own
// settings file, which exists only while the command runs: the stack then
// has the encryption key of the file, and Pulumi leaves no file of the
// new stack behind.
func pulumiCreate(stack pulumi.Stack, program project.PulumiProgram) (process.Command, error) {
	own := stack.SettingsFile()
	settings := filepath.Join(stack.Directory, cmp.Or(program.ConfigFile, own))
	data, err := os.ReadFile(settings)

	if err != nil {
		return process.Command{}, fmt.Errorf(
			"createStack needs a settings file with an encryption key for the stack %s, and %s "+
				"is not there: set configFile to the file of a stack that shares its key, such "+
				"as Pulumi.dev.yaml",
			stack.Name, settings,
		)
	}

	inFile := pulumi.SecretsProvider(settings)
	provider := cmp.Or(program.SecretsProvider, inFile)

	switch {
	case provider == "":
		return process.Command{}, fmt.Errorf(
			"createStack needs a secrets provider for the stack %s: set secretsProvider, or "+
				"secretsprovider in %s",
			stack.Name, settings,
		)
	// Pulumi makes a new key for a provider that is not the one of the
	// file.
	case inFile != "" && inFile != provider:
		return process.Command{}, fmt.Errorf(
			"the secretsProvider %s is not the secretsprovider %s of %s, so the stack %s would "+
				"not share its encryption key: leave secretsProvider out",
			provider, inFile, settings, stack.Name,
		)
	}

	// Without its key, Pulumi would make a new one for the stack and
	// write it to the file, and the next command would write another.
	if key := pulumi.EncryptionKey(provider); !pulumi.HasSetting(data, key) {
		return process.Command{}, fmt.Errorf(
			"the settings file %s has no %s, so the stack %s would not share its encryption "+
				"key: create the stack of that file first, with 'pulumi stack init "+
				"--secrets-provider ...' and the backend of the environment, and commit the file "+
				"that it writes",
			settings, key, stack.Name,
		)
	}

	command, err := stack.Create(provider)

	if err != nil || program.ConfigFile == "" || filepath.Clean(program.ConfigFile) == own {
		return command, err
	}

	command.Files = []process.File{{
		Path:      filepath.Join(stack.Directory, own),
		Data:      data,
		Sources:   []string{settings},
		Exclusive: true,
		Discard:   true,
	}}

	return command, nil
}

// PulumiAsks returns the action, up or destroy, of the first pulumi
// command of commands that asks for a confirmation, or nothing.
func PulumiAsks(commands []process.Command) string { return pulumi.Asks(commands) }

// PulumiList lists the stacks of the program alias in the backend of the
// environment of config, as JSON, and returns the name of its own stack.
func PulumiList(config project.Effective, alias string) (process.Command, string, error) {
	stack, _, err := pulumiStack(config, alias, PulumiOptions{})

	if err != nil {
		return process.Command{}, "", err
	}

	command, err := stack.List()

	return command, stack.Name, err
}

// PulumiRemove removes the stack of the program alias, which Pulumi
// refuses while the stack has resources, and keeps its settings file.
func PulumiRemove(config project.Effective, alias string) (process.Command, error) {
	stack, _, err := pulumiStack(config, alias, PulumiOptions{})

	if err != nil {
		return process.Command{}, err
	}

	return stack.Remove()
}

// PulumiComesAndGoes tells whether the stack of the program alias comes
// and goes with the environment of config: Taito creates it, or the
// destroy workflow of the environment destroys it.
func PulumiComesAndGoes(config project.Effective, alias string) bool {
	if config.Deployments.Pulumi[alias].CreateStack {
		return true
	}

	workflow := config.Deployments.Workflows[config.Deployments.Lifecycle["destroy"]]

	return slices.ContainsFunc(workflow, func(step project.DeploymentStep) bool {
		return step.Pulumi == alias && step.Action == "destroy"
	})
}

// PulumiPreviewNote is what to tell before a preview of the program
// alias, or nothing: a preview changes nothing, so it does not create the
// stack that createStack makes, and Pulumi fails until the stack exists.
func PulumiPreviewNote(config project.Effective, alias string) string {
	program := config.Deployments.Pulumi[alias]

	if !program.CreateStack {
		return ""
	}

	return fmt.Sprintf(
		"A preview creates no stack: if Pulumi finds no stack named %s, the environment has "+
			"not been deployed yet, and its first deployment creates the stack.",
		cmp.Or(program.Stack, config.Environment),
	)
}
