# Builds the variants of the taito-tools image in one build, so that they
# share the layers of base and of each provider (see the Dockerfile). Run it
# from the repository root; docker/tools/build and the tools-image workflow
# do:
#
#   GO_VERSION=1.27.5 docker buildx bake --file docker/tools/docker-bake.hcl --load base gcp
#
# The targets are base, gcp, aws, azure and all; the default builds them all.

# REPOSITORY is the image without a tag.
variable "REPOSITORY" {
  default = "taito-tools"
}

# VERSION, when set, tags each variant VARIANT-VERSION, such as base-1.0.0,
# and MOVING_TAGS adds the tag VARIANT. Without VERSION the tag is VARIANT.
variable "VERSION" {
  default = ""
}

variable "MOVING_TAGS" {
  default = false
}

# GO_VERSION is the version in release/go-version, without "go".
variable "GO_VERSION" {
  default = ""
}

variable "TAITO_VERSION" {
  default = "development"
}

variable "TAITO_REVISION" {
  default = ""
}

# GHA_CACHE, when set, is the prefix of the GitHub Actions cache scopes:
# each variant reads every scope and, unless GHA_CACHE_WRITE is false, writes
# its own.
variable "GHA_CACHE" {
  default = ""
}

variable "GHA_CACHE_WRITE" {
  default = true
}

variable "VARIANTS" {
  default = ["base", "gcp", "aws", "azure", "all"]
}

group "default" {
  targets = VARIANTS
}

target "tools" {
  name       = variant
  matrix     = { variant = VARIANTS }
  context    = "."
  dockerfile = "docker/tools/Dockerfile"
  target     = variant
  args = {
    GO_VERSION     = GO_VERSION
    TAITO_VERSION  = TAITO_VERSION
    TAITO_REVISION = TAITO_REVISION
  }
  tags = VERSION == "" ? ["${REPOSITORY}:${variant}"] : concat(
    ["${REPOSITORY}:${variant}-${VERSION}"],
    MOVING_TAGS ? ["${REPOSITORY}:${variant}"] : [],
  )
  # GitHub reads the source, description and licence of the package from
  # these. docker/tools/push-tags sets them on the multi-platform index too.
  annotations = VERSION == "" ? [] : [
    "manifest:org.opencontainers.image.source=https://github.com/TaitoUnited/taito-go",
    "manifest:org.opencontainers.image.description=Taito Go and the tools that its commands run",
    "manifest:org.opencontainers.image.licenses=MIT",
    "manifest:org.opencontainers.image.version=${VERSION}",
  ]
  cache-from = GHA_CACHE == "" ? [] : [for scope in VARIANTS : "type=gha,scope=${GHA_CACHE}-${scope}"]
  cache-to   = GHA_CACHE == "" || !GHA_CACHE_WRITE ? [] : ["type=gha,mode=max,scope=${GHA_CACHE}-${variant}"]
}
