#!/usr/bin/env bash
# shellcheck disable=SC2034
set -a
taito_target_env=${taito_target_env:-local}

taito_version=1
taito_plugins="
  terraform:-local
  default-secrets
  gcp-secrets:-local
  docker
  audit
  notify
"
taito_extensions="./scripts/extension"

if [[ ${taito_target_env} == "pr-"* ]]; then
  taito_env="dev"
fi

. scripts/taito/config/defaults.sh
. scripts/taito/project.sh

taito_organization=${default_organization:-acme}
taito_zone=acme-zone
taito_provider=gcp
taito_provider_region=europe-west1
taito_provider_secrets_location=acme-secrets
taito_namespace=$taito_project-$taito_env
taito_domain=$taito_project-$taito_target_env.$default_domain_suffix
taito_cdn_domain=
taito_functions=
taito_app_url=https://$taito_domain
taito_state_path=$taito_project_path/state/$taito_env
taito_default_password=secret1234

kubernetes_name=common-kube
kubernetes_replicas=1

db_database_type=pg
db_database_name=${taito_project//-/_}_${taito_env}
db_database_host=127.0.0.1
db_database_port=5001
db_database_real_host=10.0.0.3
db_database_real_port=5432
db_database_instance=common-postgres
db_database_create=true
db_database_master_username=postgres
# The hint is literal text for the user, not a reference.
db_database_master_password_hint='${default_postgres_master_password_hint}'
db_database_mgr_username=${db_database_name}
db_database_default_username=${db_database_mgr_username}
db_database_app_username=${db_database_name}_app
db_database_app_user_suffix=_app
db_database_app_secret="${db_database_name//_/-}-db-app.password"
db_database_viewer_username=${db_database_name}_viewer
db_database_username_suffix=
db_database_ssl_enabled=false
db_database_proxy_ssl_enabled=true

use_infra_prod () {
  taito_zone=acme-prod
  kubernetes_replicas=2
}

case $taito_env in
  prod)
    use_infra_prod
    if [[ -f scripts/taito/env-prod.sh ]]; then . scripts/taito/env-prod.sh; fi
    ;;
  local)
    taito_plugins="docker-compose ${taito_plugins}"
    taito_app_url=http://localhost:9999
    db_database_host=$taito_project-database
    db_database_port=5432
    db_database_external_port=6000
    ;;
  *)
    ci_exec_build=true
    ;;
esac

if [[ ! ${taito_host_uname} ]]; then
  taito_host_uname="$(uname)"
fi

# Variables of a loop, like provider.sh, are not settings.
for bucket in ${taito_buckets}; do
  storage_name=$(env | grep "^st_${bucket}_name" | head -n1 | sed 's/.*=//')
  st_bucket_class=STANDARD
done

taito_secrets="
  $db_database_app_secret:random
  ${db_database_name//_/-}-db-mgr.password:random
  $taito_project-$taito_env-session.secret:random
"

link_urls="
  * app[:ENV]=$taito_app_url Application (:ENV)
  * admin[:ENV]#administration=$taito_app_url/admin Admin GUI (:ENV)

    * logs:ENV=https://logs.example.com/?project=$taito_namespace&level=0 Logs (:ENV)
  * git=https://github.com/acme/orders Git repository
"
if [[ $taito_env == "prod" ]]; then
  link_urls="$link_urls  * uptime[:ENV]=https://uptime.example.com/$taito_project Uptime monitoring
"
fi
set +a
