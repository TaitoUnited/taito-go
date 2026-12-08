#!/usr/bin/env bats

setup() {
  [[ ${TAITO_GO_CHAIN_PLANNER:-} ]] || skip "Go preview executable is required"
  cd "${BATS_TEST_TMPDIR}"
  export HOME="${PWD}/home" PATH="${PWD}/bin:${PATH}"
  export SSH_AUTH_SOCK=unused taito_mode=ci
  export taito_enabled_extensions="${PWD}/extensions"
  export mock_calls="${PWD}/calls"
  mkdir -p "${HOME}" bin extensions/basic terraform
  cat > taito-config.sh <<'CONFIG'
taito_type=zone
taito_zone=acme-zone
taito_provider=gcp
taito_provider_region=europe-west1
taito_provider_zone=europe-west1-b
taito_plugins=gcp-zone
kubernetes_name=acme-kube
CONFIG
  cat > bin/gcloud <<'MOCK'
#!/bin/bash -e
printf 'gcloud %s\n' "$*" >> "${mock_calls}"
[[ "$*" != "config get-value account"* ]] || echo admin@acme.example
MOCK
  cat > bin/terraform <<'MOCK'
#!/bin/bash -e
[[ "$*" == "output -json network_id" ]] && echo '"projects/acme-zone/global/networks/acme"'
MOCK
  chmod +x bin/*
}

zone() {
  run "${taito_cli_path}/src/taito" -q "$@" < /dev/null
}

@test "zone apply: Go authenticates and fetches the cluster credentials" {
  zone zone apply
  [[ ${status} == 0 ]]
  diff -u - "${mock_calls}" <<'EXPECTED'
gcloud config get-value account --quiet --project acme-zone
gcloud auth print-access-token --project acme-zone
gcloud auth application-default print-access-token --project acme-zone
gcloud auth application-default set-quota-project acme-zone
gcloud container clusters get-credentials acme-kube --project acme-zone --zone europe-west1-b
gcloud container clusters get-credentials acme-kube --project acme-zone --zone europe-west1-b
EXPECTED
}

@test "zone destroy: Go lists the Cloud Build worker pools" {
  zone zone destroy
  [[ ${status} == 0 ]]
  [[ $(tail -n1 "${mock_calls}") == 'gcloud beta builds worker-pools list --region=europe-west1 --project=acme-zone' ]]
  [[ ${output} == *"Delete each worker pools"* ]]
}

@test "auth: Go resets the gcloud credentials with --reset" {
  zone auth --reset
  [[ ${status} == 0 ]]
  head -n2 "${mock_calls}" | diff -u - <(printf '%s\n' 'gcloud auth application-default revoke' 'gcloud auth revoke --all')
}

@test "auth: Go skips authentication for another provider" {
  echo taito_provider=aws >> taito-config.sh
  zone auth
  [[ ${status} == 0 ]]
  [[ ${output} == *"Skipping authentication because taito_provider = aws"* ]]
  [[ ! -e ${mock_calls} ]]
}
