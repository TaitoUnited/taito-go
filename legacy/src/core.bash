#!/usr/bin/env bash
# NOTE: This bash script is run also directly on host.

function taito::core::ci_enabled () {
  local enabled_phases=$1
  local phase=$2
  local default_value=$3
  if [[ ${enabled_phases} ]] &&
     [[ ${enabled_phases} != *[Pp][Hh][Aa][Ss][Ee][Ss]* ]] &&  # Azure DevOps workaround
     [[ " ${enabled_phases} " != *"${phase}"* ]]
  then
    echo "false"
  else
    echo "${default_value:-true}"
  fi
}

function taito::core::export_project_config () {
  export taito_env="${1:-$taito_env}"
  export taito_target_env="${taito_target_env:-$taito_env}"

  local source=bash assignment fields=()
  if [[ ${2:-} && -f "${taito_project_path}/taito.yaml" ]]; then
    while IFS= read -r -d '' assignment; do
      fields+=("${assignment}")
    done < <("$2" __taito_go_env "${taito_project_path}" "${taito_env}")
    local count=${#fields[@]}
    if [[ ${count} -lt 2 || ${fields[count-1]} != ok ]]; then
      echo "ERROR: Could not read the Taito project settings from taito.yaml." >&2
      return 1
    fi
    source=${fields[0]}
    if [[ ${source} == yaml ]]; then
      for assignment in "${fields[@]:1:count-2}"; do
        export "${assignment}"
      done
    fi
  fi

  if [[ ${source} == bash && -f "${taito_project_path}/taito-config.sh" ]]; then
    # Project specific configuration
    set -a
    # shellcheck disable=SC1090
    . "${taito_project_path}/taito-config.sh"
    set +a
  fi

  if [[ -f "${taito_project_path}/taito-user-config.sh" ]]; then
    # Project specific configuration of user
    set -a
    # shellcheck disable=SC1090
    . "${taito_project_path}/taito-user-config.sh"
    set +a
  fi

  # For backwards compatibility
  # TODO: remove these
  if [[ ${taito_targets} ]]; then
    if [[ -z ${taito_containers+x} ]]; then
      export taito_containers
      taito_containers=$(taito::print_targets_of_type_deprecated container)
    fi
    if [[ -z ${taito_functions+x} ]]; then
      export taito_functions
      taito_functions=$(taito::print_targets_of_type_deprecated "function")
    fi
    if [[ -z ${taito_databases+x} ]]; then
      export taito_databases
      taito_databases=$(taito::print_targets_of_type_deprecated database)
    fi
    if [[ -z ${taito_buckets+x} ]]; then
      export taito_buckets
      taito_buckets=$(taito::print_targets_of_type_deprecated storage)
    fi
  fi

  # Set defaults
  local bucket field name value default
  for bucket in ${taito_buckets[@]}; do
    [[ ${bucket} =~ ^[a-zA-Z0-9_]+$ ]] || continue
    for field in class location days backup_location backup_days; do
      name="st_${bucket}_${field}"
      value="${name}"
      if [[ ${field} == backup_* ]]; then
        value="st_${bucket}_days"
      fi
      default="taito_default_storage_${field}"
      export "${name}=${!value:-${!default}}"
    done
  done

  if [[ -z ${taito_targets} ]]; then
    export taito_targets=
    taito_targets=$(echo "${taito_containers:-} ${taito_functions:-} ${taito_static_contents:-} ${taito_databases:-}" | tr ' ' '\n' | sort | uniq | xargs)
  fi

  # Set ci flags depending on phase
  export ci_exec_build
  ci_exec_build=$(taito::core::ci_enabled "${taito_ci_phases:-}" "build" "${ci_exec_build}")
  export ci_exec_deploy
  ci_exec_deploy=$(taito::core::ci_enabled "${taito_ci_phases:-}" "deploy" "${ci_exec_deploy}")
  export ci_exec_test
  ci_exec_test=$(taito::core::ci_enabled "${taito_ci_phases:-}" "test" "${ci_exec_test}")
  export ci_exec_release
  ci_exec_release=$(taito::core::ci_enabled "${taito_ci_phases:-}" "release" "${ci_exec_release}")
}

function taito::core::export_user_config () {
  export taito_env="${1:-$taito_env}"
  export taito_target_env="${taito_target_env:-$taito_env}"

  # Default configuration
  if [[ -f "${taito_home_path}/.taito/taito-config.sh" ]]; then
    set -a
    # shellcheck disable=SC1090
    . "${taito_home_path}/.taito/taito-config.sh"
    set +a
  fi

  # Organization specific configuration
  org_config_file=""
  if [[ ${taito_organization_param:-} ]]; then
    org_config_file="${taito_home_path}/.taito/taito-config-${taito_organization_param}.sh"
  fi

  if [[ "$org_config_file" ]] && [[ -f "${org_config_file}" ]]; then
    set -a
    # shellcheck disable=SC1090
    . "${org_config_file}"
    set +a
  elif [[ "$org_config_file" ]]; then
    echo
    echo "ERROR: Taito config file not found: $org_config_file"
    exit 1
  fi
}

# Decode the fixed fields and argv produced by the Go compatibility resolver.
function taito::core::resolve_go_invocation () {
  local resolver=$1 field
  shift
  go_invocation=()
  while IFS= read -r -d '' field; do
    go_invocation+=("${field}")
  done < <("${resolver}" __taito_go_resolve "$@")
  if [[ ${#go_invocation[@]} -lt 7 ]]; then
    echo "ERROR: Go command resolution failed. Rebuild the preview and its Linux companion from this checkout." >&2
    return 1
  fi
}

# Convert space syntax to internal hyphen syntax
function taito::core::print_command_with_internal_syntax () {
  args=("$@")

  # Verbs that typically end a taito command
  # TODO: The following should also be added, but requires command name refactoring:
  # build, check, commit, link, open
  local end_verbs=" add apply auth authenticate cancel change check clean connect continue copy copyquick quickcopy crawl create deploy develop destroy dump empty export forward generate get install import invalidate kill lint list ls manage merge migrate mount pause prepare publish rebase recreate release restore revert rotate run save scan set show start stop subscribe sync synchronize tag untag update upgrade verify wait "

  local end_prepositions=" continue between to from "

  # Non-verbs
  # TODO: Refactor commands so that most of them end with a verb. Refactor also:
  # 'feat: FEAT', 'env:ENV', 'taito random string', 'taito random words'
  local end_words="${end_verbs} ${end_prepositions} autocomplete conventions descriptions doctor diff down info log logs maintenance pr proxy readme revisions shell status trouble unit version "

  if [[ ${args[0]} != *"-"* ]]; then
    space_cmd=()
    space_args=()
    mark_found="false"

    for (( i=1; i<=${#args[@]}; i++)); do
      j=$((i+1))
      arg="${!i}"
      next_arg="${!j}"

      if [[ ! ${arg} =~ ^[a-zA-Z][0-9a-zA-Z:-]+$ ]] ||
         [[ ${mark_found} == "true" ]]; then
        mark_found="true"
        space_args+=("${arg}")
      elif [[ ${arg} == *":"* ]] && [[ ${mark_found} == "false" ]]; then
        mark_found="true"
        space_cmd+=("${arg}")
      elif [[ ${end_words} == *" ${arg} "* ]] &&
           [[ ${end_prepositions} != *" ${next_arg%%:*} "* ]] &&
           [[ ${mark_found} == "false" ]]; then
        mark_found="true"
        space_cmd+=("${arg}")
      elif [[ ${mark_found} == "false" ]]; then
        space_cmd+=("${arg}")
      fi
    done
    space_cmd="${space_cmd[@]}"
    args=("${space_cmd// /-}" "${space_args[@]}")
  fi

  printf '%s\0' "${args[@]}"
}

# Resolve project root folder by the location of taito-config.sh
function taito::core::print_project_path () {
  if [[ ${1:-} ]]; then
    "${1}" __taito_go_project_dir
    return "$?"
  fi
  local current_path="${PWD}"
  while true; do
    if [[ -f taito-config.sh ]]; then
      printf '%s\n' "${PWD}"
      return 0
    fi
    if [[ ${PWD} == / ]]; then
      printf '%s\n' "${current_path}"
      return 0
    fi
    cd .. || return "$?"
  done
}

function taito::core::sort_commands_by_priority () {
  tr ' ' '\n' | sed 's/^\(.*\)\(..\)$/\2\1\2/' | sort | sed 's/^..\(.*\)$/\1/'
}

function taito::core::parse_git_repo_url () {
  # $1: git@github.com:xxx/webapp-template.git/folder
  # -> git@github.com:xxx/webapp-template.git
  echo "${1%.git*}.git"
}

function taito::core::parse_git_repo_name () {
  # $1: git@github.com:xxx/webapp-template.git/folder
  # -> webapp-template
  local temp=${1#*\/}
  echo "${temp%.git*}"
}

function taito::core::parse_git_repo_folder () {
  # $1: git@github.com:xxx/webapp-template.git/folder
  # -> folder
  local temp=${1#*\/}
  echo "${temp#*.git}"
}

function taito::core::download () {
  # Type e.g. 'resources' or 'extensions'
  local type=$1
  # Resource url
  local url=$2

  if [[ ${url} == "git@"* ]]; then
    # Git url e.g. git@github.com:TaitoUnited/webapp-template.git/my-extension
    temp=${url#*\/}
    repo_url=$(taito::core::parse_git_repo_url "${url}")
    repo_name=$(taito::core::parse_git_repo_name "${url}")
    repo_dir=$(taito::core::parse_git_repo_folder "${url}")
    repo_local_path="${taito_home_path}/.taito/${type}/${repo_name}"
    if [[ -d "${repo_local_path}" ]]; then
      # Pull the latest version
      echo "Pulling from git: ${repo_local_path}"
      (
        cd "${repo_local_path}"
        git pull > /dev/null
      )
    else
      (
        echo "Checking out ${repo_url} from git"
        mkdir -p ${repo_local_path}
        cd ${repo_local_path}
        git clone "${repo_url}" . &> /dev/null
        git checkout &> /dev/null
      )
    fi
  elif [[ ${url} == *"gz" ]]; then
    # Archive link e.g.
    # my-ext-0.5.0=https://github.com/MyOrg/my-ext/archive/v0.5.0.tar.gz
    folder_name=${extension%=*}
    url=${extension##*=}
    repo_local_path="${taito_home_path}/.taito/${type}/${folder_name}"
    if [[ ! -d "${taito_home_path}/.taito/${folder_name}" ]]; then
      echo "Downloading ${folder_name} from ${url}"
      ( curl -sL "${url}" | tar zxv -C ${taito_home_path}/.taito/${type} )
    fi
  else
    # Local url
    if [[ -d "${url}/.git" ]]; then
      echo "Pulling from git: ${url}"
      (
        cd "${url}"
        git pull > /dev/null
      )
    fi
  fi
}

function taito::core::ensure_mount_dir () {
  local dir=$1
  if [[ ! -d ${dir} ]]; then
    mkdir -p ${dir}
    chmod go-rwx ${dir}
  fi
}

function taito::core::upgrade () {
  docker_platform=$1

  set +e
  # Make sure that mounted directories exist
  echo "Checking mount directories"
  taito::core::ensure_mount_dir "${taito_home_path}/.aws"
  taito::core::ensure_mount_dir "${taito_home_path}/.azure"
  taito::core::ensure_mount_dir "${taito_home_path}/.config"
  taito::core::ensure_mount_dir "${taito_home_path}/.config/doctl"
  taito::core::ensure_mount_dir "${taito_home_path}/.config/gcloud"
  taito::core::ensure_mount_dir "${taito_home_path}/.taito/.docker"
  taito::core::ensure_mount_dir "${taito_home_path}/.kube"
  taito::core::ensure_mount_dir "${taito_home_path}/.ssh"
  taito::core::ensure_mount_dir "${taito_home_path}/.taito"
  taito::core::ensure_mount_dir "${taito_home_path}/.terraform.d"
  taito::core::ensure_mount_dir "${taito_home_path}/.terraform.d/plugin-cache"

  # Pull latest version of taito bash script
  echo "Pulling taito-cli directory from git: ${taito_checkout_path}"
  (
    cd "${taito_checkout_path}"
    branch=$(git branch | grep \* | cut -d ' ' -f2)
    if [[ ${branch} != "master" ]]; then
      echo
      echo "WARNING! You are currently using ${branch} branch of taito-cli."
      if taito::confirm "Checkout the master branch instead?"; then
        git checkout master
        git branch --set-upstream-to=origin/master master
      fi
    fi
    git pull
  )

  # Download resources
  echo "Downloading resources..."
  for resource in ${taito_global_resources[@]}; do
    taito::core::download resources "${resource}"
  done

  # Download extensions
  echo "Downloading extensions..."
  for extension in ${taito_global_extensions[@]}; do
    taito::core::download extensions "${extension}"
  done

  # Pull taito-cli docker image
  echo
  echo "Pulling taito-cli docker image from registry: ${taito_image}"
  echo "TIP: If you get permission denied, run 'docker logout ghcr.io'."
  docker pull ${docker_platform} "${taito_image}" || exit 1

  # Prepare taito-new image for modificaions
  docker rm taito-save taito-new &> /dev/null

  echo "Creating taito user with local user uid and gid on taito-cli image"
  docker_run_flags=
  if [[ -f ${HOME}/.taito/install ]]; then
    docker_run_flags="-v ${HOME}/.taito/install:/taitoinstall"
  fi
  # TODO: remove .sh extension
  ${winpty} docker run -it --name taito-new \
    --entrypoint ${winptyprefix:-}/bin/bash \
    ${docker_run_flags} "${taito_image}" -c "
      /taito-cli-deps/tools/user-create.sh taito $(id -u) $(id -g)
      /taito-cli-deps/tools/user-init.sh taito
      if [[ -f /taitoinstall ]]; then
        echo
        echo --- Executing \~/.taito/install ---
        echo
        chmod +x /taitoinstall
        /taitoinstall
        echo
        echo --- Done executing \~/.taito/install ---
        echo
      fi
  "

  echo "Committing changes to taito-cli image"
  docker commit taito-new "${taito_image}" &> /dev/null
  docker stop taito-new &> /dev/null
  docker image tag "${taito_image}" "${taito_image}save"
  docker rm taito-save taito-new &> /dev/null

  echo "Deleting old temp files"
  rm -rf "${taito_home_path}/.taito/tmp" &> /dev/null

  echo
  echo "DONE! Your taito-cli has been upgraded."
  echo
  echo "NOTE: It is recommended that once in while you also check that your"
  echo "taito settings are up-to-date. They are located at '~/.taito'"
  echo "directory. You may find the recommended settings by running"
  echo "'taito open conventions' or 'taito -o ORGANIZATION open conventions'."
  echo
  set -e
}
