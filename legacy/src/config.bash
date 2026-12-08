#!/bin/bash -e
# Reads the Bash configuration of a compatibility command for the Go runtime
# (internal/bridge/runtime.go) and writes the resulting environment, as
# NUL-terminated NAME=VALUE entries, to the file named by $2.
#
# Stages:
#   config   user, organization and project configuration
#   targets  database and storage settings of the selected target, and
#            CI/CD secrets

stage=${1:?}
snapshot=${2:?}

# shellcheck source=../lib/bash/all.bash
. "${taito_lib_path:?}/bash/all.bash"
# shellcheck source=core.bash
. "${taito_src_path:?}/core.bash"

case ${stage} in
  config)
    taito::core::export_user_config "${taito_env}"
    taito::core::export_project_config "${taito_env}" "${TAITO_GO_CHAIN_PLANNER:-}"

    if [[ ${taito_target_env} == "local" ]] && [[ ${taito_type} ]]; then
      taito_target_env="${taito_type}"
      taito_env="${taito_type}"
    fi

    # TODO: remove (for backwards compatibility)
    if [[ ${link_urls} == *"project=gcloud-temp1"* ]]; then
      export link_urls
      link_urls=$(echo "${link_urls}" | sed "s|container%2Fcluster_name%2F$kubernetes_name%2Fnamespace_id%2F$taito_namespace|k8s_container%2Fcluster_name%2F$kubernetes_name%2Fnamespace_name%2F$taito_namespace|g")
      link_urls=$(echo "${link_urls}" | sed "s|app.google.stackdriver.com/uptime?project=$taito_zone&f.search=$taito_project|console.cloud.google.com/monitoring/uptime?project=$taito_zone|g")
    fi

    # For Azure
    export taito_zone_short=${taito_zone//-/}

    # Output formatting
    export H1s="${taito_style_h1_s:-\\x1B[92m\\x1B[1m[}"  # Heading 1 start: Light green, bold
    export H1e="${taito_style_h1_e:-]\\x1B[0m}"           # Heading 1 end
    export H1Ps="${taito_style_h1_s:-\\x1B[95m\\x1B[1m}"  # Heading 1 prefix start: Light green, bold
    export H1Pe="${taito_style_h1_e:-\\x1B[0m}"           # Heading 1 prefix end
    export H2s="${taito_style_h2_s:-\\x1B[95m[}"          # Heading 2 start: Light magenta
    export H2e="${taito_style_h2_e:-]\\x1B[0m}"           # Heading 2 end
    export NOTEs="${taito_style_note_s:-\\x1B[95m}"       # Note start: Ligth blue background
    export NOTEe="${taito_style_note_e:-\\x1B[0m}"        # Note end

    # Concatenate all secrets
    if [[ ${taito_env} == "local" ]]; then
      export taito_secrets="${taito_secrets} ${taito_local_secrets:-}"
    else
      export taito_secrets="${taito_secrets} ${taito_remote_secrets:-}"
    fi

    branch="${taito_env}"
    if [[ ${branch} == "prod" ]]; then
      branch="master"
    elif [[ ${branch} == "local" ]]; then
      branch=""
    fi
    export taito_branch="${branch}"
    ;;
  targets)
    taito::export_database_config
    taito::export_storage_config
    if [[ -f "${taito_project_path:?}/tmp/secrets/taito-secrets" ]]; then
      # Taito secrets for CI/CD
      # shellcheck disable=SC1091
      . "${taito_project_path:?}/tmp/secrets/taito-secrets"
    fi
    ;;
  *)
    echo "ERROR: Unknown configuration stage '${stage}'." >&2
    exit 2
    ;;
esac

env -0 > "${snapshot}"
