variable "TAG" {
  default = "dev"
}

variable "REGISTRY" {
  default = "europe-north1-docker.pkg.dev/taito-teemu-sandbox/taito-e2e"
}

target "server" {
  context   = "server"
  platforms = ["linux/amd64"]
  tags      = ["${REGISTRY}/e2e-bash-server:${TAG}"]
  output    = ["type=registry"]
}
