#!/usr/bin/env bash
# Runs the migrations of a remote environment as a Cloud Run job.
set -euo pipefail
project=${taito_resource_namespace_id:?}
target_env=${taito_target_env:?}
job="${taito_project}-${target_env}-migrate"
secrets=()
secrets+=("DATABASE_PASSWORD=${db_database_mgr_secret}:latest")
echo "gcloud run jobs deploy ${job} --project ${project} --set-secrets ${secrets[*]}"
echo "database ${db_database_name:?} of ${taito_env:?}"
echo "branch ${taito_branch}"
