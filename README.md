# Taito Go

> Taito is a Finnish word meaning "ability" or "skill".

Taito Go gives every project the same set of commands for local development, environments, databases, secrets and deployments, whatever the technology or infrastructure underneath. Developers and CI/CD pipelines run the same familiar commands from project to project.

Taito Go is the **Go rewrite** of [Taito CLI](https://github.com/TaitoUnited/taito-cli): one binary, `taito-go`, configured by a validated `taito.yaml` file. It is named `taito-go` so that it can be installed next to Taito CLI (Bash), which stays `taito`. It runs its commands with the tools installed on your computer, or with those of the `taito-tools` image. It does not run the Bash version projects (`taito-config.sh`): `taito-go config migrate` converts a project once, and until then the project keeps using `taito`. The Bash version lives in the [taito-cli repository](https://github.com/TaitoUnited/taito-cli) and is documented at <https://taitounited.github.io/taito-cli/>.

## A first look

```sh
taito-go compose start --detach                  # run the project locally
taito-go database connect --env dev app          # open psql on the dev database
taito-go deploy --env dev --image-tag 1.4.2 app  # deploy the app to dev
taito-go kubernetes status --env dev             # check the workloads
```

Taito reads `taito.yaml` and the selected environment, plans the commands of the underlying tools (`docker`, `helm`, `terraform`, `kubectl`, `psql` and others) and runs them. Add `--plan` to a command, and it prints those tool commands without running them.

## Install

Download an archive for macOS or Linux from the [releases page](https://github.com/TaitoUnited/taito-go/releases) and follow [Installation](https://taitounited.github.io/taito-go/start/installation/). The archive installs `taito-go` only; it puts no command named `taito` on your `PATH`.

## Documentation

The documentation is at <https://taitounited.github.io/taito-go/>. Start with:

- [What is Taito Go](https://taitounited.github.io/taito-go/start/what-is-taito/)
- [Installation](https://taitounited.github.io/taito-go/start/installation/) and [Quick start](https://taitounited.github.io/taito-go/start/quick-start/)
- [Migrate from the Bash version](https://taitounited.github.io/taito-go/legacy/migrate/), for a project that uses Taito CLI (Bash)
- [Write taito.yaml](https://taitounited.github.io/taito-go/guides/configure/write-taito-yaml/)
- [Use Taito with AI agents](https://taitounited.github.io/taito-go/guides/ai-agents/)
- [CLI reference](https://taitounited.github.io/taito-go/reference/cli/) and [taito.yaml reference](https://taitounited.github.io/taito-go/reference/config/)

The source of the site is in [`docs/`](docs/); to build and preview it, see [docs/README.md](docs/README.md).

## Status

Taito Go is in preview: the releases are `1.0.0-preview.N`, and commands and configuration can still change before 1.0.0. The [release notes](CHANGELOG.md) list what each preview changes.

- **Verified against the real service:** Docker Compose, Kubernetes with Helm, and Google Cloud (Cloud Run, GKE, Cloud SQL, Secret Manager, Terraform), with PostgreSQL. The migration from the Bash version is verified the same way.
- **Experimental:** AWS, Azure, DigitalOcean, OpenShift and Linux hosts over SSH. They are tested with mocked tools and with backends in local containers, which proves that Taito calls the tools as intended, but not that every call works against the real service. See [Provider status](https://taitounited.github.io/taito-go/concepts/providers-and-plugins/#provider-status).

Report problems as [issues](https://github.com/TaitoUnited/taito-go/issues), and security problems as [SECURITY.md](SECURITY.md) says.

## Development

Build and check with Go (the version in `go.mod`):

```sh
make build
./bin/taito-go --help
make verify
```

See the contributor guide: [Development setup](docs/src/content/docs/contributing/development-setup.mdx), [Architecture](docs/src/content/docs/contributing/architecture.mdx), [Testing](docs/src/content/docs/contributing/testing.mdx), [Writing documentation](docs/src/content/docs/contributing/writing-documentation.mdx) and [Release process](docs/src/content/docs/contributing/release-process.mdx).

## License

Taito Go is licensed under the [MIT license](LICENSE) and maintained by [Taito United](https://www.taitounited.fi/).
