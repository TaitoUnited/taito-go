# Fixture: a project of Taito CLI (Bash) on Google Cloud

A small project as the Bash version configures one, modelled on full-stack-template: `taito-config.sh` sources `scripts/taito/`, the Compose file and the Terraform module read `taito_*` settings, `package.json` has `taito-*` scripts and the CI workflow runs in a `taito-cli` image.

`TestMigratedProject` of the end-to-end suite copies it, migrates the copy with `taito-go config migrate --write`, removes the configuration of the Bash version and runs the migrated project in the sandbox of `examples/gcp-cloud-run`, whose shared infrastructure (the registry, the database server and the state bucket) it uses. Nothing here is run by the Bash version.
