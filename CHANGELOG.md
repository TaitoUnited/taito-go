# Release notes

The notable changes of each release of Taito CLI, the Go version. `taito-go version --notes` prints this file. The release notes of Taito CLI 1.x, the Bash version, are in [`legacy/CHANGELOG.md`](legacy/CHANGELOG.md) and in the [taito-cli repository](https://github.com/TaitoUnited/taito-cli).

This project adheres to [Semantic Versioning](https://semver.org/). The Go version has version numbers of its own, starting from 1.0.0; they do not continue the 0.x version numbers of the Bash version.

## 1.0.0-preview.1

The first preview release of the Go version, a rewrite of Taito CLI 1.x. It still runs the 1.x commands of existing projects through its compatibility runtime, so projects can move over one step at a time; see [Migrate to the Go version](https://taitounited.github.io/taito-go/legacy/migrate/).

The command is `taito-go`, so that it can be installed next to Taito CLI 1.x, which stays `taito`, and each project can use either one; see [Use both versions side by side](https://taitounited.github.io/taito-go/legacy/migrate/#use-both-versions-side-by-side). It becomes `taito` when Taito CLI 1.x is retired.

### Configuration

- Projects are configured in `taito.yaml`, which is validated with line and column errors, instead of `taito-config.sh`, a shell script. `taito-go config validate` checks every environment, and `taito-go config explain` shows what an environment resolves to.
- Environments are `environments` entries merged onto the base settings, instead of `case $taito_env` blocks. Patterns such as `pr-*` cover the environments that CI creates by name, with `extends` and the `${env.name}` and `${env.suffix}` variables.
- Typed sections configure databases, secrets, images, deployments (Terraform modules, Helm releases and workflows), Kubernetes, Cloud Run, Docker Compose, links, tools and tasks.
- `taito-go config migrate` moves a project of Taito CLI (Bash) to the Go version. It runs `taito-config.sh` for each environment and writes a `taito.yaml` that needs nothing of the Bash version: sections for databases, secrets, links, Docker Compose, Kubernetes, images and deployments, `variables` for the settings that project files read, and tasks for the `package.json` scripts and test suites that the Bash version ran as commands. With `--write`, in a clean Git work tree, it also edits the Compose files, values files, shell scripts, `package.json` and GitHub workflows that read settings or run `taito`, and writes a checklist of what is left for a person to `.taito/migration-checklist.md`. `--check` compares what the migrated project gives its Compose files, Terraform modules, Helm values, secrets, databases and links with what `taito-config.sh` gave them, and exits with 1 on a difference that `--accept` does not name. Environments that the Bash version sets up by name become patterns such as `pr-*`; the `f-*` and `h-*` branch environments that only the generic files of the project template set up are left out unless `--include-template-patterns` is given. `taito-go config validate` warns while a `legacy` section or a `taito-config.sh` remains. `taito-go config import` drafts a file without running the script. See [Migrate to the Go version](https://taitounited.github.io/taito-go/legacy/migrate/).
- `secretDefaults` names the store of the secrets, and the settings that they share, once for the project and per environment, with `${secret.name}`, `${secret.group}` and `${secret.property}` in templates, so that a secret needs only its name. `taito-go config migrate` writes it when the secrets of an environment follow one pattern and resolve to the same stores, and `config explain` shows each secret resolved. Secret names need no `.PROPERTY` suffix; migrated projects keep the 1.x names.
- `variables` holds the values that the files of a project read and `taito.yaml` has no setting for, such as a domain name, per environment. Settings read one as `${var.NAME}`, and Docker Compose, tasks and plugins get them as environment variables, with a fixed set of `TAITO_*` values (`TAITO_PROJECT`, `TAITO_ENV`, `TAITO_IMAGE_TAG`, `TAITO_COMPOSE_PROJECT`, `TAITO_NAMESPACE` and `TAITO_DATABASE_<DATABASE>_HOST`, `_PORT`, `_NAME` and `_USER`). `taito-go config explain` prints each with where its value comes from, and `taito-go config validate` warns about a variable that looks like a credential and about a Compose file that reads a variable that nothing sets.
- Terraform modules get input variables from `taito.yaml`: `variables` (lists and mappings as JSON), `projectVariables`, `secretVariables`, which plans never print, and the `TAITO_*` values as `var.taito_*`. `backend` gives the backend settings, so a project needs no backend file per environment.
- `render` under a Terraform module or a Helm release merges YAML values files, replaces `${NAME}` with variables and `TAITO_*` values, and passes the result to the tool as a temporary file, which `--plan` names.
- `name` names the project, and settings use it as `${project.name}`. Organization defaults (`defaults.organization`), `~/.taito/defaults.yaml` and `taito.user.yaml` add settings under and over `taito.yaml`; CI/CD reads only `taito.yaml` and the organization defaults.

### Commands

- Commands are grouped by tool and take the environment as `--env`, such as `taito-go database connect --env dev app` for `taito db connect:app:dev`. A command without `--env` runs in `local` and never reaches a remote provider.
- `--plan` prints the commands that a command would run, and `--output json` gives machine-readable output, on the commands that support them.
- `taito-go doctor` checks the tools that the project needs, and `--strict` compares their versions with `tools.versions`.
- Project tasks in `taito.yaml` replace `package.json` and `Makefile` scripts as custom commands. Tasks get the variables of `taito.yaml` and the `TAITO_*` values. A task with `compose` runs in a service of a Compose file, with `docker compose run` or `exec`, and `secretFiles` gives a task secrets as files in a private temporary directory, `TAITO_SECRET_FILES`, that is removed when the task ends.
- `taito-go compose` runs local development, and deploys to a server over SSH with `compose.host`, with the secrets copied to the server.
- `taito-go secret generate` and `taito-go secret remove` manage the secrets of an environment in their stores, including AWS and plugin stores; `taito-go environment destroy --secrets` removes them with the environment. The `generate` types `file`, `htpasswd`, `htpasswd-plain` and `csrkey` store a file, an htpasswd file and the private key of a certificate request. The Bash methods `template` and `copy/` have no type.
- `taito-go secret export --env ENV --dir DIR` writes secrets to files with mode 0600 for a CI/CD job. It refuses a directory that others can read, and one in a Git working tree that Git does not ignore.
- `taito-go environment apply` first generates the secrets that have a `generate` setting and no value, then creates the databases with `create: true`, with their users and the SQL file of `initFile`, and then runs its workflow. It changes nothing that exists, shows each step in `--plan`, and skips them with `--skip-secrets` and `--skip-databases`. `taito-go environment destroy --databases` drops those databases, and `--database-users` their users.
- `taito-go environment down` runs the workflow of `deployments.lifecycle.down`, which removes what is deployed and keeps the environment, its secrets and its databases.
- `taito-go database` creates database users, and connects through a Cloud SQL proxy, a bastion tunnel or SSH. `database users --drop` drops the users of a dropped database.
- `databases.NAME.migrate` names a task for each `taito-go database migrate` command, for projects that migrate with a tool other than Sqitch. The task gets the connection as `TAITO_DATABASE_*` variables, with the proxy of a remote database running. `database migrate status` and `verify` are new. Migrations connect as the manager of the database when `roles.manager` has a password setting.
- `taito-go zone apply`, `destroy`, `init`, `status` and `doctor` run the workflows of an infrastructure zone.
- Terraform state and `backendConfigs` paths are relative to the project root, and `--image-tag` reaches Terraform modules and Docker Bake through `imageTagVariable`.
- The 1.x command names keep working: a command that is not a Go command runs in the compatibility runtime, and in a project without `taito-config.sh` or a `legacy` section the most used short names, such as `taito-go start`, run their Go commands. In the Go commands `-o` is `--output`, not the 1.x organization option.

### Tools

- `taito-go` runs on the host and runs each tool either from the `PATH` or in the `taito-tools` image (container mode), as each developer chooses in `~/.taito/settings.yaml`. The image comes in variants per cloud, chosen from the clouds that the project uses.
- Output is styled in a terminal, with plain ASCII outside UTF-8 locales and no colours with `NO_COLOR`.

### Plugins and extensions

- Version 2 plugins are manifests (`taito-plugin.yaml`) with steps, hooks, tasks and typed settings, written in any language, instead of Bash handler files and `taito::call_next`. Remote plugins are pinned to a tag, commit or checksum. `taito-go extension migrate` drafts a version 2 plugin from a Bash extension.
- Plugins add commands, hooks around the Go commands, steps in the `deploy`, `environment` and `zone` workflows, and secret stores. `taito-go extension fetch` downloads remote plugins and the git and archive extensions of 1.x projects.
- The Go module path of the extension SDK is `github.com/TaitoUnited/taito-go`: extensions that import `pkg/ext` change their imports from `github.com/TaitoUnited/taito-cli/pkg/ext` to `github.com/TaitoUnited/taito-go/pkg/ext`.
