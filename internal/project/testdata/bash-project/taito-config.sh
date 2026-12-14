#!/usr/bin/env bash
# Modelled on full-stack-template: the configuration lives in sourced files.
# The runtime always sets the environment; fail early if it does not.
: "${taito_target_env:?}"
. scripts/taito/config/main.sh
