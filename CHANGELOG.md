# Release notes

The notable changes of each release of Taito CLI, the Go version. `taito version --notes` prints this file. The release notes of Taito CLI 1.x, the Bash version, are in [`legacy/CHANGELOG.md`](legacy/CHANGELOG.md) and in the [taito-cli repository](https://github.com/TaitoUnited/taito-cli).

This project adheres to [Semantic Versioning](https://semver.org/). The first release of the Go version is 2.0.0.

## Unreleased

The first release of the Go version, a rewrite of Taito CLI 1.x. It still runs the 1.x commands of existing projects through its compatibility runtime, so projects can move over one step at a time; see [Migrate to the Go version](https://taitounited.github.io/taito-go/legacy/migrate/).

### Configuration

- Projects are configured in `taito.yaml`, which is validated with line and column errors, instead of `taito-config.sh`, a shell script. `taito config validate` checks every environment, and `taito config explain` shows what an environment resolves to.
- Environments are `environments` entries merged onto the base settings, instead of `case $taito_env` blocks. Patterns such as `pr-*` cover the environments that CI creates by name, with `extends` and the `${env.name}` and `${env.suffix}` variables.
- Typed sections configure databases, secrets, images, deployments (Terraform modules, Helm releases and workflows), Kubernetes, Cloud Run, Docker Compose, links, tools and tasks.
- `taito config migrate` converts a `taito-config.sh` to `taito.yaml` by running it for each environment; `taito config import` drafts one without running it. What only the 1.x plugins read stays in the `legacy` section.

### Commands

- Commands are grouped by tool and take the environment as `--env`, such as `taito database connect --env dev app` for `taito db connect:app:dev`. A command without `--env` runs in `local` and never reaches a remote provider.
- `--plan` prints the commands that a command would run, and `--output json` gives machine-readable output, on the commands that support them.
- `taito doctor` checks the tools that the project needs, and `--strict` compares their versions with `tools.versions`.
- Project tasks in `taito.yaml` replace `package.json` and `Makefile` scripts as custom commands.
- The 1.x command names keep working: a command that is not a Go command runs in the compatibility runtime, and in a project without `taito-config.sh` or a `legacy` section the most used short names, such as `taito start`, run their Go commands. In the Go commands `-o` is `--output`, not the 1.x organization option.

### Tools

- `taito` runs on the host and runs each tool either from the `PATH` or in the `taito-tools` image (container mode), as each developer chooses in `~/.taito/settings.yaml`.

### Plugins and extensions

- Version 2 plugins are manifests (`taito-plugin.yaml`) with steps, hooks, tasks and typed settings, written in any language, instead of Bash handler files and `taito::call_next`. Remote plugins are pinned to a tag, commit or checksum. `taito extension migrate` drafts a version 2 plugin from a Bash extension.
- The Go module path of the extension SDK is `github.com/TaitoUnited/taito-go`: extensions that import `pkg/ext` change their imports from `github.com/TaitoUnited/taito-cli/pkg/ext` to `github.com/TaitoUnited/taito-go/pkg/ext`.
