# One environment of the example: a Cloud Run service that reads its
# secrets from Secret Manager and connects to the shared database server.
# taito-go environment apply creates the secrets and the database first.

terraform {
  required_version = ">= 1.9"
  backend "gcs" {}
  required_providers {
    google = { source = "hashicorp/google", version = "~> 6.0" }
  }
}

variable "project" { type = string }
variable "region" { type = string }
variable "env" { type = string }
variable "registry" { type = string }
variable "sql_instance" { type = string }
variable "greeting" { type = string }
variable "secret_prefix" { type = string }

# Empty until the first deploy: the service then runs a public sample image.
variable "image_tag" {
  type    = string
  default = ""
}

locals {
  name       = "taito-e2e-${var.env}"
  image      = var.image_tag == "" ? "us-docker.pkg.dev/cloudrun/container/hello" : "${var.registry}/server:${var.image_tag}"
  connection = "${var.project}:${var.region}:${var.sql_instance}"
  database   = "taito_e2e_${var.env}"
}

provider "google" {
  project        = var.project
  region         = var.region
  default_labels = { "managed-by" = "taito-e2e", "taito-env" = var.env }
}

resource "google_service_account" "server" {
  account_id   = local.name
  display_name = "taito-e2e ${var.env} server"
}

resource "google_project_iam_member" "sql" {
  project = var.project
  role    = "roles/cloudsql.client"
  member  = "serviceAccount:${google_service_account.server.email}"
}

resource "google_secret_manager_secret_iam_member" "secrets" {
  for_each  = toset(["db-app-password", "session-secret"])
  secret_id = "${var.secret_prefix}-${each.key}"
  role      = "roles/secretmanager.secretAccessor"
  member    = "serviceAccount:${google_service_account.server.email}"
}

resource "google_cloud_run_v2_service" "server" {
  name                = "${local.name}-server"
  location            = var.region
  deletion_protection = false
  ingress             = "INGRESS_TRAFFIC_ALL"

  # Written out, since Cloud Run reports it and Terraform would otherwise
  # see a change on every plan.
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
        value = var.env
      }
      env {
        name  = "GREETING"
        value = var.greeting
      }
      env {
        name  = "DATABASE_SOCKET"
        value = "/cloudsql/${local.connection}"
      }
      env {
        name  = "DATABASE_NAME"
        value = local.database
      }
      env {
        name  = "DATABASE_USER"
        value = "${local.database}_app"
      }
      env {
        name = "DATABASE_PASSWORD"
        value_source {
          secret_key_ref {
            secret  = "${var.secret_prefix}-db-app-password"
            version = "latest"
          }
        }
      }
      env {
        name = "SESSION_SECRET"
        value_source {
          secret_key_ref {
            secret  = "${var.secret_prefix}-session-secret"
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

# Anyone may call the service. Remove this for a service behind a load
# balancer or one that only other services call.
resource "google_cloud_run_v2_service_iam_member" "public" {
  name     = google_cloud_run_v2_service.server.name
  location = var.region
  role     = "roles/run.invoker"
  member   = "allUsers"
}
