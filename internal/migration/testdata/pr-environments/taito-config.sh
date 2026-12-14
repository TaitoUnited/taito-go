#!/usr/bin/env bash
# A Cloud Run project with Terraform and pull request environments.
: "${taito_target_env:?}"
. scripts/taito/main.sh
