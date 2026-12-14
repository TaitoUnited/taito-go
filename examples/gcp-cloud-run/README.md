# Example: Cloud Run, Cloud SQL and Secret Manager

A small project on Google Cloud that the end-to-end suite of this repository runs against a real sandbox project:

- a Go server on Cloud Run, built with Docker Bake and pushed to Artifact Registry
- a PostgreSQL database on a shared Cloud SQL instance, with a manager and an app user
- three generated secrets in Secret Manager
- Terraform for what the environments share (`infra/shared`) and for one environment (`infra/app`)
- the environments `dev` and `pr-*`

The names of the sandbox are in `variables` and `secretDefaults` of `taito.yaml`. To run the example in another Google Cloud project, change them there and in `docker-bake.hcl`.

## What it needs

- `gcloud`, `terraform`, `docker` with Buildx, `psql` and `cloud-sql-proxy` on `PATH`
- a Google Cloud project with the Cloud Run, Artifact Registry, Secret Manager, Cloud SQL Admin, IAM and Cloud Storage APIs enabled
- a bucket for the Terraform state, named in `variables.STATE_BUCKET`
- Docker signed in to the registry: `gcloud auth configure-docker europe-north1-docker.pkg.dev`

## Run it

The shared infrastructure once. The Cloud SQL instance takes about ten minutes:

```sh
taito-go deploy --env dev --yes shared
```

An environment: its secrets, its database and users, and the service with a sample image.

```sh
taito-go environment apply --env dev
```

Build, migrate and deploy:

```sh
taito-go image bake --image-tag v1 server
taito-go db deploy:dev
taito-go deploy:dev v1
```

Look at it:

```sh
taito-go status:dev
taito-go secret show:dev session-secret
taito-go db connect:dev
```

A pull request environment works the same with a name such as `pr-12`. Remove what is deployed, or the whole environment:

```sh
taito-go down:pr-12
taito-go environment destroy --env pr-12 --databases --database-users --secrets
```

## The end-to-end suite

`make test-e2e-gcp` creates a pull request environment with a name of its own, deploys the server, checks that it answers with its variable, its secret and a row from the database, and destroys the environment again. It is not part of `make verify`.

It reaches Google Cloud only through the gcloud directory `~/.config/gcloud-taito-go`, checks that the directory is set to the sandbox project and its test service account, and skips when the directory has no credentials. To set the directory up:

```sh
export CLOUDSDK_CONFIG="$HOME/.config/gcloud-taito-go"
gcloud auth login
gcloud config set project taito-teemu-sandbox
gcloud config set auth/impersonate_service_account taito-e2e@taito-teemu-sandbox.iam.gserviceaccount.com
gcloud auth application-default login --impersonate-service-account=taito-e2e@taito-teemu-sandbox.iam.gserviceaccount.com
```

## What costs money

The Cloud SQL instance is the only resource that costs while idle, roughly 10 € a month. `taito-go deploy --env dev shared` has no counterpart that destroys it; run `terraform destroy` in `infra/shared` to remove it.
