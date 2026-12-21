#!/usr/bin/env bash
# shellcheck disable=SC2034
set -a

taito_target_env=${taito_target_env:-local}
# A pull request environment runs in the namespace of dev, with its
# database and secrets, as in full-stack-template.
if [[ ${taito_target_env} == "pr-"* ]]; then
  taito_env=dev
fi
taito_env=${taito_env:-$taito_target_env}
taito_version=1
taito_plugins="
  docker-compose:local docker
  kubectl:-local helm:-local
  gcp:-local
  postgres-db sqitch-db
  default-secrets generate-secrets
  npm
"

. scripts/taito/project.sh

# Provider
taito_organization=taito
taito_provider=gcp
taito_provider_region=europe-north1
taito_provider_zone=europe-north1-a
taito_zone=taito-teemu-sandbox
taito_resource_namespace=$taito_zone
taito_namespace=$taito_project-$taito_env
taito_container_registry=europe-north1-docker.pkg.dev/$taito_zone/taito-e2e
taito_deployment_platforms=helm
taito_default_password=secret1234

# Kubernetes
kubernetes_name=taito-e2e-gke
kubernetes_cluster_prefix=gke_${taito_zone}_${taito_provider_zone}_
kubernetes_cluster=${kubernetes_cluster_prefix}${kubernetes_name}
kubernetes_replicas=1
kubernetes_db_proxy_enabled=true

# Database
db_database_type=pg
db_database_instance=e2e-gke-postgres
db_database_name=${taito_project//-/_}_${taito_env//-/_}
db_database_host=127.0.0.1
db_database_port=5001
db_database_real_host=postgres.e2e-gke-db.svc.cluster.local
db_database_real_port=5432
db_database_ssl_enabled=true
db_database_ssl_client_cert_enabled=true
db_database_ssl_server_cert_enabled=true
db_database_master_username=postgres
db_database_mgr_username=${db_database_name}
db_database_mgr_secret=$taito_project-$taito_env-db-mgr.password
db_database_app_username=${db_database_name}_app
db_database_app_secret=$taito_project-$taito_env-db-app.password
db_database_default_username=${db_database_mgr_username}

server_debug=false

case $taito_env in
  dev)
    # Set only in dev, as full-stack-template sets feature flags.
    server_feature_flags=beta
    ;;
  local)
    db_database_host=$taito_project-database
    db_database_port=5432
    taito_containers=" server database "
    ;;
esac

# Secrets
taito_secrets="
  $db_database_app_secret:random
  $db_database_mgr_secret:random
"

# The database certificates, copied from the namespace common
if [[ ${db_database_ssl_client_cert_enabled:-} == "true" ]]; then
  db_database_ssl_ca_secret=$db_database_instance-db-ssl.ca
  db_database_ssl_cert_secret=$db_database_instance-db-ssl.cert
  db_database_ssl_key_secret=$db_database_instance-db-ssl.key
  taito_remote_secrets="
    $db_database_ssl_ca_secret:copy/common
    $db_database_ssl_cert_secret:copy/common
    $db_database_ssl_key_secret:copy/common
  "
fi

# Links
link_urls="
  * git=https://github.com/TaitoUnited/taito-go Git repository
"

set +a
