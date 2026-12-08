# Remaining work

What is left before the Go version of Taito CLI replaces 1.x. The Go version now lives in this repository, `TaitoUnited/taito-go`; the Bash version stays in `TaitoUnited/taito-cli`.

## 1. Verify in real projects

Everything was verified with Go tests, Bats sandboxes and mocked tools only.

- **Local commands first:** `doctor`, `config validate/explain/migrate`, `compose`, `task`, `links`, `database` against a local proxy. Follow the [development setup](www/src/content/docs/contributing/development-setup.mdx) page to run a build against a project.
- **Remote environments:** `environment apply/destroy`, `deploy`, `image`, `helm`, `terraform`, `kubernetes`, `cloud-run`, `secret`, on one non-production environment per provider that projects actually use.
- **Zones:** the 1.x `zone` commands through the compatibility runtime.
- **Secret handling:** compare against commit `53c1e752`, the last commit before the secret steps moved to Go.
- **One project with only `taito.yaml`:** convert it with `taito config migrate --write` and remove `taito-config.sh`.
- **Checks that need real systems:**
  - the GitHub Action (`action.yml`) argument splitting in a workflow run, and that step `env` values reach the container;
  - the tools-image contract check for `--plan` against the published images;
  - MySQL `database import` stopping at the first error.

## 2. Remove the 1.x runtime

