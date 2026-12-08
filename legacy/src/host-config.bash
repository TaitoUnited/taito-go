#!/bin/bash -e
# Reads the host-side Bash configuration of a compatibility command for the
# Go launcher (internal/bridge/host.go) and writes the resulting environment,
# as NUL-terminated NAME=VALUE entries, to the file named by $2.
#
# Stages:
#   user     user and organization configuration, and the project settings
#            that select the environment of an addressed command
#   project  project configuration read with the taito-go binary named by $3,
#            and the database settings of the target named by $4 when a
#            remote database proxy is requested

stage=${1:?}
snapshot=${2:?}

# shellcheck source=../lib/bash/host.bash
. "${taito_lib_path:?}/bash/host.bash"
# shellcheck source=core.bash
. "${taito_src_path:?}/core.bash"

case ${stage} in
  user)
    taito::core::export_user_config "${taito_env}"
    if [[ ${taito_command} == *":"* && ${taito_command} != *":" ]]; then
      set -a
      if [[ -f taito-project-config.sh ]]; then
        # shellcheck disable=SC1091
        . taito-project-config.sh
      elif [[ -f taito-env-all-config.sh ]]; then
        # shellcheck disable=SC1091
        . taito-env-all-config.sh
      fi
      set +a
    fi
    ;;
  project)
    taito::core::export_project_config "${taito_env}" "${3:?}"
    if [[ ${taito_target_env} == "local" && ${taito_type:-} ]]; then
      export taito_target_env="${taito_type}" taito_env="${taito_type}"
    fi
    if [[ ${4+set} && ${taito_target_env} != "local" ]]; then
      taito::export_database_config "$4"
    fi
    ;;
  *)
    echo "ERROR: Unknown configuration stage '${stage}'." >&2
    exit 2
    ;;
esac

env -0 > "${snapshot}"
