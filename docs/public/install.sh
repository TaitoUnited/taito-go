#!/usr/bin/env bash
# Installs Taito Go, or upgrades it, on macOS and Linux:
#
#   curl -fsSL https://taitounited.github.io/taito-go/install.sh | bash
#
# It downloads the release archive of this computer and the checksum file of
# the release, checks the archive against it, extracts it and links
# taito-go into a directory of PATH with the activate script of the release.
# Nothing is installed unless the checksum matches. It needs curl, tar and
# sha256sum or shasum, and asks for no password.
#
# Settings, as environment variables:
#
#   TAITO_VERSION      the version to install, such as 1.0.0-preview.10 or
#                      v1.0.0-preview.10. Without it: the latest release, or
#                      the newest preview while there is no release yet.
#   TAITO_PREVIEW      "true" takes the newest version, previews included.
#   TAITO_INSTALL_DIR  where the releases are kept; ~/.local/share/taito
#   TAITO_BIN_DIR      where taito-go is linked; ~/.local/bin
#   TAITO_RELEASE_URL  the base URL of the releases, for a mirror and for
#                      tests: https://, file:// or http:// on the loopback
#                      address. A file:// URL is a directory with the files
#                      of one release, and needs TAITO_VERSION.
set -euo pipefail

repository=TaitoUnited/taito-go
default_url="https://github.com/${repository}"
api_url="https://api.github.com/repos/${repository}/releases?per_page=20"
# The versions that release/package accepts.
version_pattern='^[a-zA-Z0-9][a-zA-Z0-9._-]*$'

fail() {
  printf 'install.sh: %s\n' "$*" >&2
  exit 1
}

# main holds everything, so that a download that stops halfway runs nothing.
main() {
  local base_url=${TAITO_RELEASE_URL:-${default_url}}
  local root=${TAITO_INSTALL_DIR:-${HOME}/.local/share/taito}
  local bin=${TAITO_BIN_DIR:-${HOME}/.local/bin}
  local os arch target version name asset sums release_url scratch expected actual
  local -a curl_options

  base_url=${base_url%/}

  for tool in curl tar; do
    command -v "${tool}" > /dev/null || fail "${tool} is needed and was not found on PATH"
  done

  command -v sha256sum > /dev/null || command -v shasum > /dev/null ||
    fail "sha256sum or shasum is needed and neither was found on PATH"

  os=$(uname -s)
  arch=$(uname -m)

  case ${os} in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    MINGW* | MSYS* | CYGWIN*) fail "Taito Go has no Windows release; use WSL 2 and run this script there" ;;
    *) fail "no Taito Go release for the operating system ${os}" ;;
  esac

  case ${arch} in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "no Taito Go release for the architecture ${arch}" ;;
  esac

  target="${os}_${arch}"
  curl_options=(--fail --silent --show-error --location --retry 3 --connect-timeout 30)

  case ${base_url} in
    https://*) curl_options+=(--proto "=https" --proto-redir "=https" --tlsv1.2) ;;
    file://*) curl_options+=(--proto "=file") ;;
    http://127.0.0.1:* | http://127.0.0.1/* | http://localhost:* | http://localhost/*)
      curl_options+=(--proto "=http" --proto-redir "=http") ;;
    *) fail "TAITO_RELEASE_URL must start with https://, file:// or http://127.0.0.1, not ${base_url}" ;;
  esac

  version=${TAITO_VERSION:-}
  version=${version#v}

  if [[ -z ${version} ]]; then
    version=$(latest "${base_url}")
  fi

  [[ ${version} =~ ${version_pattern} ]] || fail "invalid version: ${version}"

  name="taito-go_${version}_${target}"
  asset="${name}.tar.gz"
  sums="taito-go_${version}_SHA256SUMS"
  release_url="${base_url}/releases/download/v${version}"

  if [[ ${base_url} == file://* ]]; then
    release_url=${base_url}
  fi

  mkdir -p -- "${root}"
  root=$(cd -- "${root}" && pwd -P)

  if [[ -x ${root}/${name}/bin/taito-go && -f ${root}/${name}/VERSION ]]; then
    printf 'Taito Go %s is in %s already\n' "${version}" "${root}/${name}"
  else
    [[ ! -e ${root}/${name} ]] ||
      fail "${root}/${name} exists and is not a release of Taito Go; move it away and run this again"

    scratch=$(mktemp -d "${root}/.install.XXXXXX")
    # Nothing stays behind when a step below fails.
    # shellcheck disable=SC2064
    trap "rm -rf -- '${scratch}'" EXIT

    printf 'Downloading Taito Go %s for %s from %s\n' "${version}" "${target}" "${release_url}"
    curl "${curl_options[@]}" --output "${scratch}/${sums}" "${release_url}/${sums}" ||
      fail "could not download ${release_url}/${sums}; check that the release ${version} exists"
    curl "${curl_options[@]}" --output "${scratch}/${asset}" "${release_url}/${asset}" ||
      fail "could not download ${release_url}/${asset}"

    expected=$(expected_sum "${scratch}/${sums}" "${asset}")
    actual=$(sha256 "${scratch}/${asset}")

    [[ ${actual} == "${expected}" ]] ||
      fail "checksum mismatch for ${asset}: expected ${expected}, got ${actual}; nothing was installed"

    printf 'Checksum %s matches %s\n' "${actual}" "${sums}"
    mkdir "${scratch}/extracted"
    tar -xzf "${scratch}/${asset}" -C "${scratch}/extracted" --no-same-owner

    [[ -x ${scratch}/extracted/${name}/bin/taito-go && -x ${scratch}/extracted/${name}/activate ]] ||
      fail "the release archive ${asset} has no bin/taito-go or activate"

    mv -- "${scratch}/extracted/${name}" "${root}/${name}"
    rm -rf -- "${scratch}"
    trap - EXIT
  fi

  "${root}/${name}/activate" "${root}/${name}" "${bin}"

  case ":${PATH}:" in
    *":${bin}:"* | *":${bin%/}/:"*) ;;
    *)
      printf '\n%s is not on PATH. Add this line to ~/.zshrc or ~/.bashrc, and open a new terminal:\n' "${bin}"
      # shellcheck disable=SC2016
      printf '  export PATH="%s:$PATH"\n' "${bin}"
      ;;
  esac

  printf '\nRun taito-go --help to start, and taito-go upgrade to upgrade later.\n'
}

