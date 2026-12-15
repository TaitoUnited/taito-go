# Taito CLI

> Taito is a Finnish word meaning "ability" or "skill".

Taito CLI gives every project the same set of commands for local development, environments, databases, secrets and deployments, whatever the technology or infrastructure underneath. Developers and CI/CD pipelines run the same familiar commands from project to project.

This repository is the **Go version** of Taito CLI: one binary, `taito-go`, configured by a validated `taito.yaml` file. It is named `taito-go` so that it can be installed next to Taito CLI (Bash), which stays `taito`; it becomes `taito` when 1.x is retired. It runs its commands with the tools installed on your computer, or with those of the `taito-tools` image. It does not run the Bash version projects (`taito-config.sh`): `taito-go config migrate` converts a project once, and until then the project keeps using `taito`. The Bash version, the Bash version, lives in the [taito-cli repository](https://github.com/TaitoUnited/taito-cli) and is documented at <https://taitounited.github.io/taito-cli/>.

## Documentation

The documentation site is in [`docs/`](docs/). Start with:

- [What is Taito CLI](docs/src/content/docs/start/what-is-taito.mdx)
- [Installation](docs/src/content/docs/start/installation.mdx) and [Quick start](docs/src/content/docs/start/quick-start.mdx)
- [Write taito.yaml](docs/src/content/docs/guides/configure/write-taito-yaml.mdx)
- [Migrate from the Bash version](docs/src/content/docs/legacy/migrate.mdx)
- [CLI reference](docs/src/content/docs/reference/cli/index.mdx) and [taito.yaml reference](docs/src/content/docs/reference/config/index.mdx)

To build and preview the site, see [docs/README.md](docs/README.md).

## Status

The Go version is a preview: most of it has been verified with Go tests, mocked tools and backends in local containers only. [REMAINING-WORK.md](REMAINING-WORK.md) lists what is left before it replaces Taito CLI (Bash), including the known product gaps.

## Development

Build and check with Go (the version in `go.mod`):

```sh
make build
./bin/taito-go --help
make verify
```

See the contributor guide: [Development setup](docs/src/content/docs/contributing/development-setup.mdx), [Architecture](docs/src/content/docs/contributing/architecture.mdx), [Testing](docs/src/content/docs/contributing/testing.mdx), [Writing documentation](docs/src/content/docs/contributing/writing-documentation.mdx) and [Release process](docs/src/content/docs/contributing/release-process.mdx).

## License

Taito CLI is licensed under the [MIT license](LICENSE) and maintained by [Taito United](https://www.taitounited.fi/).
