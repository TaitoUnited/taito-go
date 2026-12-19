# Fixture: a project of Taito CLI (Bash) on Kubernetes

A small project as the Bash version configures one on Google Kubernetes Engine, modelled on full-stack-template: the `kubectl` and `helm` plugins, a Helm chart in `scripts/helm` with values that `scripts/helm.yaml` reads from the settings, a values file per label (`scripts/helm-debug.yaml`), Sqitch migrations, and a database reached through a TCP proxy pod of the namespace `db-proxy` with TLS client certificates that the environment copies from the namespace `common`. `scripts/ci.sh` runs the commands of a CI/CD pipeline.

`TestMigratedKubernetesProject` of the end-to-end suite copies it, migrates the copy with `taito-go config migrate --write`, does the checklist by hand, removes the configuration of the Bash version and runs the migrated project on the cluster of the sandbox, where it creates the database, the proxy and the namespaces itself. Nothing here is run by the Bash version.
