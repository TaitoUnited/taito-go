#!/bin/bash

function taito::expose_ssh_opts () {
  ssh_opts=""
  if [[ -f "${HOME}/.ssh/config.taito" ]]; then
    ssh_opts="-F${HOME}/.ssh/config.taito"
  fi
}
export -f taito::expose_ssh_opts

function taito::select_item () {
  local title="${1}"
  local question="${2}"
  local items=("${3}")
  item_id="${4}"
  local allow_skip="${5}"

  local name
  local id
  local skip=false
  while [[ ${skip} == false ]] && [[ ! "${item_id}" ]] && [[ ${items[*]} ]]; do
    echo "${title}"
    for item in ${items[@]}; do echo "- ${item%:*}"; done
    echo
    if [[ ${allow_skip} == "true" ]]; then
      echo "You can enter hyphen(-) to skip."
    fi
    echo "${question}"
    read -r selected_name
    for item in ${items[@]}; do
      name=${item%:*}
      id=${item##*:}
      if [[ ${name} == ${selected_name} ]]; then
        item_id="${id}"
      fi
    done
    if [[ ${selected_name} == "-" ]] && [[ ${allow_skip} == "true" ]]; then
      skip=true
    fi
  done
}
export -f taito::select_item

function taito::show_db_credentials () {
  taito::expose_db_user_credentials
  echo "- Choose username and password from the following:"
  if [[ ${database_viewer_username:-} ]] && [[ ${database_viewer_password:-} ]]; then
    echo "  - Viewer: ${database_viewer_username} / ${database_viewer_password}"
  fi
  if [[ ${database_app_username:-} ]] && [[ ${database_app_password:-} ]]; then
    echo "  - Application: ${database_app_username} / ${database_app_password}"
  fi
  if [[ ${database_mgr_username:-} ]] && [[ ${database_build_password:-} ]]; then
    echo "  - Manager: ${database_mgr_username} / ${database_build_password}"
  fi
  if [[ $taito_env != "local" ]]; then
    echo "  - Your personal database username and password (if you have one)"
  fi
}
export -f taito::show_db_credentials

function taito::print_variable () {
  name=$1
  determine_suffix=$2
  suffix=$3

  if [[ ! ${suffix} ]] && \
     [[ ${determine_suffix} == "true" ]] && \
     [[ " prod canary stag " == *" ${taito_target_env%%-*} "* ]]; then
    suffix="_prod"
  fi

  env_var_name="${name}${suffix}"
  echo "${!env_var_name}"
}
export -f taito::print_variable
