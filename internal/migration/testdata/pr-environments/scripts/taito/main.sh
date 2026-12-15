#!/usr/bin/env bash
# shellcheck disable=SC2034
set -a
taito_version=1
taito_plugins="
  docker-compose:local docker
  terraform:-local gcp:-local gcp-secrets:-local
  postgres-db npm github-ci
"

taito_project=billing
taito_environments="dev prod"
taito_containers="server"
taito_databases="database"
taito_deployment_platforms="terraform"

# A pull request environment runs with the settings of dev: its secrets
# and its database server are those of dev.
if [[ ${taito_target_env} == "pr-"* ]]; then
  taito_env=dev
fi

taito_zone=acme-dev
taito_provider=gcp
taito_provider_region=europe-north1
taito_namespace=$taito_project-$taito_env
taito_provider_secrets_location=acme-dev
taito_resource_namespace_id=acme-dev
taito_container_registry=europe-north1-docker.pkg.dev/acme-dev/$taito_project
taito_domain=$taito_project-$taito_target_env.dev.example.com
taito_default_password=secret1234

# The pipeline builds the image as TAG-untested and promotes it after the
# tests, except in prod, which deploys an image that is promoted already.
ci_exec_build=true

db_database_type=pg
db_database_name=${taito_project}_${taito_target_env//-/_}
db_database_host=127.0.0.1
db_database_port=5001
db_database_real_host=127.0.0.1
db_database_real_port=5432
db_database_instance=$taito_project-$taito_env
db_database_create=true
db_database_mgr_username=${taito_project}_${taito_env}
db_database_app_username=${taito_project}_${taito_env}_app
db_database_app_secret=$taito_project-$taito_env-db-app.password
db_database_mgr_secret=$taito_project-$taito_env-db-mgr.password

case $taito_env in
  prod)
    taito_zone=acme-prod
    taito_provider_secrets_location=acme-prod
    taito_resource_namespace_id=acme-prod
    taito_container_registry=europe-north1-docker.pkg.dev/acme-prod/$taito_project
    taito_domain=billing.example.com
    ci_exec_build=false
    ;;
  local)
    db_database_host=$taito_project-database
    db_database_port=5432
    ;;
esac

taito_secrets="
  $db_database_app_secret:random
  $db_database_mgr_secret:random
  $taito_project-$taito_env-session.secret:random
  $taito_project-$taito_env-api-key.secret:manual
"
taito_cicd_secrets="$db_database_mgr_secret"

link_urls="
  * app[:ENV]=https://$taito_domain Application (:ENV)
"
set +a
