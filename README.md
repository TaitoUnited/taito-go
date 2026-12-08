# Taito CLI

> Taito is a Finnish word meaning "ability" or "skill".

Taito CLI gives every project the same set of commands for local development, environments, databases, secrets and deployments, whatever the technology or infrastructure underneath. Developers and CI/CD pipelines run the same familiar commands from project to project.

This repository is the **Go version** of Taito CLI: one binary, `taito`, configured by a validated `taito.yaml` file. It runs the Go commands with the tools installed on your computer, and still runs Taito CLI 1.x commands (`taito-config.sh` projects) through a compatibility runtime in the tools container, so existing projects keep working while they migrate. The Bash version, Taito CLI 1.x, lives in the [taito-cli repository](https://github.com/TaitoUnited/taito-cli) and is documented at <https://taitounited.github.io/taito-cli/>.

## Documentation

The documentation site is in [`www/`](www/). Start with:

- [What is Taito CLI](www/src/content/docs/start/what-is-taito.mdx)
- [Installation](www/src/content/docs/start/installation.mdx) and [Quick start](www/src/content/docs/start/quick-start.mdx)
- [Write taito.yaml](www/src/content/docs/guides/configure/write-taito-yaml.mdx)
- [Migrate from Taito CLI 1.x](www/src/content/docs/legacy/migrate.mdx)
- [CLI reference](www/src/content/docs/reference/cli/index.mdx) and [taito.yaml reference](www/src/content/docs/reference/config/index.mdx)

To build and preview the site, see [www/README.md](www/README.md).

## Status

The Go version is a preview: the binary is still built as `taito-go`, and it has been verified with Go tests and mocked tools only. [REMAINING-WORK.md](REMAINING-WORK.md) lists what is left before it replaces Taito CLI 1.x, including the known product gaps.

## Development

Build and check with Go (the version in `go.mod`):

```sh
make build
./bin/taito-go --help
make verify
```

See the contributor guide: [Development setup](www/src/content/docs/contributing/development-setup.mdx), [Architecture](www/src/content/docs/contributing/architecture.mdx), [Testing](www/src/content/docs/contributing/testing.mdx), [Writing documentation](www/src/content/docs/contributing/writing-documentation.mdx) and [Release process](www/src/content/docs/contributing/release-process.mdx).

## License

Taito CLI is licensed under the [MIT license](LICENSE) and maintained by [Taito United](https://www.taitounited.fi/).
