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
taito_type=zone
taito_zone=acme-zone
taito_provider=gcp
taito_plugins=kubectl-zone
kubernetes_cluster=acme-cluster
taito_default_domain=acme.example
CONFIG
  cat > bin/kubectl <<'MOCK'
#!/bin/bash -e
printf 'kubectl %s\n' "$*" >> "${mock_calls}"
case "$*" in
  "get namespace common") echo 'Error from server (NotFound): namespaces "common" not found' >&2; exit 1 ;;
  "get gateway"*) echo 198.51.100.1 ;;
  "get nodes"*) printf '%s\n' node/a node/b ;;
  "top "*) exit 1 ;;
  "get pods --all-namespaces -o go-template"*) printf 'stuck-1 stuck-2 ' ;;
esac
MOCK
  cat > bin/openssl <<'MOCK'
#!/bin/bash -e
printf 'openssl %s\n' "$*" >> "${mock_calls}"
touch dummy.key.tmp dummy.crt.tmp
MOCK
  chmod +x bin/*
}

zone() {
  run "${taito_cli_path}/src/taito" -q "$@" < /dev/null
}

@test "zone apply: Go creates the common namespace, the dummy certificate and the labels" {
  zone zone apply
  [[ ${status} == 0 ]]
  diff -u - <(grep -v 'config ' "${mock_calls}") <<'EXPECTED'
kubectl get namespace common
kubectl create namespace common
openssl req -x509 -nodes -days 365 -newkey rsa:2048 -keyout dummy.key.tmp -out dummy.crt.tmp -subj /CN=default.invalid
kubectl get namespace gateway-infra
kubectl create secret tls default-dummy-tls --cert=dummy.crt.tmp --key=dummy.key.tmp -n gateway-infra
kubectl label namespace kube-system networking/namespace=kube-system
EXPECTED
  grep -Fxq 'kubectl config set-context acme-zone --namespace=kube-system --cluster=acme-cluster --user=acme-cluster' "${mock_calls}"
  [[ ! -e dummy.key.tmp && ! -e dummy.crt.tmp ]]
}

@test "zone apply continue: Go shows the DNS entry for the gateway address" {
  zone zone apply continue
  [[ ${status} == 0 ]]
  [[ ${output} == *"      A  *.acme.example  ->  198.51.100.1"* ]]
}

@test "zone status: Go reports the cluster without a metrics server" {
  zone zone status
  [[ ${status} == 0 ]]
  [[ ${output} == *$'stuck-1\nstuck-2'* ]]
  [[ ${output} == *"A  *.acme.example  ->  198.51.100.1"* ]]
  grep -Fxq 'kubectl top pods --all-namespaces' "${mock_calls}"
}

@test "pool drain and auth: Go cordons and drains the pool nodes and sets the context" {
  zone pool-drain blue
  [[ ${status} == 0 ]]
  zone auth
  [[ ${status} == 0 ]]
  diff -u - "${mock_calls}" <<'EXPECTED'
kubectl get nodes -l cloud.google.com/gke-nodepool=blue -o=name
kubectl cordon node/a
kubectl cordon node/b
kubectl get nodes -l cloud.google.com/gke-nodepool=blue -o=name
kubectl drain --force --ignore-daemonsets --delete-emptydir-data --grace-period=10 node/a
kubectl drain --force --ignore-daemonsets --delete-emptydir-data --grace-period=10 node/b
kubectl config set-context acme-zone --namespace=kube-system --cluster=acme-cluster --user=acme-cluster
kubectl config use-context acme-zone
EXPECTED
}
