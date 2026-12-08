#!/bin/bash

function taito::expose_db_user_credentials () {
  local print_creds=${1:-false}

  database_app_username="${database_app_username:-${database_name}_app}"
  find_secret_name="db.${database_name}.app"
  # TODO remove if
  if [[ ${taito_version:-} -ge "1" ]]; then
    find_secret_name="${database_app_secret:-${database_name}-db-app.password}"
  fi
  taito::expose_secret_by_name "${find_secret_name}"
  database_app_password="${secret_value}"
  database_app_password_changed="${secret_changed}"

  database_build_username="${database_mgr_username:-${database_name}}"
  find_secret_name="db.${database_name}.build"
  # TODO remove if
  if [[ ${taito_version:-} -ge "1" ]]; then
    find_secret_name="${database_mgr_secret:-${database_name}-db-mgr.password}"
  fi
  taito::expose_secret_by_name "${find_secret_name}"
  database_build_password="${secret_value}"
  database_build_password_changed="${secret_changed}"

  if [[ ${database_viewer_username} ]] && [[ ${database_viewer_secret:-} ]]; then
    database_viewer_username="${database_viewer_username}"
    find_secret_name="${database_viewer_secret}"
    taito::expose_secret_by_name "${find_secret_name}"
    database_viewer_password="${secret_value}"
    database_viewer_password_changed="${secret_changed}"
  fi

  if [[ ${database_default_username} ]] && [[ ${database_default_secret:-} ]]; then
    database_default_username="${database_default_username}"
    find_secret_name="${database_default_secret}"
    taito::expose_secret_by_name "${find_secret_name}"
    database_default_password="${secret_value}"
    # database_default_password_changed="${secret_changed}"
  fi

  if [[ ${taito_target_env} != "local" ]] && \
     [[ ! $database_app_password ]] && \
     [[ ! $database_build_password ]] && \
     [[ ! $database_viewer_password ]] && \
     [[ ! $database_default_password ]] && \
     [[ ${taito_quiet:-} != true ]] && \
     [[ ${print_creds:-} != true ]]; then
    echo -e "${NOTEs}" > /dev/stderr
    echo "WARNING: Failed to determine database passwords. If you have not been" > /dev/stderr
    echo "authenticated, run taito 'auth:${taito_target_env}' and try again." > /dev/stderr
    echo -e "${NOTEe}" > /dev/stderr
  fi

  if [[ ${print_creds:-} == true ]]; then
    echo "app_username=${database_app_username}"
    echo "app_password=${database_app_password}"
    echo "app_password_changed=${database_app_password_changed}"
    echo "mgr_username=${database_build_username}"
    echo "mgr_password=${database_build_password}"
    echo "mgr_password_changed=${database_build_password_changed}"
    echo "viewer_username=${database_viewer_username}"
    echo "viewer_password=${database_viewer_password}"
    echo "viewer_password_changed=${database_viewer_password_changed}"
    echo "default_username=${database_default_username}"
    echo "default_password=${database_default_password}"
    # echo "default_password_changed=${database_default_password_changed}"
  fi
}
export -f taito::expose_db_user_credentials

function taito::get_secret_value_format () {
  if [[ $1 == "random"* ]] ||
     [[ $1 == "manual"* ]] ||
     [[ $1 == "provided" ]] ||
     [[ ! $1 ]]
  then
    echo "literal"
  else
    echo "file"
  fi
}
export -f taito::get_secret_value_format

