#!/usr/bin/env bash
# shellcheck disable=SC2034
set -a
taito_version=1
taito_plugins="
  docker-compose:local docker
  kubectl:-local helm:-local
  gcp:-local gcp-secrets:-local
  postgres-db sqitch-db npm
"

taito_project=orders
taito_company=acme
taito_environments="dev prod"
taito_containers="client server"
taito_databases="database"

# Pull request environments run with the settings of dev, and canary with
# those of prod
if [[ ${taito_target_env} == "pr-"* ]]; then
  taito_env=dev
elif [[ ${taito_target_env} == "canary" ]]; then
  taito_env=prod
fi

taito_zone=acme-zone
taito_provider=gcp
taito_provider_region=europe-west1
taito_provider_zone=europe-west1-b
taito_namespace=$taito_project-$taito_env
taito_resource_namespace_id=acme-zone
taito_container_registry=europe-west1-docker.pkg.dev/acme-zone/$taito_project
taito_domain=$taito_project-$taito_target_env.example.com
taito_default_password=secret1234

kubernetes_cluster=gke_acme-zone_europe-west1_
kubernetes_name=common-kube
kubernetes_replicas=1

db_database_type=pg
db_database_name=${taito_project}_${taito_env}
db_database_host=127.0.0.1
db_database_port=5001
db_database_real_host=10.0.0.3
db_database_real_port=5432
db_database_instance=common-postgres
db_database_mgr_username=${db_database_name}
db_database_app_username=${db_database_name}_app
db_database_app_secret=$taito_project-$taito_env-db-app.password
db_database_mgr_secret=$taito_project-$taito_env-db-mgr.password

dockerfile=Dockerfile

case $taito_env in
  dev)
    ci_exec_test=true
    ;;
  prod)
    ci_exec_release=true
    taito_zone=acme-prod
    taito_resource_namespace_id=acme-prod
    taito_domain=orders.example.com
    kubernetes_cluster=gke_acme-prod_europe-west1_
    kubernetes_replicas=2
    kubernetes_db_proxy_enabled=true
    db_database_ssl_client_cert_enabled=true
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

link_urls="
  * app[:ENV]=https://$taito_domain Application (:ENV)
  * git=https://github.com/acme/orders Git repository
"
set +a
