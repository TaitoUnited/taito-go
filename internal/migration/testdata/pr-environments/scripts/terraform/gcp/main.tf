terraform {
  backend "gcs" {}
}

variable "taito_project" { type = string }
variable "taito_env" { type = string }
variable "taito_target_env" { type = string }
variable "taito_zone" { type = string }
variable "taito_provider_region" { type = string }
variable "taito_branch" { type = string }

locals {
  settings = jsondecode(file("${path.root}/../../terraform-merged.json.tmp"))["settings"]
}
