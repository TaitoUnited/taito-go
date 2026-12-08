#!/usr/bin/env bats

setup() {
  [[ ${TAITO_GO_CHAIN_PLANNER:-} ]] || skip "Go preview executable is required"
  cd "${BATS_TEST_TMPDIR}"
  export HOME="${PWD}/home" PATH="${PWD}/bin:${PATH}"
  export SSH_AUTH_SOCK=unused taito_mode=ci
  export taito_enabled_extensions="${PWD}/extensions"
  export mock_calls="${PWD}/calls"
  mkdir -p "${HOME}" bin extensions/basic
  cat > taito-config.sh <<'CONFIG'
taito_project=acme-app
taito_namespace=acme-app-local
taito_organization=acme
taito_provider_region=eu-west-1
taito_provider_secrets_location=acme
taito_plugins=aws-secrets
taito_secrets="app-token.key:manual app-cert.pem:file"
CONFIG
  cat > bin/aws <<'MOCK'
#!/bin/bash -e
printf 'aws %s\n' "$*" >> "${mock_calls}"
case "$*" in
  *"get-secret-value --secret-id /acme/acme-app-local/app-token.key "*) echo '{"SecretString": "synthetic-token"}' ;;
  *"get-secret-value --secret-id /acme/acme-app-local/app-cert.pem "*) echo '{"SecretString": "c3ludGhldGljLWNlcnQK"}' ;;
  *) echo "An error occurred (ResourceNotFoundException)" >&2; exit 254 ;;
esac
MOCK
  chmod +x bin/*
}

secret() {
  run "${taito_cli_path}/src/taito" -q secret "$@" < /dev/null
}

@test "secret show: Go reads the values from Secrets Manager" {
  secret show
  [[ ${status} == 0 ]]
  [[ ${output} == *"synthetic-token"* ]]
  [[ ${output} == *"FILE"* ]]
  grep -Fxq 'aws --region eu-west-1 --profile acme secretsmanager get-secret-value --secret-id /acme/acme-app-local/app-token.key --output json' "${mock_calls}"
}

@test "secret export: Go decodes file values" {
  secret export app
  [[ ${status} == 0 ]]
  grep -Fxq synthetic-token tmp/secrets/local/app-token.key
  grep -Fxq synthetic-cert tmp/secrets/local/app-cert.pem
}
