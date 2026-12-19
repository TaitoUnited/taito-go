#!/usr/bin/env bash
# The deploy steps of the CI/CD pipeline: migrate the database, then
# deploy the image of the commit with the values of the label debug.
set -euo pipefail
env=$1
tag=$2
taito db deploy:"$env"
taito deployment deploy:"$env" "$tag" debug
