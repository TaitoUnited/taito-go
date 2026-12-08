# UpCloud plugin

Authenticates to UpCloud Kubernetes with an UpCloud API token and `upctl`.
The token is asked for `taito auth` and for commands that run Terraform, and is
passed to the later steps as `UPCLOUD_TOKEN`.
