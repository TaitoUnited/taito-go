variable "IMAGE_TAG" { default = "latest" }
variable "REGISTRY" { default = "local" }

target "server" {
  context = "server"
  tags = ["${REGISTRY}/server:${IMAGE_TAG}"]
}