# Reads secret info to environment variables. The secret in question is
# determined by the given ${secret_index}"
function taito::expose_secret_by_index () {
  local secret_index=${1}

  # TODO: refactor
  secret_namespace_var="secret_namespace_${secret_index}"
  secret_namespace=${!secret_namespace_var}

  secret_name_var="secret_name_${secret_index}"
  secret_name=${!secret_name_var}

  secret_value_var="secret_value_${secret_index}"
  secret_value=${!secret_value_var}
  secret_value_var2="secret_value_${secret_name//[-.]/_}"

  secret_default_value_var="default_secret_value_${secret_index}"
  secret_default_value=${!secret_default_value_var}

  secret_method_var="secret_method_${secret_index}"
  secret_method=${!secret_method_var}
  secret_method_var2="secret_method_${secret_name//[-.]/_}"

  secret_orig_method_var="secret_orig_method_${secret_index}"
  secret_orig_method=${!secret_orig_method_var}
  secret_orig_method_var2="secret_orig_method_${secret_name//[-.]/_}"
  secret_orig_method=${secret_orig_method:-$secret_method}

  secret_value_format=$(taito::get_secret_value_format "${secret_method}")
  if [[ ${secret_value_format} == "file" ]]; then
    # if [[ ${secret_value} == "secret_file:"* ]]; then
    secret_filename=${secret_value#secret_file:}
  else
    secret_filename=""
  fi

  secret_changed_var="secret_changed_${secret_index}"
  secret_changed=${!secret_changed_var}

  if [[ ${secret_orig_method} == *"/"* ]]; then
    secret_source_namespace="${secret_orig_method##*/}"
  else
    secret_source_namespace="${secret_namespace}"
  fi
}
export -f taito::expose_secret_by_index

function taito::expose_secret_by_name () {
  local find_secret_name=${1}
  local print_creds=${2:-false}

  local found_index=-1
  local secret_index=0
  local secret_names=(${taito_secret_names})
  for secret_name in "${secret_names[@]}"
  do
    taito::expose_secret_by_index ${secret_index}
    if [[ ${secret_name} == "${find_secret_name}" ]]; then
      found_index=${secret_index}
      break
    fi
    secret_index=$((${secret_index}+1))
  done

  secret_index=${found_index/-1/notfound}
  taito::expose_secret_by_index ${secret_index}

  if [[ ${print_creds} == true ]]; then
    echo "TODO print secret details"
  fi
}
export -f taito::expose_secret_by_name

function taito::print_secret_values () {
  local save_to_disk=$1
  local show_files=$2
  local secret_filter=$3
  if [[ ${taito_go_runtime_path:-} ]]; then
    if [[ ${save_to_disk} == "true" ]]; then
      "${taito_go_runtime_path}" __taito_go_provider secret-environment "${taito_project_path:?}" "${secret_filter}"
    else
      "${taito_go_runtime_path}" __taito_go_provider secret "${show_files}" "${secret_filter}"
    fi
    return "$?"
  fi
  local taito_secrets_path="${taito_project_path:?}/tmp/secrets/taito-secrets"

  if [[ ${save_to_disk} == "true" ]]; then
    rm -f "${taito_secrets_path}" &> /dev/null || :
    mkdir -p "${taito_project_path}/tmp/secrets"
  fi

  secret_index=0
  secret_names=(${taito_secret_names})
  for secret_name in "${secret_names[@]}"
  do
    if [[ ${secret_filter} ]] && [[ ${secret_name} != *"${secret_filter}"* ]]; then
      secret_index=$((${secret_index}+1))
      continue
    fi
    taito::expose_secret_by_index ${secret_index}

    if [[ ${save_to_disk} == "true" ]]; then
      if [[ ${secret_value} ]]; then
        # TODO: rewrite secret handling in python to avoid hacky value passing and escaping
        secret_value_escaped=$(printf "%s" "$secret_value" | sed "s/'/'\\\\''/g")
        echo "export ${secret_value_var}='${secret_value_escaped}'; " >> "${taito_secrets_path}"
      fi
    elif [[ ${secret_value} ]]; then
      if [[ ${taito_quiet} != "true" ]]; then
        echo "Secret ${secret_name}:"
      fi
      if [[ ${secret_method} == "htpasswd-plain"* ]]; then
        # Show base64 decoded value
        echo "${secret_value}" | base64 --decode | sed 's/{PLAIN}//'
      elif [[ ${secret_value_format} == "file" ]] && [[ ${show_files} == "true" ]]; then
        # Show base64 decoded value
        echo "${secret_value}" | base64 --decode
      elif [[ ${secret_value_format} == "file" ]] && [[ ${secret_value} ]]; then
        echo "FILE"
      else
        echo "${secret_value}"
      fi
      if [[ ${taito_quiet} != "true" ]]; then
        echo
      fi
    fi
    secret_index=$((${secret_index}+1))
  done
}
export -f taito::print_secret_values

function taito::print_random_string () {
  if [[ ${taito_go_runtime_path:-} ]]; then
    "${taito_go_runtime_path}" __taito_go_provider generate string "${1:-40}"
    return
  fi
  local length=$((${1:-40} - 1))
  p=$(pwgen -sB "${length}" 1)
  s=$(printf '%s' '!@#$%^&*_-+=' | fold -w1 | shuf -n1)
  i=$(shuf -i "0-${length}" -n 1)
  printf '%s%s%s\n' "${p:0:i}" "$s" "${p:i}"
}
export -f taito::print_random_string

function taito::print_random_words () {
  if [[ ${taito_go_runtime_path:-} ]]; then
    "${taito_go_runtime_path}" __taito_go_provider generate words "${1:-6}"
    return
  fi
  local num_of_words=$1
  xkcdpass -n "${num_of_words:-6}" -d "-"
}
export -f taito::print_random_words

function taito::print_random_uuid () {
  if [[ ${taito_go_runtime_path:-} ]]; then
    "${taito_go_runtime_path}" __taito_go_provider generate uuid
    return
  fi
  uuidgen
}
export -f taito::print_random_uuid

function taito::print_jwt_decoded () {
  jq -R 'split(".") |.[0:2] | map(@base64d) | map(fromjson)' <<< $1
}
export -f taito::print_jwt_decoded

# Exports secrets with the getter function of an extension plugin. The built-in
# secret plugins run in Go.
function taito::export_secrets () {
  : "${taito_project_path:?}"
  : "${taito_env:?}"
  local get_secret_func=$1
  local save_to_disk=$2
  local filter=$3
  local assignments=()
  local file
  set +x

  if [[ ${save_to_disk} == "true" ]]; then
    mkdir -p -m 700 "${taito_tmp_secrets_dir:?}"
  fi

  # Get secret values
  local secret_index=0
  local secret_names=(${taito_secret_names})
  for secret_name in "${secret_names[@]}"
  do
    taito::expose_secret_by_index ${secret_index}

    if [[ ${filter} ]] && [[ ${secret_name} != *"${filter}"* ]]; then
      secret_index=$((${secret_index}+1))
      continue
    fi

    echo "Exporting secret ${secret_name}" > "${taito_vout:-}"

    local real_method="${secret_orig_method:-$secret_method}"
    if [[ ${real_method} == "copy/"* ]] || [[ ${real_method} == "read/"* ]]; then
      real_method=$(
        "${get_secret_func}" \
          "${taito_zone:-}" \
          "${secret_source_namespace}" \
          "${secret_name}.METHOD" \
          "manual"
      ) || return "$?"
    fi

    if [[ ! ${real_method} ]]; then
      real_method="manual"
      if [[ ${secret_name} == *".key" ]] ||
         [[ ${secret_name} == *".cert" ]] ||
         [[ ${secret_name} == *".ca" ]]; then
        real_method="file"
      fi
      echo "WARNING: Secret method not set for ${secret_name}. Using '${real_method}' as method." 1>&2
      echo 1>&2
    fi

    echo "Secret details: ${taito_zone:-} ${secret_source_namespace} ${secret_name} ${real_method}" > "${taito_vout:-}"

    local secret_value
    secret_value=$(
      "${get_secret_func}" \
        "${taito_zone:-}" \
        "${secret_source_namespace}" \
        "${secret_name}" \
        "${real_method}"
    ) || return "$?"

    if [[ -z "${secret_value}" ]]; then
      echo "Secret value not found" > "${taito_vout:-}"
    else
      echo "Secret value found" > "${taito_vout:-}"

      local secret_value_format
      secret_value_format=$(taito::get_secret_value_format "${real_method}")

      if [[ ${save_to_disk} == "true" ]]; then
        file="${taito_tmp_secrets_dir}/${secret_name}"

        if [[ ${taito_mode:-} == "ci" ]]; then
          echo "Saving secret to ${file}"
        else
          echo "Saving secret to ${file}" > "${taito_vout}"
        fi
        if [[ ${taito_go_runtime_path:-} ]]; then
          printf '%s' "${secret_value}" |
            "${taito_go_runtime_path}" __taito_go_provider secret-file \
              "${taito_tmp_secrets_dir}" "${secret_name}" "${secret_value_format}" || return "$?"
        elif [[ ${secret_value_format} == "file" ]]; then
          printf '%s' "${secret_value}" | base64 --decode > "${file}" || return "$?"
        else
          printf '%s' "${secret_value}" > "${file}" || return "$?"
        fi
        if [[ ${secret_value_format} == "file" ]]; then
          secret_value="secret_file:${file}"
        fi
        chmod 600 "${file}"

        # Give permissions for taito user to the file
        if [[ "$(whoami)" == "root" ]]; then
          chown taito:root "${file}" > /dev/null
        fi
      fi

      assignments+=(
        "${secret_value_var}=${secret_value}" "${secret_value_var2}=${secret_value}"
        "${secret_method_var}=${real_method}" "${secret_method_var2}=${real_method}"
        "${secret_orig_method_var}=${secret_method}" "${secret_orig_method_var2}=${secret_method}"
      )
    fi

    secret_index=$((${secret_index}+1))
  done

  if [[ ${#assignments[@]} -gt 0 ]]; then
    export "${assignments[@]}"
  fi
}
export -f taito::export_secrets

