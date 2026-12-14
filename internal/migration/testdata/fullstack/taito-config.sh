#!/usr/bin/env bash
# Modelled on full-stack-template of Taito CLI (Bash): Docker Compose in
# local, Helm on Kubernetes elsewhere, sqitch migrations, Cloud Build.
: "${taito_target_env:?}"
. scripts/taito/main.sh
