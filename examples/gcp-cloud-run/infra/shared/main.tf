# What every environment of the example shares: the image repository and
# the database server. The administrator password goes to Secret Manager,
# where taito.yaml names it as the secret pg-master.

terraform {
  required_version = ">= 1.9"
  backend "gcs" {}
  required_providers {
    google = { source = "hashicorp/google", version = "~> 6.0" }
    random = { source = "hashicorp/random", version = "~> 3.6" }
  }
}

variable "project" { type = string }
variable "region" { type = string }
variable "sql_instance" { type = string }

provider "google" {
  project        = var.project
  region         = var.region
  default_labels = { "managed-by" = "taito-e2e" }
}

resource "google_artifact_registry_repository" "images" {
  repository_id = "taito-e2e"
  location      = var.region
  format        = "DOCKER"
}

resource "google_sql_database_instance" "postgres" {
  name                = var.sql_instance
  database_version    = "POSTGRES_17"
  region              = var.region
  deletion_protection = false

  settings {
    tier              = "db-f1-micro"
    edition           = "ENTERPRISE"
    availability_type = "ZONAL"
    disk_size         = 10
    disk_autoresize   = false
    user_labels       = { "managed-by" = "taito-e2e" }

    # No authorized networks: clients connect through the Cloud SQL proxy
    # or the Cloud Run connection.
    ip_configuration {
      ipv4_enabled = true
    }

    backup_configuration {
      enabled = false
    }
  }
}

resource "random_password" "master" {
  length  = 32
  special = false
}

resource "google_sql_user" "master" {
  name     = "postgres"
  instance = google_sql_database_instance.postgres.name
  password = random_password.master.result
}

resource "google_secret_manager_secret" "master" {
  secret_id = "taito-e2e-pg-master"

  replication {
    auto {}
  }
}

resource "google_secret_manager_secret_version" "master" {
  secret      = google_secret_manager_secret.master.id
  secret_data = random_password.master.result
}

output "sql_connection_name" {
  value = google_sql_database_instance.postgres.connection_name
}
