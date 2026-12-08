# syntax=docker/dockerfile:1
#
# The taito-tools image: taito and the tools that its commands run. In
# container mode taito runs each tool in this image, and CI/CD runs taito
# itself in it. Build it with docker/tools/build from the repository root.
#
# Targets: base (Docker client, kubectl, Helm, Terraform, database clients),
# gcp, aws and azure (base and the tools of one provider), and all.

# The Go version comes from release/go-version: docker/tools/build and the
# workflow pass it. A build without it fails.
ARG GO_VERSION
ARG DEBIAN_VERSION=13
ARG MYSQL_VERSION=8.4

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
      -o /out/taito ./cmd/taito

# The MySQL client of Oracle, which has the --ssl-mode option that taito
# uses. Oracle has Debian packages for amd64 only, so the programs come from
# its image, which has both architectures.
FROM mysql:${MYSQL_VERSION} AS mysql

FROM debian:${DEBIAN_VERSION}-slim AS base
ARG TARGETARCH
# The versions of the tools. docker/tools/versions prints the installed
# ones; keep the images of test/integration in step with these.
ARG KUBECTL_VERSION=1.37.3
ARG HELM_VERSION=4.3.3
ARG TERRAFORM_VERSION=1.17.3
ARG POSTGRESQL_VERSION=18
LABEL org.opencontainers.image.title="taito-tools" \
      org.opencontainers.image.source="https://github.com/TaitoUnited/taito-go" \
      org.opencontainers.image.description="Taito CLI and the tools that its commands run"
COPY docker/tools/install /usr/local/lib/taito-tools/install
RUN /usr/local/lib/taito-tools/install base
COPY --from=mysql /usr/bin/mysql /usr/bin/mysqldump /usr/local/bin/
COPY --from=build /out/taito /usr/local/bin/taito
COPY docker/tools/versions /usr/local/bin/taito-tools-versions
# taito in the image runs the tools of the image.
ENV TAITO_TOOLS=host
WORKDIR /project

FROM base AS gcp
ARG TARGETARCH
ARG CLOUD_SQL_PROXY_VERSION=2.28.2
RUN /usr/local/lib/taito-tools/install gcp

FROM base AS aws
ARG TARGETARCH
ARG AWS_CLI_VERSION=2.43.4
RUN /usr/local/lib/taito-tools/install aws

FROM base AS azure
ARG TARGETARCH
ARG KUBELOGIN_VERSION=0.2.22
RUN /usr/local/lib/taito-tools/install azure

FROM base AS all
ARG TARGETARCH
ARG CLOUD_SQL_PROXY_VERSION=2.28.2
ARG AWS_CLI_VERSION=2.43.4
ARG KUBELOGIN_VERSION=0.2.22
RUN /usr/local/lib/taito-tools/install gcp aws azure
