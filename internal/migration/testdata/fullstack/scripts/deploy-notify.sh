#!/usr/bin/env bash
# Tells the team about a deployment.
set -e
env=${taito_target_env:?}
message="Deployed ${taito_project} to ${env} (${taito_domain})"
echo "${message}"
if [ "${taito_mode}" = ci ]; then
  taito -q open app:"${env}"
fi
