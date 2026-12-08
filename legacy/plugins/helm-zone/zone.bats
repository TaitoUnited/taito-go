#!/usr/bin/env bats

setup() {
  [[ ${TAITO_GO_CHAIN_PLANNER:-} ]] || skip "Go preview executable is required"
  cd "${BATS_TEST_TMPDIR}"
  export HOME="${PWD}/home" PATH="${PWD}/bin:${PATH}"
  export SSH_AUTH_SOCK=unused taito_mode=ci
  export taito_enabled_extensions="${PWD}/extensions"
  export mock_calls="${PWD}/calls"
  mkdir -p "${HOME}" bin extensions/basic helm/ingress helm/monitoring
  cat > taito-config.sh <<'CONFIG'
taito_type=zone
taito_zone=acme-zone
taito_provider=gcp
taito_plugins=helm-zone
kubernetes_cluster=acme-cluster
kubernetes_admin=acme-admin
ingress_ip=203.0.113.5
CONFIG
  printf 'ip: ${ingress_ip}\nmissing: "${not_set}"\n' > helm/ingress/values.yaml
  for tool in helm kubectl; do
    cat > "bin/${tool}" <<MOCK
#!/bin/bash -e
printf '%s %s\n' ${tool} "\$*" >> "\${mock_calls}"
if [[ \$* == *values-tmp.yaml* ]]; then cat helm/ingress/values-tmp.yaml >> "\${mock_calls}"; fi
MOCK
  done
  chmod +x bin/*
}

zone() {
  run "${taito_cli_path}/src/taito" -q "$@" < /dev/null
}

@test "zone apply: Go installs each zone chart with rendered values" {
  zone zone apply
  [[ ${status} == 0 ]]
  diff -u - "${mock_calls}" <<'EXPECTED'
kubectl config set-context acme-zone --namespace=kube-system --cluster=acme-cluster --user=acme-admin
kubectl config use-context acme-zone
helm dependency update ./helm/ingress
helm upgrade --debug --install --namespace taito-zone -f ./helm/ingress/values-tmp.yaml ingress ./helm/ingress
ip: 203.0.113.5
missing: ""
helm dependency update ./helm/monitoring
helm upgrade --debug --install --namespace taito-zone monitoring ./helm/monitoring
EXPECTED
  [[ ! -e helm/ingress/values-tmp.yaml ]]
}

@test "zone destroy and status: Go deletes and lists the zone releases" {
  zone zone destroy
  [[ ${status} == 0 ]]
  zone zone status
  [[ ${status} == 0 ]]
  diff -u - <(grep '^helm' "${mock_calls}") <<'EXPECTED'
helm delete ingress
helm delete monitoring
helm list
EXPECTED
}

@test "zone apply: Go reports a zone without charts" {
  rm -r helm
  zone zone apply
  [[ ${status} == 0 ]]
  [[ ${output} == *"Nothing to install"* ]]
  [[ ! -e ${mock_calls} ]]
}
