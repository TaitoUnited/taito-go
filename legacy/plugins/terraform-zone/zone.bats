#!/usr/bin/env bats

setup() {
  [[ ${TAITO_GO_CHAIN_PLANNER:-} ]] || skip "Go preview executable is required"
  cd "${BATS_TEST_TMPDIR}"
  export HOME="${PWD}/home" PATH="${PWD}/bin:${PATH}"
  export SSH_AUTH_SOCK=unused taito_mode=ci
  export taito_enabled_extensions="${PWD}/extensions"
  export mock_terraform_calls="${PWD}/terraform-calls"
  mkdir -p "${HOME}/.ssh" bin extensions/basic terraform
  cat > taito-config.sh <<'CONFIG'
taito_type=zone
taito_zone=acme-zone
taito_organization=acme
taito_provider=gcp
taito_provider_region=europe-west1
taito_plugins=terraform-zone
terraform_apply_options=-no-color
postgres_instances="db1 db2"
taito_provider_taito_zone_id=TAITO_PROVIDER_TAITO_ZONE_ID
postgres_host=POSTGRES_HOST
CONFIG
  printf 'zone:\n  name: ${taito_zone}\n' > zone.yaml
  printf '%s\n' 'variable "first_run" { default = "true" # first_run' 'variable "instances" { type = list(string) }' > terraform/variables.tf
  printf '%s\n' 'name = "TAITO_ZONE" abbr = "TAITO_ZONE_ABBR"' 'org = "TAITO_ORGANIZATION" region = "TAITO_PROVIDER_REGION"' > terraform/main.tf
  cat > bin/terraform <<'MOCK'
#!/bin/bash -e
if [[ $1 == output && ${2:-} == -json ]]; then
  case $3 in
    taito_provider_taito_zone_id) echo '"zone-id-1"' ;;
    postgres_hosts) echo '["10.0.0.1", "10.0.0.2"]' ;;
    bastion_public_ip) echo '"192.0.2.10"' ;;
    *) exit 1 ;;
  esac
  exit 0
fi
printf '%s %s [%s] [%s]\n' "${PWD##*/}" "$*" "${TF_VAR_taito_zone:-}" "${TF_VAR_postgres_instances:-}" >> "${mock_terraform_calls}"
if [[ $1 == apply ]]; then
  [[ -f ../zone.json.tmp ]] || exit 98
  count=$(cat "${mock_terraform_calls}.applies" 2>/dev/null || echo 0)
  echo $((count + 1)) > "${mock_terraform_calls}.applies"
  (( count >= ${MOCK_APPLY_FAILURES:-0} )) || exit 44
fi
MOCK
  printf '#!/bin/sh\n' > bin/taito
  chmod +x bin/*
}

zone() {
  run "${taito_cli_path}/src/taito" -q "$@" < /dev/null
}

@test "zone apply: Go applies the zone module and replaces the new zone placeholders" {
  zone zone apply
  [[ ${status} == 0 ]]
  diff -u - "${mock_terraform_calls}" <<'EXPECTED'
terraform init [acme-zone] [["db1","db2"]]
terraform apply -no-color [acme-zone] [["db1","db2"]]
EXPECTED
  grep -Fq '"false"' terraform/variables.tf
  grep -Fxq 'name = "acme-zone" abbr = "acmezone"' terraform/main.tf
  grep -Fxq 'org = "acme" region = "europe-west1"' terraform/main.tf
  grep -Fxq 'taito_provider_taito_zone_id=zone-id-1' taito-config.sh
  grep -Fxq 'postgres_host=10.0.0.1 10.0.0.2' taito-config.sh
  [[ ${output} == *"CHANGE DATABASE MASTER PASSWORD"* ]]
  [[ -z $(ls ./*.tmp 2> /dev/null) ]]
}

@test "zone apply: Go retries a failed Terraform run after confirmation" {
  export MOCK_APPLY_FAILURES=1
  zone zone apply
  [[ ${status} == 0 ]]
  [[ $(grep -c ' apply ' "${mock_terraform_calls}") == 2 ]]
  [[ ${output} == *"Terraform execution failed"* ]]
}

@test "zone apply continue: Go enables remote state, moves bastion keys and shows outputs" {
  echo '# TODO: ENABLE TERRAFORM BACKEND HERE' >> terraform/main.tf
  touch terraform/terraform.tfstate terraform/id_rsa terraform/id_rsa.pub
  zone zone apply continue
  [[ ${status} == 0 ]]
  ! grep -Fq 'ENABLE TERRAFORM BACKEND' terraform/main.tf
  [[ ! -e terraform/terraform.tfstate && ! -e terraform/id_rsa ]]
  [[ -f ${HOME}/.ssh/acme-zone_rsa && -f ${HOME}/.ssh/acme-zone_rsa.pub ]]
  # GNU stat first: its -f prints the file system and does not fail.
  [[ $(stat -c %a "${HOME}/.ssh/acme-zone_rsa" 2> /dev/null || stat -f %Lp "${HOME}/.ssh/acme-zone_rsa") == 600 ]]
  grep -Fxq 'Host 192.0.2.10' "${HOME}/.ssh/config"
  grep -Fxq '    IdentityFile ~/.ssh/acme-zone_rsa' "${HOME}/.ssh/config"
  diff -u - "${mock_terraform_calls}" <<'EXPECTED'
terraform init [acme-zone] [["db1","db2"]]
terraform apply -no-color [acme-zone] [["db1","db2"]]
terraform output [] []
EXPECTED
  [[ ${output} == *"Displaying some zone details."* ]]
}

@test "zone init, status and destroy: Go runs the zone module" {
  zone zone init
  [[ ${status} == 0 ]]
  zone zone status
  [[ ${status} == 0 ]]
  diff -u - "${mock_terraform_calls}" <<'EXPECTED'
terraform init -upgrade [acme-zone] [["db1","db2"]]
terraform output [] []
EXPECTED

  zone zone destroy
  [[ ${status} == 0 ]]
  [[ $(tail -n1 "${mock_terraform_calls}") == 'terraform destroy -no-color [acme-zone] [["db1","db2"]]' ]]
}

@test "zone init: a taito.yaml zone section configures the zone commands" {
  rm taito-config.sh
  cat > taito.yaml <<'CONFIG'
version: 1
zone: {name: acme-zone, provider: gcp, region: europe-west1}
legacy:
  organization: acme
  plugins: [terraform-zone]
  variables: {postgres_instances: db1 db2}
CONFIG
  zone zone init
  [[ ${status} == 0 ]]
  [[ $(cat "${mock_terraform_calls}") == 'terraform init -upgrade [acme-zone] [["db1","db2"]]' ]]
}
