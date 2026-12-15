# syntax=docker/dockerfile:1
#
# The taito-tools image: taito-go and the tools that its commands run. In
# container mode taito-go runs each tool in this image, and CI/CD runs
# taito-go itself in it. taito is a second name for taito-go in the image,
# which has no Taito CLI 1.x, for the scripts of projects that call taito. Build it with docker/tools/build from the repository root.
#
# Targets: base (Docker client, kubectl, Helm, Terraform, database clients),
# gcp, aws and azure (base and the tools of one provider), and all (base and
# the tools of every provider). taito picks the variant from what the
# project uses; see "Containers and tools" in the docs.
#
# Layers: every variant starts with the layers of base. The tools of each
# provider are installed in a stage of their own (gcp-tools, aws-tools,
# azure-tools) and copied in as one layer with COPY --link, always in the
# order gcp, aws, azure. A --link layer does not depend on the layers under
# it, so the gcp layer of gcp and of all, the aws layer of aws and of all,
# and the azure layer of azure and of all are the same blob when they come
# from one build: a registry stores each once, and Docker downloads it once.
# Neither do they change when only taito changes, as long as the
# build cache keeps them. Build the variants in one build of
# docker/tools/docker-bake.hcl, as docker/tools/build and the workflow do,
# or they do not share layers; docker/tools/check-layers checks it. The
# workflow publishes the layers compressed with zstd.

# The Go version comes from release/go-version: docker/tools/build and the
# workflow pass it. A build without it fails.
ARG GO_VERSION

# The base images are pinned by digest, so that a build uses what was
# reviewed and not what the tag points to that day. docker/tools/base-images
# prints the current digests of the tags; update these before a release. The
# golang image only builds taito and is chosen by release/go-version.
FROM --platform=$BUILDPLATFORM golang:${GO_VERSION:?set-the-build-argument-GO_VERSION-from-release/go-version} AS build
ARG TARGETOS TARGETARCH
ARG TAITO_VERSION=development
ARG TAITO_REVISION=
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -buildvcs=false \
      -ldflags="-s -w -X github.com/TaitoUnited/taito-go/internal/cli.runtimeVersion=${TAITO_VERSION} -X github.com/TaitoUnited/taito-go/internal/cli.runtimeRevision=${TAITO_REVISION}" \
      -o /out/taito-go ./cmd/taito

# The MySQL client of Oracle, which has the --ssl-mode option that taito
# uses. Oracle has Debian packages for amd64 only, so the programs come from
# its image, which has both architectures.
FROM mysql:8.4@sha256:32e5836cf9530d670b55a27114f647c7d6bca27efacb87b47f83b41e7362c378 AS mysql

# system is base without taito, so that a new taito does not install the
# provider tools again.
FROM debian:13-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0 AS system
ARG TARGETARCH
# The versions of the tools. docker/tools/versions prints the installed
# ones; keep the images of test/integration in step with these.
ARG KUBECTL_VERSION=1.37.3
ARG HELM_VERSION=4.3.3
ARG TERRAFORM_VERSION=1.17.3
ARG POSTGRESQL_VERSION=18
# The SHA-256 of each download, so that the image does not trust a checksum
# from the server that serves the file. Copy them from the publisher when
# you change a version: dl.k8s.io/release/vVERSION/bin/linux/ARCH/kubectl.sha256,
# get.helm.sh/helm-vVERSION-linux-ARCH.tar.gz.sha256sum and
# releases.hashicorp.com/terraform/VERSION/terraform_VERSION_SHA256SUMS.
ARG KUBECTL_SHA256_AMD64=9a1b55af2795b25dd288dbef62387db9b5530087ab918d28c6ad067f2e3cb07c
ARG KUBECTL_SHA256_ARM64=da160b41491cc5c5e575d78bb665810fb900f70fad666d834094b24ec56d304f
ARG HELM_SHA256_AMD64=6cdf79e68da335e67f615c89c9ff090ff4733dbfef5ee8fd5f93ffbdd7460656
ARG HELM_SHA256_ARM64=4df87b2eb63600185b960efb3eb16524e4cc50a0165555943639fae4ca462637
ARG TERRAFORM_SHA256_AMD64=c020da3e2b9e6ab1484119034bfe4233aa2b1669fc10e2455edded020ccd0510
ARG TERRAFORM_SHA256_ARM64=f776c79bfd8ab9c2ddef36a2a2c27b8b44f9cd0ab56f7e6ce1e39e5884a985db
LABEL org.opencontainers.image.title="taito-tools" \
      org.opencontainers.image.source="https://github.com/TaitoUnited/taito-go" \
      org.opencontainers.image.description="Taito CLI and the tools that its commands run"