# latest prints the version to install when none is named: the latest
# release, which is where /releases/latest redirects to, or the newest
# version of the list of the API, previews included, when TAITO_PREVIEW is
# true or there is no release yet.
latest() {
  local base_url=$1 effective tag=""

  [[ ${base_url} != file://* ]] || fail "set TAITO_VERSION: a file:// TAITO_RELEASE_URL has no latest release"

  if [[ ${TAITO_PREVIEW:-} != true ]]; then
    effective=$(curl "${curl_options[@]}" --output /dev/null --write-out '%{url_effective}' "${base_url}/releases/latest") ||
      fail "could not find the latest release at ${base_url}/releases/latest; set TAITO_VERSION"
    tag=${effective##*/releases/tag/}

    if [[ ${tag} == "${effective}" ]]; then
      tag=""
    fi
  fi

  if [[ -z ${tag} ]]; then
    [[ ${base_url} == "${default_url}" ]] ||
      fail "${base_url} has no release that is not a preview; set TAITO_VERSION"

    # The list is newest first, and a draft is not in it without a token.
    tag=$(curl "${curl_options[@]}" --header 'Accept: application/vnd.github+json' "${api_url}" |
      sed -n 's/^ *"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1) || tag=""

    [[ -n ${tag} ]] || fail "could not list the releases of ${repository}; set TAITO_VERSION"
  fi

  [[ ${tag} =~ ^v[0-9] && ${tag#v} =~ ${version_pattern} ]] ||
    fail "the latest release has the tag ${tag}, which is not a version; set TAITO_VERSION"

  printf '%s\n' "${tag#v}"
}

sha256() {
  if command -v sha256sum > /dev/null; then
    sha256sum "$1"
  else
    shasum -a 256 "$1"
  fi | {
    read -r sum _
    printf '%s\n' "${sum}"
  }
}

# expected_sum prints the checksum of the asset in a SHA256SUMS file. The
# file has the lines of sha256sum: a checksum, a space, and the name, which
# may start with "*" (binary mode) or "./".
expected_sum() {
  local sums=$1 asset=$2 sum name found=""

  while read -r sum name; do
    name=${name#\*}
    name=${name#./}

    if [[ ${name} == "${asset}" ]]; then
      [[ -z ${found} ]] || fail "the checksum file lists ${asset} more than once"
      found=${sum}
    fi
  done < "${sums}"

  [[ ${found} =~ ^[0-9a-f]{64}$ ]] || fail "the checksum file of the release has no SHA-256 checksum for ${asset}"
  printf '%s\n' "${found}"
}

main "$@"
