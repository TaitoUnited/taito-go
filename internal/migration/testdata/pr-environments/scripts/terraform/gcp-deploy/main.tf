terraform {
  backend "gcs" {}
}

variable "taito_project" { type = string }
variable "taito_target_env" { type = string }
variable "taito_zone" { type = string }
variable "taito_build_image_tag" { type = string }
variable "taito_container_registry" { type = string }
