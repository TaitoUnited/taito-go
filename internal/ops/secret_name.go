package ops

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/TaitoUnited/taito-go/internal/cliname"
	"github.com/TaitoUnited/taito-go/internal/project"
)

// SecretName returns the name of the configured secret that a person means
// with name: the secret of that name, or else the only one whose name is
// name with a .PROPERTY part after it, such as api-key.secret for api-key.
// It never picks one of several, because the command may write or delete
// the secret, and lists them instead. For an unknown name it lists the
// secrets whose names contain it.
func SecretName(config project.Effective, name string) (string, error) {
	if _, found := config.Secrets[name]; found {
		return name, nil
	}

	var matches, near []string

	for _, alias := range slices.Sorted(maps.Keys(config.Secrets)) {
		if dot := strings.LastIndex(alias, "."); dot > 0 && alias[:dot] == name {
			matches = append(matches, alias)
		}

		if name != "" && strings.Contains(strings.ToLower(alias), strings.ToLower(name)) {
			near = append(near, alias)
		}
	}

	switch {
	case len(matches) == 1:
		return matches[0], nil
	case len(matches) > 1:
		return "", fmt.Errorf(
			"%q is short for several secrets: %s; give the whole name",
			name,
			strings.Join(matches, ", "),
		)
	}

	err := fmt.Errorf("configure secret target %q in %s", name, config.Path)

	if len(near) > 0 {
		return "", fmt.Errorf(
			"%w; secrets with %q in the name: %s",
			err,
			name,
			strings.Join(near, ", "),
		)
	}

	return "", fmt.Errorf("%w: %s", err, undeclaredSecret(name))
}

// undeclaredSecret tells what to do about a secret name that is not under
// secrets: the command that declares it and sets its value.
func undeclaredSecret(name string) string {
	return fmt.Sprintf(
		"it is not under secrets; declare it and set its value with '%s secret add %s'",
		cliname.Command,
		name,
	)
}

// SecretNames is SecretName for several names. It returns the secrets in
// order, each once.
func SecretNames(config project.Effective, names []string) ([]string, error) {
	aliases := make([]string, len(names))

	for i, name := range names {
		alias, err := SecretName(config, name)

		if err != nil {
			return nil, err
		}

		aliases[i] = alias
	}

	slices.Sort(aliases)

	return slices.Compact(aliases), nil
}

// CheckWriteSecret fails like WriteSecret would before it stores a value,
// as far as Taito can tell without calling the provider: a secret that the
// command may not write, a store without its settings, or, without create,
// a missing file. A command calls it before it asks for the value.
func (providers Providers) CheckWriteSecret(
	config project.Effective,
	alias string,
	create bool,
) error {
	ref, err := secretRef(config, alias, "write it")

	if err != nil {
		return err
	}

	if ref.File != nil {
		_, err = writableSecretFile(config, alias, ref.File, create)
	} else {
		_, err = providers.SecretCommand(config, alias, true)
	}

	return err
}
