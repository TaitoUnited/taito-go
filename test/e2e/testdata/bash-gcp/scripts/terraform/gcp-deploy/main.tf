# The Cloud Run service of one environment, as a project of Taito CLI
# (Bash) deploys it: the input variables are settings of taito-config.sh,
# and the rest comes from scripts/terraform.yaml, which the terraform
# plugin renders to scripts/terraform-merged.json.tmp.

terraform {
  required_version = ">= 1.9"
  backend "gcs" {}
  required_providers {
    google = { source = "hashicorp/google", version = "~> 6.0" }
  }
}

variable "taito_project" { type = string }
variable "taito_env" { type = string }
variable "taito_zone" { type = string }
variable "taito_namespace" { type = string }
variable "taito_provider_region" { type = string }
variable "taito_container_registry" { type = string }
variable "db_database_instance" { type = string }

# Empty until the first deploy: the service then runs a public sample image.
variable "taito_image_tag" {
  type    = string
  default = ""
}

locals {
  settings   = jsondecode(file("${path.root}/../../terraform-merged.json.tmp"))["settings"]
  name       = "${var.taito_project}-${var.taito_env}"
  image      = var.taito_image_tag == "" ? "us-docker.pkg.dev/cloudrun/container/hello" : "${var.taito_container_registry}/${var.taito_project}-server:${var.taito_image_tag}"
  connection = "${var.taito_zone}:${var.taito_provider_region}:${var.db_database_instance}"

  # The gcp-secrets plugin names a secret NAMESPACE_NAME, with the dot of
  # the property as an underscore.
  secrets = {
    for key, name in local.settings["secrets"] :
    key => "${var.taito_namespace}_${replace(name, ".", "_")}"
  }
}

provider "google" {
  project        = var.taito_zone
  region         = var.taito_provider_region
  default_labels = { "managed-by" = "taito-e2e", "taito-env" = var.taito_env }
}

resource "google_service_account" "server" {
  account_id   = local.name
  display_name = "taito-e2e ${local.name} server"
}

resource "google_project_iam_member" "sql" {
  project = var.taito_zone
  role    = "roles/cloudsql.client"
  member  = "serviceAccount:${google_service_account.server.email}"
}

resource "google_secret_manager_secret_iam_member" "secrets" {
  for_each  = local.secrets
  secret_id = each.value
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.server.email}"
}

resource "google_cloud_run_v2_service" "server" {
  name                = "${local.name}-server"
  location            = var.taito_provider_region
  deletion_protection = false
  ingress             = "INGRESS_TRAFFIC_ALL"

  scaling {
    min_instance_count = 0
  }

  template {
    service_account = google_service_account.server.email

    scaling {
      max_instance_count = 1
    }

    volumes {
      name = "cloudsql"
      cloud_sql_instance {
        instances = [local.connection]
      }
    }

    containers {
      image = local.image

      volume_mounts {
        name       = "cloudsql"
        mount_path = "/cloudsql"
      }

      env {
        name  = "APP_ENV"
        value = var.taito_env
      }
      env {
        # TestMigratedProject adds the setting to the migrated project.
        name  = "RELEASE"
        value = lookup(local.settings, "release", "")
      }
      env {
        name  = "GREETING"
        value = local.settings["greeting"]
      }
      env {
        name  = "DATABASE_SOCKET"
        value = "/cloudsql/${local.connection}"
      }
      env {
        name  = "DATABASE_NAME"
        value = local.settings["database"]
      }
      env {
        name  = "DATABASE_USER"
        value = local.settings["appUser"]
      }
      env {
        name = "DATABASE_PASSWORD"
        value_source {
          secret_key_ref {
            secret  = local.secrets["databasePassword"]
            version = "latest"
          }
        }
      }
      env {
        name = "SESSION_SECRET"
        value_source {
          secret_key_ref {
            secret  = local.secrets["session"]
            version = "latest"
          }
        }
      }
    }
  }

  depends_on = [
    google_project_iam_member.sql,
    google_secret_manager_secret_iam_member.secrets,
  ]
}

output "url" {
  value = google_cloud_run_v2_service.server.uri
}

resource "google_cloud_run_v2_service_iam_member" "public" {
  name     = google_cloud_run_v2_service.server.name
  location = google_cloud_run_v2_service.server.location
  role     = "roles/run.invoker"
  member   = "allUsers"
}
