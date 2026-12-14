#!/usr/bin/env bash
# shellcheck disable=SC2034
taito_project=orders
taito_environments="dev prod"
taito_containers="server database"
taito_databases=" database "
taito_buckets=" bucket "
st_bucket_name="$taito_project-$taito_env"
