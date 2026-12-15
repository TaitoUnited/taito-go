#!/usr/bin/env bash
# shellcheck disable=SC2034
set -a

taito_target_env=${taito_target_env:-local}
taito_env=${taito_env:-$taito_target_env}
taito_version=1
taito_plugins="
  terraform:-local
  gcp:-local
  gcp-secrets:-local
  default-secrets generate-secrets
  docker-compose:local
  postgres-db
  docker npm
"

. scripts/taito/project.sh

# Provider
taito_organization=taito
taito_provider=gcp
taito_provider_region=europe-north1
taito_zone=taito-teemu-sandbox
taito_resource_namespace=$taito_zone
taito_provider_secrets_location=$taito_zone
taito_namespace=$taito_project-$taito_env
taito_state_bucket=taito-teemu-sandbox-tfstate
taito_state_path=$taito_project/$taito_env
taito_container_registry=europe-north1-docker.pkg.dev/$taito_zone/taito-e2e
taito_deployment_platforms=terraform
taito_default_password=secret1234

# Database
db_database_type=pg
db_database_instance=taito-e2e-pg
db_database_name=${taito_project//-/_}_${taito_env//-/_}
db_database_host=127.0.0.1
db_database_port=5001
db_database_create=true
db_database_master_username=postgres
db_database_master_password_hint="the secret taito-e2e-pg-master of the sandbox"
db_database_mgr_username=${db_database_name}
db_database_mgr_secret=$taito_project-$taito_env-db-mgr.password
db_database_app_username=${db_database_name}_app
db_database_app_secret=$taito_project-$taito_env-db-app.password
db_database_default_username=${db_database_mgr_username}

case $taito_env in
  local)
    db_database_host=$taito_project-database
    db_database_port=5432
    db_database_external_port=6000
    taito_containers=" server database "
    ;;
esac

# Secrets
taito_secrets="
  $db_database_app_secret:random
  $db_database_mgr_secret:random
  $taito_project-$taito_env-session.secret:random
"

# Links
link_urls="
  * git=https://github.com/TaitoUnited/taito-go Git repository
"

set +a