# The install script is mounted, not copied: the image does not need it.
RUN --mount=type=bind,source=docker/tools/install,target=/usr/local/bin/taito-tools-install \
    taito-tools-install base

FROM system AS base
COPY --link --from=mysql /usr/bin/mysql /usr/bin/mysqldump /usr/local/bin/
COPY --link docker/tools/versions /usr/local/bin/taito-tools-versions
COPY --link --from=build /out/ /usr/local/bin/
# taito-go in the image runs the tools of the image. The AWS CLI prints
# without a pager.
ENV TAITO_TOOLS=host AWS_PAGER=""
WORKDIR /project

# The stages that install the tools of one provider. Only /stage of each
# goes into the variants.
FROM system AS gcp-tools
ARG TARGETARCH
ARG CLOUD_SQL_PROXY_VERSION=2.28.2
# Google publishes no checksum files, only the SHA-256 of each binary in
# the notes of the release on GitHub
# (github.com/GoogleCloudPlatform/cloud-sql-proxy/releases): copy both from
# there when you change the version.
ARG CLOUD_SQL_PROXY_SHA256_AMD64=e7270ee200aa080fe75f435bc2ccea45b018b5a68c9540f4e8c4b312e767cf48
ARG CLOUD_SQL_PROXY_SHA256_ARM64=34679c7d1f81dd83e9ee0748c3c8924c32d8f63e81e7cd5e3b730ec5792b50d2
RUN --mount=type=bind,source=docker/tools/install,target=/usr/local/bin/taito-tools-install \
    taito-tools-install gcp

FROM system AS aws-tools
ARG TARGETARCH
ARG AWS_CLI_VERSION=2.43.4
# The installer is checked against its PGP signature with the key of the
# AWS CLI Team, docker/tools/aws-cli.asc, as AWS publishes it in "Installing
# or updating to the latest version of the AWS CLI". The install script
# also checks the fingerprint of the key.
RUN --mount=type=bind,source=docker/tools/install,target=/usr/local/bin/taito-tools-install \
    --mount=type=bind,source=docker/tools/aws-cli.asc,target=/usr/local/share/taito-tools/aws-cli.asc \
    taito-tools-install aws

FROM system AS azure-tools
ARG TARGETARCH
ARG KUBELOGIN_VERSION=0.2.22
# From kubelogin-linux-ARCH.zip.sha256 of the release on GitHub.
ARG KUBELOGIN_SHA256_AMD64=716cbcb1880bca8f0e976b8917d06fcfe04de2c1e737eaaabbb26e2782330119
ARG KUBELOGIN_SHA256_ARM64=306a31d80af443d06fb71e04d2feaf65a6c9cf2e7e806e87b895b77fe2093ea6
RUN --mount=type=bind,source=docker/tools/install,target=/usr/local/bin/taito-tools-install \
    taito-tools-install azure

FROM base AS gcp
COPY --link --from=gcp-tools /stage/ /

FROM base AS aws
COPY --link --from=aws-tools /stage/ /

FROM base AS azure
COPY --link --from=azure-tools /stage/ /

FROM base AS all
COPY --link --from=gcp-tools /stage/ /
COPY --link --from=aws-tools /stage/ /
COPY --link --from=azure-tools /stage/ /
