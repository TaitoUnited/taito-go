package ops

import (
	"maps"
	"os"
	"slices"
	"strconv"

	"github.com/TaitoUnited/taito-go/internal/project"
)

// ComposeVariables are the variables that the compose commands add to the
// environment of Docker Compose, which interpolates the Compose files with
// them on every command.
type ComposeVariables struct {
	// Shown are the variables that the command computes, such as
	// taito_env. Plans print them.
	Shown []string
	// Inherited are the settings of taito.yaml. Plans leave their values
	// out: legacy.variables may hold a local default password.
	Inherited []string
}

// LegacyComposeVariables returns the variables that Taito CLI 1.x gave Docker
// Compose, for a taito.yaml with a legacy section: the settings that the
// compatibility runtime exports for the environment (legacy.variables and the
// typed sections under their 1.x names), and taito_env, taito_target_env,
// the host user and dockerfile, which 1.x computed. Without a legacy section
// it returns none. environments are those that taito.yaml defines.
//
// The variables are those of the environment that the command resolved,
// local without --env, as in the compatibility runtime.
func LegacyComposeVariables(config project.Effective, environments []string) (ComposeVariables, error) {
	if config.Legacy == nil {
		return ComposeVariables{}, nil
	}

	settings, err := config.BashVariables(environments)

	if err != nil {
		return ComposeVariables{}, err
	}

	var variables ComposeVariables

	for _, name := range slices.Sorted(maps.Keys(settings)) {
		variables.Inherited = append(variables.Inherited, name+"="+settings[name])
	}

	// The docker-compose plugin of 1.x set dockerfile for start, and
	// Dockerfile.build with --prod, which the compose commands do not have.
	// Compose interpolates it on every command. legacy.variables cannot set
	// it: the name has no underscore.
	variables.Shown = []string{"taito_env=" + config.Environment, "taito_target_env=" + config.Environment, "dockerfile=Dockerfile"}

	// The 1.x launcher exported the host user, which Compose files pass to
	// builds as USER_UID. Windows has no user IDs.
	if uid, gid := os.Getuid(), os.Getgid(); uid >= 0 && gid >= 0 {
		variables.Shown = append(variables.Shown,
			"taito_host_user="+strconv.Itoa(uid)+":"+strconv.Itoa(gid),
			"taito_host_user_uid="+strconv.Itoa(uid),
			"taito_host_user_gid="+strconv.Itoa(gid),
		)
	}

	return variables, nil
}
