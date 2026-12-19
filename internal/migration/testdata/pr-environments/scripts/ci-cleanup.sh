#!/usr/bin/env bash
# Removes the environment of a closed pull request in CI/CD.
set -euo pipefail
export taito_mode=ci
taito db drop:pr-${1:?}