- **Extension adapter (A6):** find out whether teams use extensions written outside this repository (`taito doctor` lists enabled extensions; search the organisation's repositories for `taito_extensions`, `taito_global_extensions` and the `taito-extension` topic). After one release with deprecation notices, decide when the adapter and the frozen Bash library go.
- **Delete the legacy code:** `legacy/bin`, `legacy/src`, `legacy/plugins`, the Bats suites (after porting their remaining cases to Go tests), `internal/bridge` and the depguard rule that allows importing it. Keep only what the extension adapter still needs, if A6 keeps it.
- **Port what still needs the 1.x runtime first:** zone commands, secret generation and rotation, user and organization defaults, PR and feature environments, plugin steps and hooks in the Go commands. See the product gaps below.
- **Drop the migration tooling** that the legacy tree feeds: `./test/catalogue` and `docs/migration-status.md`, `legacy_readers.txt` in `internal/project` (keep `config migrate` working from the committed list).

## 3. Packaging and release

- Rename the binary from `taito-go` to `taito`, and make `release/package-preview` the normal release.
- Publish preview builds: there are no Go release archives on GitHub yet, so the installation page tells people to get an archive from the maintainers or build from source.
- Shrink the tools image to the provider tools; it no longer needs Bash plugins. Retire old image variants and the Linux companion binary if the container launcher no longer needs it.
- Rebuild and publish the images so they carry the current runtime (contract 23).
- Automate releases: tags, archives, checksums, images.

## 4. New repository

The code was imported from the `taito-go` branch of taito-cli (commit `190047b4`), the module path is `github.com/TaitoUnited/taito-go`, and the docs and the GitHub Action point to this repository. Still open:

- **Push:** nothing has been pushed to GitHub yet.
- **CI:** Go tests, `make lint`, the docs staleness test (`make docs`) and the site build with link validation. The workflows in `.github/workflows/` came from taito-cli: `build.yaml` publishes the tools images, `deploy-www.yml` the docs and `test.yaml` runs the tests. Review or replace them before the first push.
- **Container images:** the Dockerfiles, the workflows, `action.yml` and the docs still use `ghcr.io/taitounited/taito-cli` and `taito-cli-deps`, the images the Bash version uses. Decide whether the Go version publishes under new names, so that publishing from here does not change the images 1.x projects pull. Inside the images the code is still at `/taito-cli`.
- **Docs hosting:** the site now defaults to `https://taitounited.github.io/taito-go/`, and the `# yaml-language-server` headers and JSON Schema IDs use that address. Enable GitHub Pages there, or set `DOCS_SITE` and `DOCS_BASE` and run `make docs` if the docs go elsewhere.
- **Contributor pages:** `development-setup.mdx` and `writing-documentation.mdx` still describe the old home: "developed on the `taito-go` branch", GitHub links "on the `taito-go` branch", and the `/taito-cli` base path in the page URLs, the schema paths, the dev server address and the `DOCS_BASE` default (it is `/taito-go` now). `release-process.mdx` and `testing.mdx` describe the taito-cli workflows and their `dev`, `canary` and `master` branches; update them with the CI decision.
- **First release tag**, so users can pin the action to a tag instead of a commit SHA.

## 5. Open questions

- **Usage:** which providers do current Taito projects use? That decides what to test first and what to deprecate.
- **Old projects:** must `taito-config.sh` projects keep working after the 1.x runtime is removed, or is converting to `taito.yaml` required?
- **Containers:** keep the tools-image workflow long term, or assume tools are installed on the host and use `doctor --strict`?
- **Step protocol variables:** should version 2 steps receive only the JSON context, or also the `taito_*` variables by default? Today they get them only with `legacyEnvironment: true`.

## 6. Product gaps

Gaps and bugs of the Go version that the docs work around or explain. Each was checked against the code. When one is fixed, update the docs pages that mention it (search `www/src/content/docs` for the symptom) and remove it here.

Severity: **bug** (wrong or misleading behaviour), **gap** (a missing feature that 1.x users or the docs expect), **polish** (wording, naming, convenience).

### Command line

#### Global options before the command words go to the 1.x runtime (gap)

- **Symptom:** `taito --env dev links` does not run the Go `links` command.
  The arguments start with an option, so they go to the compatibility
  runtime, which fails or runs the 1.x command instead.
- **Where:** `isNative` in `internal/cli/root.go` returns false when the
  first argument starts with `-`; `run` in `internal/cli/main.go` then calls
  the launcher.
- **Fix:** strip the known global options (`--env`, `--plan`, `--output`,
  `--verbose` and their short forms) before the lookup, and pass them on to
  cobra when the remaining words name a Go command.

#### Three command groups show 1.x help or fail (gap)

- **Symptom:** `taito config --help`, `taito secret --help` and
  `taito terraform --help` go to the compatibility runtime: it prints the
  1.x help, or without the runtime fails with `find the compatibility
  runtime`. The other groups (`database`, `compose`, `environment`,
  `kubernetes`, `image`, `helm`, `extension`, …) show Go help.
- **Where:** `isNative` in `internal/cli/root.go`; these three group names
  are also 1.x commands, so they fall through.
- **Fix:** give these groups Go help that lists their subcommands, falling
  through only for 1.x commands of the same name that the group does not
  cover.

#### No JSON output for several commands (gap)

- **Symptom:** `config validate`, `config explain`, `task list` and `version`
  reject `--output json` (`… does not support --output json`).
  `environment output` and `environment info` accept it only with `--plan`.
- **Where:** the JSON annotation in `internal/cli` (`root.go` checks it).
- **Fix:** add JSON forms; `config validate` and `task list` matter most for
  agents and CI.

#### Many commands reject `--plan` (gap)

- **Symptom:** `database connect`, `status`, `dump`, `import`, `restore`,
  every `database migrate` subcommand, `secret read` and `secret write`
  reject `--plan`. `database proxy --plan` is refused for a Kubernetes proxy.
- **Where:** `action()` in `internal/cli/commands_data.go` (and
  `commands_data.go` around line 253 for the proxy).
- **Fix:** print the planned client, Sqitch and provider commands, as the
  other database commands do.

#### Help and usage errors name the binary `taito-go` (polish)

- **Symptom:** `Usage: taito-go …`, `Run 'taito-go config validate --help'
  for usage.`, and `Run taito-go --legacy-help …`, while errors start with
  `taito:` and the docs say `taito`. The root help title is
  `Taito Go preview`.
- **Where:** `rootName` and the root command in `internal/cli`.
- **Fix:** name the root command `taito` (or the name the binary was
  invoked as).

#### Some commands need `TAITO_LEGACY_ROOT` (gap)

- **Symptom:** outside a checkout's `bin/`, `taito extension migrate DIR`,
  `taito version --notes`, the extension checks of `taito doctor`, and every
  1.x `--help` fail with `find the compatibility runtime` unless
  `TAITO_LEGACY_ROOT` is set.
- **Where:** `bridge.FindLegacyRoot` in `internal/bridge/launcher.go`, called
  from `internal/cli/extension.go`, `doctor_extensions.go` and
  `project_files.go` (`checkoutRoot`).
- **Fix:** look up the runtime beside an installed bundle (for example
  through the activated symlink), and make `extension migrate` and
  `version --notes` work without it.

### Configuration

#### No user or organization defaults for taito.yaml (gap)

- **Symptom:** there is no user-level or organization-level `taito.yaml`;
  only `~/.taito/taito-config.sh` exists, and only the compatibility runtime
  and `config migrate` read it.
- **Where:** `project.LoadFromWith` in `internal/project/config.go` reads
  only the project file.
- **Fix:** define a user defaults file (for example
  `~/.taito/taito.yaml`) merged under the project's base settings.

#### No PR, feature or wildcard environments (gap)

- **Symptom:** every environment must be declared by name under
  `environments`; `--env pr-123` fails with `environment pr-123 is not
  defined`. Names are literal (`namePattern` in `config.go`), so there are
  no patterns such as `pr-*`.
- **Where:** environment lookup and validation in
  `internal/project/config.go`.
- **Fix:** support environment patterns or templates with the name as a
  variable, so CI can create and destroy short-lived environments.

#### The 1.x runtime ignores `environments` without a `legacy` block (gap)

- **Symptom:** in a project with `taito.yaml` but no `legacy` section, 1.x
  commands report `Unknown environment 'dev'`.
- **Where:** `internal/project/legacy.go` exports `taito_environments` only
  from the legacy block.
- **Fix:** export the declared environments whenever the 1.x runtime reads
  `taito.yaml`.

#### Terraform `state` and `backendConfigs` are relative to the module (gap)

- **Symptom:** Terraform runs in the module directory, and `state` and
  `backendConfigs` are passed as written, so they resolve relative to the
  module `directory`, unlike every other path of `taito.yaml`, which is
  relative to the project root. Validation rejects `..` and absolute paths,
  so a backend file shared by several modules, or kept at the project root,
  cannot be used.
- **Where:** `ops.Terraform` in `internal/ops/deploy.go` (passes the values
  unchanged); `terraform.Deployment` in `internal/terraform/deployment.go`
  (runs in `Directory`); `TerraformModule.validate` and `localPath` in
  `internal/project/deployment.go`.
- **Fix:** resolve both against the project root (as absolute paths) before
  calling Terraform, and keep accepting module-relative paths for a
  deprecation period. The doc comments and the reference describe the
  current behaviour.

#### `config explain` prints an empty Terraform state (polish)

- **Symptom:** `Terraform infra (terraform, state )` when `state` is unset.
- **Where:** `internal/cli/config_command.go`, the `Terraform` line.
- **Fix:** print `backend` or omit the state part.

### Plugins and extensions

#### Plugin steps and hooks join only 1.x workflows (gap)

- **Symptom:** version 2 plugin `steps`, `hooks`, `commands` and
  `providers.secretStore` work only with Taito CLI 1.x commands
  (`taito env apply:dev`). The Go commands, such as
  `taito environment apply --env dev` and `taito deploy`, never run them.
  The docs therefore teach plugin workflows with 1.x command names.
- **Where:** only `internal/bridge` (`workflow_extensions.go`, `StepsOf`,
  `HooksOf`, `CommandOf`) reads them.
- **Fix:** run plugin steps and hooks around the Go commands, with anchors
  named after Go workflow steps.

#### 13 legacy plugins without Go steps are skipped silently (gap)

- **Symptom:** `aws-storage`, `azure-monitoring`, `azure-storage`,
  `do-storage`, `gcp-global`, `gitlab-ci`, `istio`, `jenkins-ci`, `knative`,
  `kube-secrets`, `make`, `tekton-ci` and `vault-secrets` in
  `legacy.plugins` add no steps; neither `config validate` nor `doctor`
  warns.
- **Where:** the step registry in `internal/bridge` (`workflows.go` and
  `native_*.go`); `legacy/plugins/*` of these are empty or README only.
- **Fix:** warn in `config validate` and `doctor` for enabled plugins
  without steps, or remove them from the accepted names.

#### `extension migrate` needs the compatibility runtime (gap)

See "Some commands need `TAITO_LEGACY_ROOT`".

### Secrets

#### No secret generation or rotation in Go commands (gap)

- **Symptom:** there is no Go command to generate, rotate, show or export
  secrets; the docs pipe `taito random` into `taito secret write`, or use
  the 1.x `env apply` / `secret rotate`.
- **Where:** `internal/cli` has only `secret read` and `secret write`.
- **Fix:** add `secret generate` and `secret rotate` driven by the
  `secrets` section.

#### Secret stores in taito.yaml are only Google and Kubernetes (gap)

- **Symptom:** `secrets.NAME` supports `kubernetes` and `google` only; AWS,
  Azure Key Vault and other stores are available only through 1.x plugins
  or a version 2 plugin's `providers.secretStore` (1.x commands only).
- **Where:** `Secret` in `internal/project/connection.go`.
- **Fix:** add AWS Secrets Manager and Azure Key Vault providers.

#### `secret write` never creates a secret (gap)

- **Symptom:** writing a secret that does not exist yet fails; the docs
  create it with `kubectl` or `gcloud` first. `environment destroy` does not
  delete secrets either.
- **Where:** `WriteSecret` in `internal/ops/providers.go` calls the stores
  with `create=false`.
- **Fix:** add `--create`, or create when missing after confirmation.

#### `azure-secrets` is labelled as Azure Key Vault (polish)

- **Symptom:** step titles and labels say "Azure Key Vault", but
  `azure-secrets` only provides the database access token.
- **Where:** `internal/bridge/secret_provider.go` (`"azure": "Azure Key
  Vault"`); `AzureStore` in `internal/secret/store.go`.
- **Fix:** label it "Azure database access token".

### Databases

#### `database create` makes no users or grants (gap)

- **Symptom:** `taito database create` creates the database only; the docs
  create the application user and grants by hand. User provisioning exists
  only in the 1.x `db-deploy` path.
- **Where:** `internal/database/lifecycle.go`; provisioning lives in
  `internal/bridge/database_provision.go` and
  `internal/database/*_provision.go`.
- **Fix:** reuse the provisioning code for the Go command, driven by the
  database's users in `taito.yaml`.

#### Database lifecycle commands are PostgreSQL only (gap)

- **Symptom:** `database create`, `drop` and `kill` support PostgreSQL only;
  MySQL has `recreate` only.
- **Where:** `internal/database/lifecycle.go`.
- **Fix:** add the MySQL statements.

#### `database connect` takes no user or client options (gap)

- **Symptom:** `database connect` accepts exactly one argument, so the
  username and client options that `database.Parse` supports cannot be
  given.
- **Where:** `cobra.ExactArgs(1)` in `internal/cli/commands_data.go`.
- **Fix:** accept `--user` and passthrough client options.

#### Database commands do not start proxies (gap)

- **Symptom:** commands against a database behind a Kubernetes or Cloud SQL
  proxy fail unless wrapped in `taito database proxy TARGET -- COMMAND`.
  There are no Go proxies for SSH tunnels, private RDS or private Azure
  databases (only `local`, `kubernetes` and `cloudSQL`).
- **Where:** `internal/project/connection.go` (proxy kinds);
  `internal/cli/commands_data.go`.
- **Fix:** start the configured proxy around the database commands; add an
  SSH proxy.

#### `database import` and `restore` ask no confirmation (polish)

- **Symptom:** unlike `create`, `drop`, `recreate` and `kill`, they change a remote
  database without confirmation.
- **Where:** `internal/cli/commands_data.go`.
- **Fix:** confirm outside `local`, with `--yes` to skip.

### Build and deploy

#### `image bake` has no tag option (gap)

- **Symptom:** `taito image bake TARGET` takes no tag; the docs set the tag
  with environment variables (`TAG`, `REGISTRY`) that the Bake file reads.
- **Where:** the `bake` command in `internal/cli/commands_deploy.go`.
- **Fix:** add `--image-tag`, passed as a Bake variable or `--set`.

#### `deploy --dry-run` refuses workflows with a task step (gap)

- **Symptom:** `use --plan to preview workflow "app" with a task or teardown
  step`, so typical deploy workflows (with a smoke test task) cannot be dry
  run.
- **Where:** `internal/ops/deploy.go` (the `dryRun && … step.Task != ""`
  check).
- **Fix:** skip task steps in a dry run with a note, instead of refusing the
  workflow.

#### Tasks do not get the selected environment (gap)

- **Symptom:** a task run with `--env dev`, or as a workflow step, gets the
  host environment and its secrets but not the environment name, so tasks
  hard-code `--env dev` in their command.
- **Where:** `taskPlan` in `internal/cli/task.go`; `runWorkflow` in
  `internal/cli/environment.go`.
- **Fix:** export `TAITO_ENV` (and the project name) to tasks.

#### `kubernetes status` requires `kubernetes.selector` (polish)

- **Where:** `internal/cli/commands_workload.go`.
- **Fix:** fall back to the namespace, or say which setting is missing.

#### Cloud Run SSH error points to a 1.x plugin README (polish)

- **Symptom:** `enable Cloud Run SSH before connecting (see gcp-run
  README)`.
- **Where:** `internal/cloudrun/operations.go`.
- **Fix:** link to the Cloud Run guide instead.

### Infrastructure zones

#### Zone commands only through the 1.x runtime (gap)

- **Symptom:** `zone apply`, `zone destroy`, `zone status`, `pool drain` and
  the other zone commands are not Go commands; they run in the tools
  container through the compatibility runtime and cannot be previewed with
  the Go `--plan`. `zone doctor` is not implemented.
- **Where:** `internal/cli` has no zone commands; `internal/bridge`
  `native_*_zone.go` implement the 1.x steps.
- **Fix:** add `taito zone` commands on top of the `zone` section.

### Release

#### Releases are not automated (gap)

- **Symptom:** the preview is packaged by hand (`release/package-preview`,
  `release/build-runtime`), the binary is still named `taito-go`, and no CI
  publishes the bundles or the images with a matching runtime.
- **Where:** `release/`; no release workflow for the Go version.
- **Fix:** add a release workflow that builds, signs and publishes the
  bundles and images, and rename the binary to `taito`.
