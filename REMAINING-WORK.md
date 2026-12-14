# Remaining work

What is left before the Go version of Taito CLI replaces the Bash version. The Go version lives in this repository, `TaitoUnited/taito-go`; the Bash version stays in `TaitoUnited/taito-cli`.

**Direction (owner decision, December 2026):** the Go version is no longer compatible with the Bash version. It does not run Bash commands, plugins or `taito-config.sh`. Instead, `taito-go config migrate` moves a project to the Go version cleanly and completely, once, and the project then runs on the Go version only. A project is on one version or the other, never both. The colon form of commands (`restart:server:dev`, `db connect:dev`) stays, as a feature of the Go version itself, because it is shorter to type, not as compatibility. The word "legacy" goes from the code, the configuration and the docs; the Bash version is called "Taito CLI (Bash)" or "the Bash version" (its releases are numbered 0.x, the last being 0.321.0 in `legacy/CHANGELOG.md`, so "Taito CLI 1.x" was never its version anyway).

Until the work in section 1 is done, the compatibility runtime (`internal/bridge`, `legacy/`, the `legacy` section of `taito.yaml`) is still in the code and still described in the docs. Do not extend it: build the Go replacement instead.

## 0. Decisions for the owner

The owner decided 1, 2, 4, 5, 6 and 10 on 2026-12-14; they are marked **Decided**. The others have a recommendation that the plan in section 1 assumes; mark a decision here when it is made.

1. **Values that project files need (replaces `legacy.variables`).** **Decided:** typed sections plus a generic `variables` section, with a fixed set of `TAITO_*` values. Compose, tasks, plugin steps and Terraform (`TF_VAR_`) get them, so project files migrate without a rewrite of their logic.
2. **Does `config migrate` edit project files?** **Decided:** yes, with `--write` only, in a Git working tree without uncommitted changes, and only the edits it can make mechanically (variable names in Compose files, `package.json` scripts that become tasks, Terraform YAML placeholders, the image and commands of CI workflows). Everything else goes on a checklist that the report prints.
3. **Is `taito-config.sh` read after the migration?** **Recommendation: no.** Only `config migrate` and `config import` read it (they need Bash for that). Every other command in a directory with `taito-config.sh` and no `taito.yaml` stops with a message that names `config migrate`. The same for `taito-user-config.sh` (migrate converts it to `taito.user.yaml`) and `~/.taito/taito-config.sh` (`config migrate --user-defaults`).
4. **When does `taito-go` become `taito`?** **Decided:** the command stays `taito-go` until the owner asks for the rename. Both versions may run side by side for a long time, and some projects may never migrate. No phase or release depends on the rename; "To rename `taito-go` to `taito`" under section 6 says what it involves.
5. **Version number and naming.** **Decided:** the Go version keeps 1.0.0, and the Bash version is called "Taito CLI (Bash)" everywhere (its versions are 0.x). The naming sweep is part of Phase G.
6. **The first preview tag.** **Decided:** no `v1.0.0-preview.1`. The first preview is tagged after Phase F, when the runtime is gone, so no release advertises the compatibility runtime. The release preparation (CHANGELOG section, release notes from it, the default image, the action's `token` input, the runbook) stays and is reused; the CHANGELOG section is rewritten for that preview.
7. **Zones and infrastructure templates of the Bash version.** **Recommendation: no support.** The Go zone commands run only the `deployments.lifecycle` workflows of a zone's `taito.yaml`. Zones made from Bash templates stay with the Bash version until their templates are rewritten (Phase H). `zone create`, `zone maintenance` and `pool drain` become tasks of the new templates or are dropped. Removal of the runtime does not wait for the templates.
8. **Bash plugins and extensions.** **Recommendation: drop them entirely, including the extension adapter (A6) and the frozen Bash library.** Only version 2 plugins remain. Keep `extension migrate`, which drafts version 2 manifests from Bash handler files, as part of the migration tooling. Drop `legacyEnvironment` of plugin executables (decide whether steps get the `TAITO_*` variables of decision 1 by default).
9. **The `taito` link in the `taito-tools` image.** It exists because scripts in the runtime's container call `taito`. **Recommendation: remove it in Phase F and add it back if the owner asks for the rename (decision 4).**
10. **`environment apply` and the 1.x side effects of `env apply`.** **Decided:** `environment apply` runs `secret generate --all` (missing secrets only) and `database create` and `database users` for the databases that have a `create` setting, before the workflow, each shown in the plan and skippable with a flag.
11. **Branch names that map to environments** (the Bash version mapped `master` to `prod`, and CI passes branch names). **Recommendation: no aliases in `taito.yaml`.** The migration rewrites the CI workflow to pass the environment name.
12. **Secret names with a `.PROPERTY` suffix** (`db-app.password`). They were kept because the runtime reads them. **Recommendation: still keep them by default** (the store names come from `secretDefaults` templates, so renaming changes every store name); offer `config migrate --rename-secrets` later if projects ask.

## 1. The plan: migrate cleanly, then remove the runtime

### What goes with the compatibility runtime

Counted at `260e594`.

- **Go:** `internal/bridge` is 21,759 lines of code and 13,759 lines of tests (35,518 of the 114,366 Go lines, 31%). Outside it, compatibility-only code adds roughly 2,000 lines more: the Bash extensions (`internal/extension/legacy.go`, `internal/extension/remote/legacy.go`, about 740 lines with tests), `taito-user-config.sh` (`internal/project/user_config.go`, `ops.LegacyComposeVariables`), `terraform.LegacyEnvironment`, the `legacy` section (`internal/project/legacy.go`, 291 lines, and its readers in `config.go`, `zone.go`, `tools.go`, `links.go`, `plugins/session.go`, `doctor*.go`, `zone.go` of the CLI), the routing to the runtime in `internal/cli/main.go` (`legacyOpen`, `legacyZone`, `--legacy-help`, the hidden bridge commands, `LaunchContainer`, `RunHost`), the fallback to the runtime for unknown commands (`usesRuntime`), `test/catalogue.go` and the depguard rule. In all, about a third of the Go code.
- **Kept and reused:** the migration code, `internal/project/legacy_*.go` (about 4,900 lines and 2,400 lines of tests): the evaluation of `taito-config.sh`, environment patterns, the secret mapping and the reader scan, which becomes the checklist of project files to change. Rename the files (`migrate_*.go`) when the concept goes.
- **Bash:** `legacy/` is 94 files, about 4,600 lines (plugins 1,399, `lib` 1,155, `help.txt` 871, `src` 599, `trouble.txt`, examples, `CHANGELOG.md`), with 5 Bats files of 397 lines under `legacy/plugins`.
- **Test scripts:** the `providers` job of `ci.yaml` (`make test-bats`), `make catalogue-check` with `test/catalogue`, `test/catalogue.go` and `test/migration-status.md` (537 lines), `test/compose-preview` (208), the 1.x suites `test/basic`, `ci`, `db`, `env`, `git`, `npm`, `operation`, `util`, `zone` and `test/all`, most of `test/smoke`, and the runtime parts of `test/go-preview` (88 references to the runtime or launchers in 1,064 lines).
- **Configuration:** the `legacy` section (`project`, `organization`, `environment`, `plugins`, `variables`) and its JSON Schema and reference page `reference/config/legacy.mdx`. In a fresh migration of fluxio-itp, 342 of 639 lines of `taito.yaml` are `legacy` sections (150 at the top, 192 under environments), holding 94 settings, and the images and deployments are only comments.
- **Contract and images:** `ContractVersion` (24) and the hidden bridge commands, `docker/Dockerfile-*` (11 1.x image variants on `taito-cli-deps`), `docker/install-runtime`, `release/build-runtime`, `bin/taito-go-linux` of `make build`, and in the release archive `legacy/` and the two `taito-go-linux-*` binaries. The rebuild of the 1.x `taito-cli` images with a matching runtime is no longer needed: Bash projects keep their images.
- **Docs:** `legacy/taito-cli-1.mdx` and `legacy/migrate.mdx` (1,145 lines), "Compatibility commands" in `contributing/architecture.mdx`, and mentions in other pages: "compatibility runtime" 106 times in 53 pages, `legacy.` or `legacy:` in 24 pages, "Taito CLI 1.x" 304 times in 87 of 164 pages, and `kb/unexpected-1x-command.mdx`.
- **CI time:** small. Go unit tests take about 7 s locally (the bridge 2 s); the integration suite, the tools image, the docs build and the action job dominate. The removal saves the Bats job and part of the smoke and preview scripts; the gain is complexity, not minutes.

### What a real project needs that the Go version lacks

From fluxio-itp (read-only; its `package.json`, `.github/workflows`, `scripts/`, Compose files and Terraform YAML) and the command mapping in `legacy/migrate.mdx`. The project uses the Bash commands `db deploy`/`db-deploy`, `db recreate`, `db drop`, `db import`, `db dump`, `db connect`, `db status`, `db proxy`, `deployment deploy`/`deployment-deploy`, `down:pr-N`, `env apply`, `test:TARGET:ENV` (and `util test`), `init`, `install`, `start`, `stop`, `restart`, `status`, `logs`, `exec`, `shell`, `clean`, `develop`, `curl`, `lint`, `unit`, `secret update`, `secret rotate`, `open`, `env merge`, `trouble`, and custom `taito-host-*` scripts (`release:prod`, `pr-cleanup`, `playwright*`, `uikit`). CI runs `db-recreate`, `db-deploy`, `deployment-deploy` and `test` in `ghcr.io/taitounited/taito-cli:ci-gcp-dev`, and `down` and `db drop` when a PR closes. Images are built with `docker buildx bake` outside Taito.

Must have before a project can leave the Bash version:

- **Terraform variables and backends.** Built in Phase A: `variables`, `secretVariables`, `projectVariables`, an inline `backend` and `render` of a Terraform deployment. fluxio-itp's two modules read 30+ `taito_*` variables and a merged JSON file that the Bash plugin rendered with `envsubst`; they are converted in Phase D and tried in Phase I.
- **Values for Compose files.** Built in Phase A: the `variables` section and the `TAITO_*` values. fluxio-itp's `docker-compose.yaml` needs 12 values, of which 4 are `TAITO_*` values and 8 become variables (Phase D).
- **Database migration by a project command.** Built in Phase B: `databases.NAME.migrate` names a task for each `database migrate` command. fluxio-itp migrates with Drizzle (locally `docker exec … npm run db:migrate`, remotely a Cloud Run job); its tasks are written in Phase D and tried in Phase I.
- **Secrets:** built in Phase B: the `generate` types `file`, `htpasswd`, `htpasswd-plain` and `csrkey`, secrets in `environment apply`, `secretFiles` of tasks and `secret export --dir` for CI jobs (the Bash version exported `taito_cicd_secrets` and `taito_testing_secrets` to `tmp/secrets/ENV/`, which `docker-compose-cicd.yaml` mounts). `template` and `copy/` have no type; see Phase B.
- **Databases in `environment apply`:** built in Phase B, with `initFile` for `database/db.sql`.
- **Test suites in CI:** the Bash `util test` ran `TARGET/test-suites` with `docker compose run` against `docker-compose-cicd.yaml`. Built in Phase B: a task with `compose` runs in a Compose service, with `secretFiles`; it needs the variables of decision 1 (Phase A) for the Compose file.
- **Remote `down`:** built in Phase B as `environment down` and `deployments.lifecycle.down`, with the short form `down:ENV` (Phase C).
- **Short forms CI and scripts use:** built in Phase C: `db-deploy:ENV`, `deployment-deploy:ENV TAG` and `deployment deploy:ENV TAG` (to `deploy --env ENV --image-tag TAG`), and `test:TARGET:ENV`, which runs the task `test-TARGET`.
- **Tasks from `package.json`:** the `taito-*` and `taito-host-*` scripts and the `install-*` hooks become tasks, so that `init`, `install`, `lint`, `unit`, `test` and custom commands keep working as addresses.

Nice to have: `curl:TARGET:ENV`, `develop` (a task in the migrated project), `clean`, `db details`, `db copy between`, `deployment start/cancel/verify`, `ci run` and `artifact` forms for projects whose CI built images through Taito, `dash`, `kill`.

Deliberately dropped: `auth` (sign in with the provider's tool), `upgrade` (the installer and the action), `env merge` and `conventions` (Git), `trouble` (doctor), `-z` (no `package.json` overrides to skip), `ci_exec_*` gating (the CI workflow decides), the `-untested` image tag suffix (CI names its tags), `-o ORG`, `--` passthrough, 1.x zone plugin steps (decision 7), Bash plugins and extensions (decision 8).

### What project files depend on, and the clean target

| Project file dependency | Clean target in the Go model | Migration |
| --- | --- | --- |
| `${taito_*}` and custom variables in Compose files | `variables` (decision 1) and `TAITO_*` | Automatic: rename the references in the files, write the values to `variables` |
| `scripts/terraform.yaml` and `-ENV.yaml` rendered with `envsubst`, `TF_VAR_taito_*`, backend from `taito_state_bucket` | `deployments.terraform.NAME` with `variables` (to `TF_VAR_`), `backendConfigs`, and either a rendered values file (a `render` setting, shared with Helm values) or `templatefile()` in the module | Semi-automatic: write the module settings and backend; rewrite placeholders; the module's `main.tf` that reads `terraform-merged.json.tmp` goes on the checklist |
| `scripts/helm.yaml` with `${taito_*}` | `deployments.helm.NAME.values` with the same `render` setting | Semi-automatic, as for Terraform |
| `package.json` `taito-*`, `taito-host-*`, `install-*` scripts | `tasks` | Automatic for scripts that only run commands; checklist for scripts that read `taito_*` variables |
| CI workflow on `taito-cli:ci-*` images and Bash commands | The GitHub Action or the `taito-tools` image, and Go commands or addresses | Semi-automatic for GitHub Actions (image, install step, command forms); checklist for others |
| Secret names `NAME.PROPERTY` and secret files under `secrets/ENV/` | `secrets` with `secretDefaults`; `compose copy-secrets` and task `secretFiles` | Automatic (done for the common stores) |
| `taito-config.sh` logic per environment (`case`, `env-*.sh`) | `environments` and patterns with `extends` | Automatic where the evaluation can check it (done); checklist otherwise |
| `taito_env` differing from the environment name (`pr-*` sharing `dev`) | The pattern's own settings, inherited with `extends`; no `legacy.environment` | Automatic: the values are written out per environment |
| `link_urls` | `links` | Automatic (done) |
| Scripts that call `taito` or read `taito_*` variables | Go commands, `TAITO_*` variables | Checklist (the reader scan finds them), command forms rewritten where they are literal |
| `taito-user-config.sh`, `~/.taito/taito-config.sh` | `taito.user.yaml`, `~/.taito/defaults.yaml` | Automatic for literal assignments |

### Phases

| Phase | Scope | Size | Depends on | Parallel with |
| --- | --- | --- | --- | --- |
| A | Values for project files: `variables`, `TAITO_*`, Terraform variables and backends, rendered values files | L | — | B, C |
| B | Command gaps: secrets, `environment apply`, database migration by task, task `compose`/`secretFiles`, remote `down` | L | — | A, C |
| C | The address form as a first-class feature | M | — | A, B |
| D | Complete `config migrate`: no `legacy` section, project file rewrites, checklist, verification | XL | A; B for secrets and tasks | H |
| F | Remove the runtime | L | D | G |
| G | Docs | L | F for the final state | F |
| H | Project and infrastructure templates on `taito.yaml` | L–XL | A, B | D, F |
| I | Prove it in a real project | M | everything else | — |

Before the first preview: A to D and F (decision 6). Before the first non-preview release: G, H for the main templates, section 2, and I.

**Order (owner decision, 2026-12-14):** proving the migration in a real project is the last step of all remaining work, not a gate for removing the runtime. Until then the proof is what runs without the owner: the unit tests, the integration suite and `make test-e2e-gcp` in the Google Cloud sandbox `taito-teemu-sandbox`. There was a Phase E, "prove it on fluxio-itp", between D and F; it is Phase I now. The rename to `taito` is not part of any phase (decision 4).

#### Phase A: values for project files

Built: the `variables` section (per-environment merge, `${var.NAME}`, validation, `config explain`), the fixed `TAITO_*` set (`TaitoValues` in `internal/project/taito_values.go`, from which the reference is generated), Compose, tasks and plugin executables as consumers, Terraform `variables`, `projectVariables`, `secretVariables` and `backend`, and `render` for Terraform and Helm. See `concepts/variables.mdx`. Unit tests and the integration suite cover them (`TestComposeInterpolatesVariables`, `TestTerraformVariablesBackendAndRenderedValues`, "rendered values" in `TestKubernetesAndHelmCommands`). On a copy of fluxio-itp with every `legacy` section removed and a hand-written `variables` section for `local`, `config validate`, `compose start --plan` and `docker compose config --quiet` pass with no unset variable except `DOCKER_HOST`, which the shell sets.

Left in this phase:

- **The Compose variables of the `legacy` section stay** (`ops.LegacyComposeVariables`): a project with a `legacy` section still gets them, under `variables` and the `TAITO_*` values on a name clash. Phase F removes them with the section.
- **Values with no `TAITO_*` name that fluxio-itp's Compose files read:** the users of the database roles (`db_database_app_username`, `db_database_mgr_username`), the secret name of a role (`db_database_app_secret`, used as a file name under `secrets/ENV/`) and the TLS switches (`db_database_ssl_*`). They are typed settings, so a migrated project repeats them under `variables`. Decide whether the set grows (`TAITO_DATABASE_<DATABASE>_<ROLE>_USER`, …) or the migration writes them as variables.
- **The host user ID** is not a `TAITO_*` value: the Compose file gives it a default, or `taito.user.yaml` sets a variable. With a `legacy` section `taito_host_user_uid` is still computed.
- **`compose start --prod`** still sets `dockerfile=Dockerfile.build`, also over a variable named `dockerfile`. Decide whether `--prod` stays once the `legacy` section is gone.
- **`TF_LOG`, `TF_LOG_PATH` and `TF_PLUGIN_CACHE_DIR`** of the Bash plugin are not set: Terraform reads them from the shell of the user.
- **Version 2 plugin steps** get the variables and the `TAITO_*` values as environment variables; the JSON context of `pkg/ext` does not carry them (the open question "Step protocol variables" in section 5).
- **Image builds** (`images`, Docker Bake) get no variables in their environment; their settings read `${var.NAME}`.
- **`${var.NAME}` is replaced as text** and only in string settings: a number or a boolean setting cannot come from a variable.
- **Rendered files** are written under `.taito/rendered/` in the project (so that tools in a container see them) and removed when the command ends; a killed `taito-go` leaves the file behind, and nothing adds `/.taito/` to `.gitignore` or warns when Git does not ignore it.
- **Zones:** a zone directory accepts `variables` and the Terraform settings like a project, but no zone command was run with them.
- **Not verified in a real project:** a remote backend with `backend` (only the `local` backend ran), a Compose server with `variables` (unit tests only), container mode with rendered files (the integration suite mounts the project the same way, but through its own wrapper).

#### Phase B: command gaps

Done, except what is listed here. What was built: the `generate` types `file`, `htpasswd`, `htpasswd-plain` and `csrkey`; `secret export`; `environment apply` with secrets and databases (`--skip-secrets`, `--skip-databases`), `initFile`, `environment destroy --databases [--database-users]`, `database users --drop`; `databases.NAME.migrate`; tasks with `compose` and `secretFiles`; `environment down` with `deployments.lifecycle.down`.

- **Join with Phase A:** tasks and Compose tasks get `TAITO_ENV`, `TAITO_PROJECT`, `TAITO_SECRET_FILES` and, from `database migrate`, `TAITO_DATABASE_*`. The Compose files of a `compose` task are interpolated with what `app.composeVariables` gives (`internal/cli/task.go`, `taskFor`), today the `legacy.variables`; when Phase A adds `variables` and the `TAITO_*` set there and to `taskVariables`, tasks have them without more work. Check that the names of Phase A do not collide with `TAITO_DATABASE_*` and `TAITO_SECRET_FILES`.
- **Join with Phase C:** map `down:ENV` to `environment down --env ENV`, `db-deploy:ENV` and `db deploy:ENV` to `database migrate deploy --env ENV database`, `db-recreate:ENV` to `database recreate`, `db drop:ENV` to `database drop`, and keep `test:TARGET:ENV` on `task run --env ENV test-TARGET`. `secret export` without options still goes to the runtime in a project that has one (`legacySecretExport` in `internal/cli/secret_export.go`); remove that gate and its exception in `collision_test.go` in Phase F.
- **`template`, `copy/` and `read/` have no `generate` type (decided here, owner may change):** `read/` and `provided` map to a secret without `generate`; `template-NAME` and `copy/NAMESPACE` stay on the review note of `config migrate`, with what to do instead (a task that renders the file and `secret write`; the same store entry named in both environments).
- **Not verified in a real project:** everything in this phase ran in unit tests and in the integration suite (PostgreSQL, MySQL, Docker Compose, real git) only. On managed database servers the checks and `DROP ROLE` of apply and destroy are untried. Phase I tries them on the fluxio-itp copy.

#### Phase C: the address form as a first-class feature

Done, except what depends on other phases. The short forms (`restart:server:dev`, `db connect:dev`, `db-deploy:dev`, `deployment-deploy:dev TAG`, `deploy:dev`, `copy to`, `forward`, `kill`, `config:dev`, any long command with an address, and tasks) expand to one long command from the table in `internal/shortform`, in every project. The help, the reference page `reference/cli/short-forms.mdx`, the completion and "Short forms" of `start/command-line-basics.mdx` come from the table. An ambiguous address is refused with both readings, `config validate` refuses a target or a database named like an environment, and in a project without a `legacy` section and a `taito-config.sh` an unknown command fails with the closest name instead of reaching the runtime.

Left:

- **Pending rows of the table** (`Pending: true` in `internal/shortform/shortform.go`). A row takes effect when the command tree has its command, and the reference lists it under "Not available yet" until then, so nothing needs to change when Phase B is merged; then remove the `Pending` marks, the `secret export` entry of `RetiredCommands`, and the `pendingCommand` guards in `short_test.go`:
  - `down:ENV` in an environment without `compose.host` runs `environment down` (the name in the Phase B branch at `5ba6311`).
  - `secret export[:ENV] [SECRET ...]` runs `secret export`. The Phase B branch keeps `secret export` without options in the runtime for a project with a `legacy` section (`legacySecretExport`), which looks at the long form only: decide whether the short form should follow it.
- **What already expands but needs Phase B to do its work:** `db deploy:ENV` runs `database migrate deploy` (Sqitch only until `databases.NAME.migrate` names a task), and `test:TARGET:ENV` runs the task `test-TARGET` in `ENV` (useful in CI once a task can run in a Compose service).
- **The runtime is still the fallback** in a directory without a `taito.yaml`, and in a project with a `legacy` section or a `taito-config.sh`, for a command that is neither a Go command nor a short form that expands (`App.usesRuntime` in `internal/cli/short.go`). There a short form that does not expand goes to the runtime instead of failing, and completion still asks the runtime for the Bash commands. Phase F removes it: delete `usesRuntime`, `legacyOpen` and the runtime branch of `run`, so that every directory gets the unknown-command error.
- **Forms of the Bash version that were not added**, because no Go command does the same: `link NAME:ENV` (print one link), `curl`, `db details`, `db copy between`, `deployment wait/verify/revisions/revert` (`kubernetes wait` and `helm history/rollback` need a target or a release that the address does not name), `info:ENV`, `secrets:ENV`, `clean`, `util test`. Add a row to the table when a command exists.
- **Precedence to confirm with the owner:** a short form wins over a project task of the same name (`config validate` warns), while in the Bash version a `taito-*` script of `package.json` overrode the built-in command. If migrated projects rely on overriding `start` or `db deploy` with a task, reverse it for tasks in `shortRequest.expand`.

#### Phase D: a complete, one-way `config migrate`

Done, except what is listed here. What was built: `config migrate` writes a `taito.yaml` without a `legacy` section (`variables` for the settings that project files read, `images`, `kubernetes`, `deployments` with Terraform modules, Helm releases, workflows and lifecycle, `tasks` for the `package.json` scripts and the test suites, `databases.NAME.migrate`); `--write` edits the project files in a clean Git work tree (`--allow-dirty`) and writes the checklist to `.taito/migration-checklist.md` (`--checklist`); `--check` compares the migrated project with `taito-config.sh` per environment and exits with 1 on a difference that `--accept` does not name; `config validate` warns about a `legacy` section and a leftover `taito-config.sh`. The code is `internal/project/migrate_*.go`, `internal/migration` (the check) and `internal/cli/migrate_clean.go`; the guide is `docs/src/content/docs/legacy/migrate.mdx`. Golden migrations of two fixtures (`internal/migration/testdata/fullstack` and `pr-environments`), `test/go-preview` and an integration test (`test/integration/migration_test.go`) cover it.

Left, and decisions that the owner may want to change:

- **The `legacy` section is still written with the hidden `--legacy-section` option**, for the compatibility runtime and its tests (`internal/cli/config_test.go`, the Bats suites, `test/go-preview`). Phase F removes the option, the hybrid pass as an output (`MigrateOptions.Hybrid`; the pass itself stays, because it decides which patterns are safe) and `config import`, whose draft is still a `legacy` section.
- **A directory with a `taito-config.sh` and no `taito.yaml`** still runs the compatibility runtime. Phase F makes it stop with the `config migrate` command.
- **The host user ID** (`taito_host_user_uid`, `taito_host_user_gid`) has no value in the Go version, so every project made from full-stack-template gets a checklist item for its Compose file. Decide whether Taito provides `TAITO_HOST_UID` and `TAITO_HOST_GID`; then the migration can rename the references.
- **`taito_branch`** as a Terraform input variable (fluxio-itp's `gcp-deploy` module) goes on the checklist: the Bash version worked it out from the environment name. Decide whether the migration writes the branch of each environment under `variables`.
- **The `taito-tools` image has no Node.js**, so a CI job that runs in it cannot run a task that calls `npm run`. The guide tells to use `actions/setup-node` or the action on the runner. Decide whether the image gets Node.js.
- **`package.json` scripts stay**, and the tasks run them with `npm run SCRIPT --`. A task with the commands written out is cleaner but cannot be derived safely.
- **Kubernetes secrets are not mapped.** A project that kept its secrets with the `kubectl` plugin gets a checklist item per environment and differences in the check. Map them to the `kubernetes` store when a real project shows the names.
- **`kubernetes.targets` selectors, the Bake file and the Helm values that the plugin computed** (`build.version`, `build.commit`) go on the checklist: `taito-config.sh` does not have them.
- **`deploy:ENV TAG`** now picks the only workflow that `deployments.lifecycle` does not name (`defaultTargets` in `internal/cli/short.go`); before, a project with `apply`, `down` and `destroy` workflows had no default. Confirm.
- **Database roles of pattern environments** (`pr-*` extending `dev`) connect with the users of the environment they extend, as the Bash version did; nothing creates per-pull-request users.
- **Containers that Terraform deploys to Cloud Run** (fluxio-itp, without the `gcp-run` plugin) get no `cloudRun` section, so `status:ENV` and `logs:TARGET:ENV` have nothing to read; the checklist says so. Deriving the section needs the service names, which only the module knows.
- **A migrated project that still has its `taito-config.sh`** sends a command that is neither a Go command nor a short form that expands to the compatibility runtime (`usesRuntime` in `internal/cli/short.go`), so until step 7 of the guide such a command fails with a runtime message (`--plan must come before the command`) instead of the error that names the missing section. Changing the rule broke `test/go-preview`, whose fixtures are projects with both files; Phase F removes the fallback.
- **`open NAME:ENV --plan`** does not expand with `--plan` after the address (`taito-go --plan open NAME:ENV` does); the guide says so. Fix it in the short form parser.
- **Only GitHub Actions workflows are edited.** `cloudbuild.yaml`, `.gitlab-ci.yml`, `bitbucket-pipelines.yml`, `azure-pipelines.yml` and a `Jenkinsfile` go on the checklist. YAML and shell files under `.github/actions/` are edited like workflows, and an action that starts the image with `docker run` is listed on the CI item, not rewritten.
- **The check compares configuration, not tools**: it does not run `docker compose config`, `terraform plan` or `helm template`. Phase I does that in a real project.
- **`taito-user-config.sh`** is not converted to `taito.user.yaml`; it is a checklist item, because the file is personal and not in Git.
- **Other docs pages** still describe the migration as it was (a `legacy` section that the runtime reads), such as `legacy/taito-cli-1.mdx`, `concepts/secrets.mdx` and `contributing/development-setup.mdx`. Phase G rewrites them; the guide itself is current.
- **Not verified in a real project:** the migration ran on the fixtures and on a copy of fluxio-itp with plans only. No migrated project has started its containers, applied an environment or run its CI workflow; that is Phase I.

#### Phase F: remove the runtime

In this order, each commit leaving `make verify` green:

1. Routing: drop the runtime fallback, `--legacy-help`, the hidden bridge commands (`ResolveCommand`, `ContractVersionCommand`, `HostActionCommand`, …), `legacyOpen` and `legacyZone`.
2. Configuration: the `legacy` key becomes an error that names `config migrate`; remove `LegacyConfig` and its readers, `legacyEnvironment`, `taito-user-config.sh` reading, the Bash extension fetch (`taito_extensions`, `taito_global_extensions`) and the Bash plugin warnings of doctor.
3. Delete `internal/bridge` (after moving `address.Normalize` or whatever Phase C still uses), the depguard rule, `legacy/` (keep nothing), the Bats job and `make test-bats`, `make catalogue-check`, `test/catalogue*`, `test/migration-status.md`, `test/compose-preview`, the 1.x suites under `test/` and `test/all`, and the runtime parts of `test/smoke` and `test/go-preview`. Port any case still worth keeping to Go tests first.
4. Packaging: `docker/Dockerfile-*`, `docker/install-runtime`, `release/build-runtime`, `bin/taito-go-linux` in `make build`, `legacy/` and the Linux binaries in `release/package-preview`, the `taito` link in the tools image (decision 9), `legacy/CHANGELOG.md`.
5. Rename `internal/project/legacy_*.go` to migration names; update `CLAUDE.md` (layout, the bridge rule, `ContractVersion`), `README.md` and `test/README.md`.

- Size L: about 40,000 lines go, mostly deletion, but the test porting and the routing change need care.
- Risks: no real project has run a migration when the runtime goes, so what Phase I finds is fixed in the Go commands, not by falling back to the runtime; deleting a behaviour that Phase D's verification still needs (do D first); docs that still describe the runtime (Phase G in parallel).
- Verify: `make verify`, `make test-integration`, `./test/package-preview`, `./test/github-action`, `make docs` (`TestReferenceIsCurrent`), the docs build.

#### Phase G: docs

- One page, "Migrate from the Bash version", replaces `legacy/taito-cli-1.mdx` and `legacy/migrate.mdx`: before you start, run `config migrate`, review the report and the diff, work through the checklist, switch CI, delete `taito-config.sh`; the command mapping table (Bash form, address form, Go command); troubleshooting. No phases of running both.
- Rename "Taito CLI 1.x" to "Taito CLI (Bash)" or "the Bash version" (304 times in 87 pages); remove the compatibility runtime (106 mentions in 53 pages), the `legacy` section and its reference page, "Compatibility commands" in `contributing/architecture.mdx`, `kb/unexpected-1x-command.mdx`, the caution in `extend/templates.mdx` once Phase H is done, and the sidebar entries in `astro.config.mjs`.
- Describe `variables`, `TAITO_*`, Terraform variables, rendered values, the new task settings and the address form.
- Size L: many pages, mostly deletions and wording, plus a new guide.
- Verify: the docs checks of `CLAUDE.md`, `make docs`, and a reread of the migration guide against the sandbox migration, and again after Phase I.

#### Phase H: templates

- full-stack-template and the infrastructure templates with `taito.yaml` instead of `taito-config.sh`: lifecycle workflows, Terraform variables in `.tfvars` or `variables` instead of rendered YAML, tasks for the interactive zone steps the template keeps (decision 7). The 1.x zone steps of `internal/bridge/native_*_zone.go` show what the Bash zones did.
- Mostly outside this repository; the owner decides who does it.
- Size L–XL: several templates, each a working project.
- Verify: create a project from the template with the Go version only and run its local commands and `--plan` of its remote ones.

#### Phase I: prove it in a real project

The last step of all remaining work. Before it, each phase is proved in the Google Cloud sandbox and the integration suite, without the owner.

- **In the sandbox, as part of the phases before:** a project of the Bash version (a fixture made from full-stack-template, with `taito-config.sh`, Compose files, Terraform modules and a CI workflow) migrated with `config migrate --write`, checked with `config migrate --check`, and run without `taito-config.sh`: `environment apply`, `deploy`, the database commands, `status`, `logs` and `environment destroy` in `taito-teemu-sandbox`, as an end-to-end test beside `examples/gcp-cloud-run`.
- **Then the real project:** the owner migrates fluxio-itp by the guide, by hand or with an agent that they guide, to see how simple the migration is. Agents do not migrate it and never write to it. `config migrate --write`, `config validate`, `doctor`, `--plan` of every command its CI, `package.json` and docs use, real local runs (`compose start`, the database commands against the local database, the test tasks, `init`), one remote environment (`environment apply --env dev --plan`), and a PR environment created and destroyed with the rewritten CI workflow on a branch.
- Compare the secret store names the Go commands use with those the Bash version stored (the old item "compare against commit `53c1e752`" belongs here).
- Size M, plus the owner's time.
- Verify: the result is the list of remaining gaps; the phase is done when fluxio-itp runs without `taito-config.sh`.

## 2. Verify in real projects

Most commands were verified with Go tests, Bats sandboxes and mocked tools only. `make test-integration` also runs the `database` commands against real PostgreSQL, MySQL and Sqitch, the Terraform steps of the `environment` workflows and the `terraform module` commands against real Terraform with local state and the `http` backend against a local state server, the `kubernetes`, `helm` and Kubernetes `secret` commands and the Helm steps of the workflows against a k3s cluster, the `compose` and `task` commands against real Docker Compose, the `compose` steps of `deploy`, the `compose` commands with `--env` (also `copy-to`, `copy-from`, `run` and `recreate`), `compose copy-secrets` with `compose.secrets.group` and a private registry with `compose.registry` against a Docker engine in a local container reached over SSH, and the `database` commands through an SSH tunnel to OpenSSH in a container and to that Docker server.

- **Verified on Google Cloud (2026-12-14):** `make test-e2e-gcp` runs `examples/gcp-cloud-run` in the sandbox project: `environment apply` (secrets in Secret Manager, a database and its users through the Cloud SQL proxy, Terraform with a GCS backend), `image bake` to Artifact Registry, a migration task, `deploy`, `cloud-run status` and `restart`, `secret read`, `environment down` and `environment destroy --databases --database-users --secrets`. Not covered there yet: `cloud-run logs` and `shell`, `database` dump and import against Cloud SQL, container mode, CI on GitHub, Kubernetes and Helm on GKE, and a rendered values file.
- **Local commands first:** `doctor`, `config validate/explain/migrate`, `compose`, `task`, `links`, `database` against a local proxy. Follow the [development setup](docs/src/content/docs/contributing/development-setup.mdx) page to run a build against a project.
- **Remote environments:** `environment apply/destroy`, `deploy`, `image`, `helm`, `terraform`, `kubernetes`, `cloud-run`, `secret`, on one non-production environment per provider that projects actually use.
- **A real Linux server over SSH** (both marked Experimental in the docs):
  - Compose: `deploy` with a `compose: up` step, `compose copy-secrets` and the `compose` commands with `--env`, with secrets from Google Secret Manager, a private registry (`compose.registry`, and a short-lived token such as Artifact Registry or ECR) and a non-root container user (`compose.secrets.group`). Only a local `docker:dind` container with sshd and a `registry:2` with basic auth inside it have run them (`test/integration/compose_ssh_test.go`).
  - The database tunnel (`databases.NAME.proxy.ssh`): only OpenSSH in an `alpine` container (`test/integration/ssh_test.go`, in host mode and in container mode on the host and bridge networks, OrbStack on macOS) and the PostgreSQL of a Compose deployment on the `docker:dind` server (`compose_ssh_test.go`) have run it. MySQL through the tunnel, Docker Desktop and Linux are untried. On Linux with a forced `bridge` network the tool containers cannot reach the tunnel, which listens on `127.0.0.1`, as with other local ports (see "Tools in a container or on the host").
  - For both: a real `~/.ssh/config` with keys in `ssh-agent` or the macOS keychain, a jump host (`ProxyJump`), and the failure on the unknown host key of a first connection (Taito's own ssh calls run with `BatchMode=yes`, and a check with `BatchMode=yes` runs before the first Docker call; the ssh that `docker --host ssh://` runs has no `BatchMode` itself).
  - Then remove the Experimental badges: the provider page `providers/linux-ssh.mdx` and its row in "Provider status", the SSH tab of `guides/databases/tls-and-proxies.mdx` and the recipe `remote-database-proxy.mdx`.
- **Zones:** `taito-go zone apply`, `status` and `destroy` of a real zone, with Terraform and Helm against a real cloud account (only a Terraform module without providers on local state has run them, in `test/integration/zone_test.go`), from a template of Phase H.
- **One migrated project end to end:** Phase I.
- **Checks that need real systems:**
  - the GitHub Action (`action.yml`) on real GitHub and Blacksmith runners, after the first release: the download from the releases page, `github.action_ref` in a composite action (the version rule depends on it), the `/releases/latest` redirect, that `GITHUB_ENV` and `GITHUB_PATH` reach the later steps, and `taito-go doctor --strict --env` against the tools of the runner image. The `action` job of `ci.yaml` runs the action of the checkout against locally built archives, but has not run on GitHub yet;
  - the tools-image contract check for `--plan` against the published images.

### Docs ahead of the code

The docs describe the Go version as it will be released, so that they need no rewrite then. Each item below is something the docs already say that is not true yet. Open the docs site to search engines (`DOCS_INDEXING`) and announce it only when this list is empty, and remove an item when the code catches up.

- **Container mode by default:** installation, "Containers and tools", the quick start, the tutorial and the guide prerequisites say that the tools run in the `taito-tools` image of the release (`ghcr.io/taitounited/taito-tools`) without any setting, and that only Docker and `taito-go` are needed. `defaultToolsRepository` is set, so a release build uses `ghcr.io/taitounited/taito-tools:VARIANT-VERSION`, but no image is published until the first tag with `PUBLISH_TOOLS_IMAGE` set, and while the repository is private the image needs `docker login ghcr.io`; see "Tools in a container or on the host" and "Private preview".
- **Release archives:** the installation page sends readers to the GitHub releases page, which has no release yet.
- **The GitHub Action and CI:** the CI/CD guides say that `uses: TaitoUnited/taito-go@v1.0.0` installs that release and that other CI services run the job in `ghcr.io/taitounited/taito-tools:VARIANT-VERSION`. No release and no tools image exist yet, and the version `1.0.0` in the examples is a placeholder for the first release that is not a preview. The Blacksmith section repeats what Blacksmith's documentation says (same runner image, Docker image cache per organization, evicted after 8 days); it is not verified by us. The guides also rely on the `taito-tools` image having no entry point of its own (Cloud Build steps set `entrypoint: taito-go`, GitLab and Azure set none).
- **Verified providers:** the "Provider status" table in `concepts/providers-and-plugins.mdx` lists Docker Compose, Kubernetes, Google Cloud and Google Cloud Run as verified. Verify each in a real project first (Docker Compose and Kubernetes also run in the integration suite).

Not written ahead, because the design is open: the direction of this file (no runtime, the complete migration, `variables`) until the decisions of section 0 are made; then Phase G writes it, and what is not true yet goes here. Also everything under "Product gaps", which the docs describe as it works today.

### Experimental providers

AWS, Azure, DigitalOcean, OpenShift and Linux hosts over SSH carry an **Experimental** badge: `sidebar.badge` in the front matter of the provider page (shown in the sidebar and under the page title), a note at the top of the page, and a row in the "Provider status" table. When a provider has been verified against the real service, remove all three.

### Extend the integration suite

`test/integration` runs the built binary against real tools in pinned container images and backends in local Docker containers. Mocks prove that Taito calls a tool as intended; only this suite proves that the tool accepts the call. Next, in order:

- **Phases A and B:** Compose interpolation from `variables`, a Terraform module with declared variables and a backend config, rendered Helm values, `environment apply` with secret generation and database users, tasks in a Compose service and with secret files.
- **More Kubernetes:** `kubernetes status --all` without `kubernetes.selector` (node details and usage) and `--all-namespaces`, `logs` of a failing pod and of another container, and the commands with a terminal (`shell`, `exec` and `database connect` with `--tty`), which need a pseudo-terminal in the harness.
- **More Terraform:** workspaces, if Taito gets a workspace setting (it has none; `TF_WORKSPACE` from the environment reaches Terraform untested), and a backend with real cloud credentials only in the cloud sandbox.
- **More Compose:** `compose shell`, which needs a terminal, and orphan containers with `start --clean`. On the SSH server: `start --clean` and `restart`, `--prod`, and the ssh check failing on an unknown host key and on a server without `docker`.
- **More tasks:** plugin tasks.
- **Recorded fixtures:** capture real tool output (`helm status --output json`, `terraform output -json`, `kubectl get pods -o json`) from the suite into `testdata/` and feed it to the unit-test mocks in place of hand-written JSON.
- **Golden files** for plans and JSON output, with an update flag, where tests now match substrings.
- **Tool versions:** the suite runs its tools from their own images by default, and from a `taito-tools` image with `TAITO_TOOLS_IMAGE`. Make the `taito-tools` image the default when CI can build or pull it, and keep the separate images only for what it lacks (Helm 3).
- **CI:** `ci.yaml` runs `make test-integration` on GitHub's Linux runners. The suite was written on macOS with OrbStack, so check its first runs there, and add a run with the `taito-tools` image.
- **Cloud sandbox, last:** only what local backends cannot fake (Cloud SQL proxy, Secret Manager, Cloud Run), in a dedicated project with teardown.

## 3. Packaging and release

- Make `release/package-preview` the normal release. After Phase F the archive holds only `bin/taito-go`, the completion files, `LICENSE` and `CHANGELOG.md`; no `legacy/` and no Linux companion binaries. The command stays `taito-go` until decision 4.
- **Private preview:** while the repository is private, release downloads need a GitHub session (`gh release download`), the action needs Settings, Actions, General, Access set to the organization and a `token` (a fine-grained PAT or a GitHub App token with contents read; the `github.token` of another repository cannot read this one), and the ghcr package inherits the repository's access, so pulls need `docker login ghcr.io` with `read:packages`, or the package made internal or public, or other repositories added under its Manage Actions access. The docs say so on the installation page, in the GitHub Actions guide and in `release-process.mdx`; remove those parts when the repository becomes public.
- **First preview:** not tagged until the runtime is removed (decision 6). The tree was made ready for `v1.0.0-preview.1` (CHANGELOG section, release notes from it, the default image, the action's `token` input) and the steps are under "Publish a release" in `contributing/release-process.mdx`: set `PUBLISH_TOOLS_IMAGE=true`, push the tag, check and publish the draft. Proven locally: the archives and their contents, installing one, `./test/package-preview`, `./test/github-action` with the preview version, the build job for amd64 and arm64 with `check-layers` and `taito-tools-versions`, and the publish step itself (both platforms, zstd, index annotations, no moving tags) into a local `registry:2`, from which both architectures pulled and ran in container mode. Not proven until the tag: the workflows on GitHub (the reusable `ci.yaml` from a tag, `gh release create --verify-tag` and its notes, the ghcr login and the first push that creates the package, the gha cache), how long QEMU takes for the arm64 variants on GitHub's amd64 runners (the job allows 3 hours), and that GitHub links the package to the repository from the index annotations.
- **Preview.2:** the first without the runtime, after Phase F. Its release notes say what was removed and point to the migration guide.
- Releases: sign the archives (and the image: provenance attestations are BuildKit's default `mode=min` only; no signatures or SBOMs). `CHANGELOG.md` holds the Go release notes; each release renames `## Unreleased` to its version before the tag, and `release.yaml` fails when the section is missing.

## 4. New repository

The code was imported from the `taito-go` branch of taito-cli (commit `190047b4`), the module path is `github.com/TaitoUnited/taito-go`, and the docs and the GitHub Action point to this repository. Still open:

- **CI:** the taito-cli workflows are replaced by `ci.yaml` (Go checks, Bats, the integration suite and the docs build), `tools-image.yaml`, `release.yaml` and `deploy-docs.yml`. The first run of `ci.yaml` passed the integration and docs jobs; the Go and Bats jobs failed and were fixed, so check the next run. `tools-image.yaml` now runs the CI checks before it publishes, and `release.yaml` has not run yet. On a tag both workflows call `ci.yaml`, so its jobs run twice, the integration suite and the macOS action job included, which costs Actions minutes in a private repository. Phase F removes the Bats job.
- **Container images:** only `docker/Dockerfile-*` refer to `ghcr.io/taitounited/taito-cli` and `taito-cli-deps`; Phase F deletes them. Inside those images the code is at `/taito-cli`.
- **Docs deployment:** `deploy-docs.yml` deploys the site from `main` on every push that changes `docs/` or the workflow. The site is hidden from search engines (a noindex robots meta tag on every page, no sitemap) until the repository variable `DOCS_INDEXING` is `on`. The steps are under "Documentation site" in `contributing/release-process.mdx`. GitHub Pages is set up and the workflow deploys: the site is live at `https://taitounited.github.io/taito-go/` with the noindex tag, and it is public although the repository is private (Pages of a private repository are public without GitHub Enterprise Cloud). Decide whether it stays up during the private preview, now that it still describes the compatibility runtime; to take it down, see "Publish the site".
- **"Last updated" dates of the docs:** `astro.config.mjs` sets `lastUpdated: true`, which reads each page's date from Git, but `deploy-docs.yml` checks out only the last commit, so every published page would show the date of that commit. Set `fetch-depth: 0` on its checkout step, or turn `lastUpdated` off.
- **Docs hosting:** the site defaults to `https://taitounited.github.io/taito-go/`, and the `# yaml-language-server` headers and JSON Schema IDs use that address. If the docs go elsewhere, set `DOCS_SITE` and `DOCS_BASE` and run `make docs`. On a host of its own the site's `robots.txt` takes effect too; see "Hidden or open to search engines" in `release-process.mdx`.
- **Contributor pages:** if the docs move from `/taito-go`, update the base path in `writing-documentation.mdx` and `docs/README.md`.
- **First release tag**, so users can pin the action to a tag instead of a commit SHA. The action installs the release of its tag, so the tag must have a published (not draft) release; optionally move a major tag such as `v1` after each release (see `contributing/release-process.mdx`).
- **The GitHub Action on Windows:** there are no Windows archives, so `action/install` fails on Windows runners with a message. Decide whether to support them.

### Tools in a container or on the host

Decided: Taito offers both, as a setting of each developer, and **container mode is the default** wherever a tools image is set, so that users need to install only Docker and `taito-go`. The image is named `taito-tools`.

- **`host` mode:** tools run from `PATH`. `tools.versions` in `taito.yaml` and `taito-go doctor --strict` keep the versions in line, and doctor tells how to install a missing tool.
- **`container` mode:** `taito-go` itself still runs on the host and wraps each tool call in `docker run --pull never` of the tools image, with the project mounted at its own path and only the credential directories that the tool needs (`toolCredentials` in `internal/process/container.go`: none for the database clients, `~/.config/gcloud` read-only for the Cloud SQL proxy, the cloud directories and `~/.kube` for `kubectl` and `helm`, all of them for `terraform` with `~/.ssh` read-only). Before the first tool of a command, Taito checks that Docker has the image and pulls it, visibly, when it does not; `doctor` checks the image and the tools in it without pulling. Docker and Compose, browsers, editors and tasks without an `image` stay on the host. `test/integration` already runs tools this way.

Still to build, in order:

1. **Publish the `taito-tools` image.** `docker/tools` builds it in the variants `base`, `gcp`, `aws`, `azure` and `all`, and the integration suite passes with its tools. Each provider's tools are one `COPY --link` layer, so `gcp`, `aws` and `azure` share their provider layer with `all`, and every variant shares the layers of `base`, when they come from one build (`docker/tools/docker-bake.hcl`; `docker/tools/check-layers` checks it). `gsutil`, `bq`, the AWS CLI examples and completer, and pip, setuptools and the build files of the bundled Pythons are left out. `tools-image.yaml` builds them on pull requests, and on a `v*` tag publishes both architectures to `ghcr.io/taitounited/taito-tools` as `VARIANT-VERSION`, with zstd layers, but only when the repository variable `PUBLISH_TOOLS_IMAGE` is `true`: set it to publish. Still open:
   - **Unverified:** the workflow itself with `docker/bake-action` (its first run is the next pull request that changes `docker/tools`, or the first tag), the arm64 build under QEMU on GitHub's runners (locally the amd64 build ran under Rosetta in OrbStack in 3 minutes, and both platforms of all five variants in 4 minutes), zstd in a real registry (only a local `registry:2` was tried), and how an engine older than Docker 23.0 or containerd 1.5 fails on the zstd layers. `gcloud storage cp`, which replaced `gsutil cp` for Google Cloud assets, has not run against real Cloud Storage.
   - **Gone from the image:** `aws help` (no examples, no groff) and `az extension add` (no pip). Add them back if a command or a user needs them.
   - **Smaller still:** the Google Cloud CLI keeps its bundled Python (109 MB after the trims). Debian's Python 3.13 would add 24 MB to base instead, but loses the bundled cryptography and gRPC and is untested with `gcloud`. The Azure CLI's SDKs (484 MB) carry many API versions each.
   - **Pinned downloads:** the AWS CLI installer is checked against the key of the AWS CLI Team in `docker/tools/aws-cli.asc`, which expires on 2027-07-01: replace it and `aws_cli_fingerprint` in `docker/tools/install` when AWS publishes the new one, or the build fails. `CLOUD_SQL_PROXY_SHA256_*` in the Dockerfile change with `CLOUD_SQL_PROXY_VERSION` (Google publishes them only in the release notes). The actions of the workflows are pinned to commit SHAs: update the SHA and its version comment together (Dependabot could).
   - Rebuilds between releases for tool updates (dated tags), a check that reports newer tool versions, and the tools that the Bash version's image had and this one leaves out because no Go command runs them (`doctl`, `oc`, `ansible`, `k9s`, Node.js). CI uses the same image, with `taito-go` in it running in host mode. The `taito` second name of `taito-go` in the image goes in Phase F (decision 9).
2. **Finish container mode.** `TAITO_TOOLS=container` runs the tools in `tools.image` or `TAITO_TOOLS_IMAGE` (`process.Container`), and `test/integration` covers the database commands, Sqitch and Terraform that way. Still open:
   - **Without the host network** (Docker Desktop by default, Colima), Taito rewrites loopback hosts in arguments and settings to `host.docker.internal` and publishes the ports of proxies and port-forwards. Not covered: hosts inside files, such as a kubeconfig of a local cluster at `127.0.0.1`, and Linux with a bridge network, where `host.docker.internal` does not reach ports published at `127.0.0.1`. Not tried with Docker Desktop or Colima themselves, only with OrbStack and `TAITO_TOOLS_NETWORK`.
   - **Sign-in:** `gcloud auth login` and `aws sso login` in a container cannot open a browser.
   - **Piped input in workflows:** only the last command of one `RunAll` sequence gets input that is not a terminal; `environment` workflows run their steps one by one, so the first tool step takes it.
   - **Start-up cost:** one container for each tool call; a session container with `docker exec` avoids it.
   - **A proxy container** is removed when Taito has to kill its `docker` client, but not when Taito itself is killed. Proxies are named `taito-cloud-sql-proxy-PID-SUFFIX` (or `taito-kubectl-…`) in the foreground and in the background.
   - **Credential mounts:** when the project or the working directory is the home directory itself, the whole home directory is mounted and the per-tool narrowing does not apply. The read-only choices (`~/.ssh` for Terraform, `~/.config/gcloud` for the Cloud SQL proxy) are not yet tried against real Git modules over SSH or a real Cloud SQL proxy (one with `--gcloud-auth` gets the directory writable).
   - **`--plan`** does not say whether Docker has the tools image; `doctor` does.
   - **Tests:** Helm, the Cloud SQL proxy and a terminal in container mode, and Docker Desktop.
3. **The default image.** The mode is settled: `TAITO_TOOLS`, then `tools.mode` of `~/.taito/settings.yaml`, and otherwise the tools image when one is set (`TAITO_TOOLS_IMAGE`, `tools.image` of the project or of the settings file) and `PATH` when none is or Docker is missing. The variant is settled too: `{variant}` in an image becomes `tools.variant`, or the variant of the clouds that any environment of the project uses (`project.File.Clouds`). `defaultToolsRepository` in `internal/cli/tools.go` is `ghcr.io/taitounited/taito-tools`, so the default of a release build (a version such as `1.0.0` or `1.0.0-preview.1`) is `REPOSITORY:{variant}-VERSION`; a development build and the `0.0.0-…` packaging tests have no default and run the tools from `PATH`. Still open: the variant detection does not see the providers of Terraform modules or an AKS context (Azure shows only in `zone` and in the `legacy` section, which goes in Phase F), for which `tools.variant` is the answer; and a command that writes the settings file (`taito-go config tools`).
4. **Docs:** installation and "Containers and tools" already describe container mode as the default (see "Docs ahead of the code"). The CI/CD guides use the binary and the tools of the runner on GitHub Actions and Blacksmith, and the `taito-tools` image elsewhere. "The tools image of Taito CLI 1.x commands" in `concepts/containers-and-tools.mdx` still sends CI users to the `ci` images; Phase G removes it.

## 5. Open questions

- **Usage:** which providers do current Taito projects use? That decides what to test first, what the migration must map (Phase D) and what to deprecate.
- **Projects still on the Bash version:** answered by the direction: they keep the Bash version until they migrate; the Go version does not run them. Open: whether to announce an end of maintenance for the Bash version.
- **Step protocol variables:** with `legacyEnvironment` gone (decision 8), should version 2 steps receive only the JSON context, or also the `TAITO_*` variables and `variables` of Phase A by default?

## 6. Product gaps

Gaps and bugs of the Go version that the docs work around or explain. Each was checked against the code. When one is fixed, update the docs pages that mention it (search `docs/src/content/docs` for the symptom) and remove it here. Items that existed only because of the compatibility runtime are gone from this list: they are part of the plan in section 1 (Phase A replaces the Compose variables of `taito-user-config.sh` and `legacy.variables`, Phase D the drafts of `images` and `deployments` as comments, Phase F the Bash library of `legacyEnvironment` executables and the unpinned fetch of Bash extensions, Phase H the zones of Bash templates).

Severity: **bug** (wrong or misleading behaviour), **gap** (a missing feature that users of the Bash version or the docs expect), **polish** (wording, naming, convenience).

### Command line

#### User and organization defaults are not verified in a real project (gap)

- **Symptom:** `~/.taito/defaults.yaml`, the organization defaults of
  `defaults.organization` and `taito.user.yaml` are merged with `taito.yaml`
  by the Go commands (unit tests and a manual run only). Still open:
  `taito-go extension fetch` and `--update` do not fetch remote organization
  defaults (the first command that loads `taito.yaml` fetches them, also
  with `config validate` without `--fetch`); a remote source must name a
  `.yaml` file after its colon; the `taito-config-ORG.sh` files of the Bash
  version have no Go counterpart (the organization defaults come from the
  project); `config migrate --user-defaults` maps no setting, as none of the
  Bash user settings has a place in the user defaults, and only lists them.
  Decided: the user defaults cannot list `plugins`, as CI/CD does not read
  them and their hooks and steps would make a deployment from one computer
  differ; the organization defaults can, and plans name the file in a
  `# Plugins from` line. Defaults also merge into a zone, which needs `name`
  to use `${project.name}` (`zone.name` is not the project name).
- **Where:** `internal/project/defaults.go`, `developerFiles` in
  `internal/cli/settings.go`.
- **Fix:** try an organization defaults repository with two real projects,
  in CI too; decide whether `extension fetch` should fetch the organization
  defaults (that code belongs to `internal/extension` and the extension
  commands).

#### Environment patterns are not verified in a real project (gap)

- **Symptom:** `environments` accepts patterns such as `pr-*`, with
  `extends`, `${env.name}` and `${env.suffix}`, and `config migrate` writes
  them for the PR and feature environments of Bash projects when it can
  check the result. Unit tests, the preview and a migrated copy of one real
  project cover them; no real PR environment has been created or destroyed
  with them, and the `pr-*` workflow of the CI guide has not run on GitHub.
  What enumerates the environments of a project (`MarkShared`,
  `File.Clouds`, `ComposeWarnings`, the secret-file check of
  `config validate`, `doctor`) counts a pattern by one sample name, `pr-1`
  or `pr-2` (`File.Samples`), so a pattern whose settings differ between its
  names in other ways than the name itself is judged by that sample.
  `environment destroy --secrets` and `secret remove/generate --all` keep
  the secrets that a pattern shares, but only the recording runner has
  checked it.
- **Where:** `internal/project/environment_pattern.go`,
  `internal/project/legacy_patterns.go`.
- **Fix:** create and destroy one PR environment of a migrated project with
  `taito-go deploy` (Phase I).

#### config migrate finds only common forms of environments set up by name (gap)

- **Symptom:** the migration finds `env-NAME.sh` files that no migrated
  environment sources, and tests of `taito_env` or `taito_target_env`
  against a glob with a literal prefix, including `case` labels, and
  converts them to patterns when two sample names (`PREFIX8642` and
  `PREFIX73`) give the same settings apart from the name and the exports
  match the Bash version. It misses regular expression matches (`=~`), tests
  through other variables and other forms, and then writes `taito.yaml`
  without a warning, although those environments stop working. It does not
  convert a pattern whose prefix has no `-`, `.` or `_` at the end (such as
  `pr*`), values derived from the name in other ways than by including it
  (such as its length), more than five patterns, or patterns that make a
  zone or enable other version 2 plugins; those get a review note and need
  `--accept-lost-environments`. It leaves out, with a review note, the
  patterns that only the generic files of the Bash project template set up
  (`f-*` and `h-*` of full-stack-template; `--include-template-patterns`
  converts them): it tells them by their files being under
  `scripts/taito/config/`, their samples running as environments of their
  own, and their sourcing no file of their own. A project that customized
  `scripts/taito/config/main.sh` for such a pattern loses it without a
  warning.
- **Where:** `internal/project/legacy_environments.go`,
  `internal/project/legacy_patterns.go`.
- **Fix:** evaluate the configuration with a few sample names, such as
  `pr-1` and `f-x`, even without a detected pattern, and report the
  settings that differ from the base environment (part of Phase D's
  verification).

#### config migrate maps the secrets of some stores only (gap)

- **Symptom:** `config migrate` maps `taito_secrets` to `secrets` entries
  only where the store of the Bash version is unambiguous: the files of the
  docker-compose plugin in `local`, Google Secret Manager with the
  gcp-secrets plugin, and AWS Secrets Manager or the SSM Parameter Store
  with the aws-secrets or aws-secrets-ssm plugin
  (`/LOCATION/NAMESPACE/NAME.PROPERTY`, as `internal/secret/aws.go` names
  them), when it is not a backup and no kubectl plugin is enabled. An AWS
  secret whose method the plugins store in base64 (`file`, `htpasswd`, …) is
  left out with a note, as the `aws` store reads values as they are; the
  AWS mapping was checked against the plugin code and unit tests only, not a
  real account. Kubernetes secrets (the Bash name maps to a secret and key,
  but a `/NAMESPACE` suffix and the context do not fit the `kubernetes`
  section, which the migration does not write), Azure and the files
  of remote docker-compose hosts get a review note. The methods become
  `generate` settings (`random` a string of 48, `random-N`,
  `random-words[-N]`, `random-uuid`, `manual[-N]`); in `local` that makes
  `secret generate` store a random value where the Bash version used
  `taito_default_password` (decision to confirm). Names that differ only
  in `_` and `-`, or that differ between environments beyond the
  `PROJECT-ENV-` prefix, become separate entries. A sample of a converted
  pattern, such as `pr-*` with `taito_env=dev`, gets the entries of `dev`.
  The store settings that the secrets of an environment share go to
  `secretDefaults` when the result resolves to the same secrets
  (`internal/project/legacy_secret_defaults.go`); only fluxio-itp and the
  test fixtures have been converted so far. Nothing more can be mapped without a new store or the `kubernetes`
  section: a Kubernetes entry names a secret of the namespace of
  `kubernetes`, and the migration cannot write that section reliably
  (`taito_namespace` and the kube context of the Bash version are created
  by its runtime, not configured).
- **Where:** `secrets` in `internal/project/legacy_secrets.go`.
- **Fix:** map Kubernetes secrets once the migration writes the
  `kubernetes` section (Phase D), with `secretDefaults.kubernetes` set to
  `name: ${project.name}-${env.name}-${secret.group}` and
  `key: ${secret.property}`, the layout of the Bash version.

#### Secret names keep the `.PROPERTY` suffix of the Bash version (decision 12)

- **Symptom:** migrated secrets keep their Bash names, such as
  `api-key.secret` and `db-app.password`. The suffix is the property of the
  Bash version: it (`internal/secret.SplitName`, the Bash stores and
  plugins) keeps every property of one `NAME` together, such as the keys of
  one Kubernetes secret. The Go commands treat a name as a whole, and names
  without a dot work in every store; the docs show suffix-less names for new
  projects.
- **Decision so far:** names are not renamed. The reasons given were the
  Bash commands that run through the runtime and `legacy.variables`
  (`taito_secrets`), which go in Phase F, and the file names that
  `compose copy-secrets` writes on servers, `passwordSecret` and
  `secretRefs`, which stay. A rename, such as `api-key.secret` to `api-key`,
  could come with a `config migrate --rename-secrets` option; each renamed
  secret would then name its store explicitly, because a template cannot
  make `api-key_secret` from `api-key`.
- **Where:** `legacySecret` in `internal/project/legacy_secrets.go`.

#### Styled output does not cover every command (polish)

- **Symptom:** in a terminal, `internal/ui` styles doctor, plans (with
  `# removes data` after destructive steps, from `process.Destructive`),
  `config validate`, `links`, `task list`, the secret plans, questions,
  `--verbose` traces, the `taito-go:` notes and the `config migrate`
  report, which wraps to the terminal (`Paragraph`, `Entries`, `Fields`
  with `Wrap`). Symbols, tables and trees fall back to ASCII outside UTF-8.
  Still plain: the `config explain` report (aligned text of its own).
  `process.Destructive` reads only the arguments, so a `DROP` read from
  stdin or a file is not marked. Checked by unit tests and pty captures,
  not by eye in a real terminal. The styling of the runtime's output goes
  with it in Phase F.
- **Fix:** low priority; put `config explain` on `internal/ui` blocks.

#### `local` with a remote database or secret of its own is not refused (known limit)

- **Symptom:** with `--env local`, or without `--env`, the secret, database
  and task commands refuse a remote secret or database that `local`
  inherits from the base settings when another environment, or a pattern
  such as `pr-*` by a sample name, has the same one (`MarkShared`). A remote entry that `local` sets itself, or that only
  `local` uses, is allowed, as is a direct connection to a host name
  without a domain, which `Database.Remote` counts as local (the service
  name of a Compose database). A host name without a domain that resolves to
  another computer, such as one of a search domain, looks local. The rule
  also does not cover `extension run`, which runs any plugin step, nor
  `image bake`, whose Bake file may push.
- **Where:** `localDatabase` and `secretRef` in
  `internal/ops/environment.go`; `MarkShared` in
  `internal/project/shared.go`.
- **Fix:** if projects need it, a setting that marks a database as remote.

#### config migrate cannot tell prose with a code extension from a reader (polish)

- **Symptom:** the reader scan of `config migrate` ignores comments: `#`
  lines of shell, YAML, Python, Ruby, Terraform, Dockerfiles and similar
  files, and `//` lines of JavaScript, TypeScript, Go and HCL, so a
  commented `docs/example.sh` or a `# …` line of `notes.yaml` no longer
  keeps a setting. A setting named in plain text of a code file, such as a
  string in a YAML value or a block comment (`/* */`), still counts as read.
  In Phase D the scan decides what goes to `variables` and what goes on the
  checklist, so a false reader costs a variable or a checklist line.
- **Where:** `readerName`, `readerContent` and `withoutComments` in
  `internal/project/legacy_readers.go`.
- **Fix:** low priority.

### Local development

#### `compose run` on a server may build a missing image (known limit)

- **Symptom:** `start`, `restart` and `recreate` with `--env` pass
  `--no-build` unless `--build` is given, but `docker compose run` has no
  `--no-build`, so `run` builds an image with a `build:` section that the
  server lacks, from the build context of the local computer.
- **Where:** `compose.Request.Plan` in `internal/compose/compose.go`.
- **Fix:** none in Compose; check for the image first if it matters.

#### The temporary Docker configuration of `compose.registry` stays if Taito is killed (known limit)

- **Symptom:** for the Docker calls that may pull on a server, Taito writes
  a `config.json` with the registry password to a private temporary
  directory (mode 0700, file 0600) and removes it afterwards. A `kill -9`
  or a crash leaves it in the temporary directory of the user.
- **Where:** `compose.DockerConfig` in `internal/compose/registry.go`,
  `composePrepare` in `internal/cli/compose_run.go`.
- **Fix:** remove stale `taito-docker-*` directories at start, or pass the
  credentials through a credential helper of Taito instead. The secret
  files of tasks have the same limit; see "Secrets".

#### The SSH tunnel of a database does not default to `compose.host` (decided against)

- **Decision:** `proxy.ssh.server` stays explicit, also for the database of
  an environment on a Compose server. A default would need
  `proxy.ssh.server` to become optional only where `compose.host` is set,
  the port of `compose.host` passed to the tunnel as `-p` (the tunnel takes
  no port today), and a rule for which wins in `config explain`. The
  explicit setting also keeps a database on another host, such as a managed
  database behind the same bastion, from silently going through the Compose
  server. The docs (`providers/linux-ssh.mdx`) say so and use an SSH config
  `Host` in both settings. Revisit only if real projects repeat it.

#### The Docker calls to a Compose server do not share an SSH connection (decided against)

- **Decision:** Taito copies all secrets over one SSH connection, but each
  Docker call still opens its own, and Compose may open several: a
  deployment with secrets opened 6 connections against the `docker:dind`
  server of the integration suite. Sharing them would need a wrapper `ssh`
  on the `PATH` of Docker or a change to the user's SSH configuration,
  which Taito leaves alone. With `ControlMaster auto` and `ControlPersist`
  in the SSH configuration of the test, the deployment took 4.6 s instead of
  5.1 s and the whole Compose server test 17.8 s instead of 22.5 s, over
  loopback; the gain grows with the round-trip time. The docs
  (`guides/deploy/compose-server.mdx`) show the `~/.ssh/config` lines.

### Plugins

#### Plugins in the Go commands are verified with fixtures only (gap)

- **Symptom:** version 2 plugin `commands`, `hooks`, `steps` and
  `providers.secretStore` work in the Go commands (`deploy`, the
  `environment` and `zone` workflows, the hooked commands,
  `secrets.NAME.plugin`). Before hooks run just before the first program of
  a command, after its checks and confirmation. Only Go tests with the
  recording runner and the fixture plugin of `test/testdata/plugins/fixture`
  in `test/go-preview` have run them; no real plugin, and not the
  integration suite.
- **Where:** `internal/plugins`; `internal/cli/plugins.go`,
  `plugin_commands.go`, `plugin_checks.go`; `runWorkflowSteps` in
  `internal/cli/environment.go`; `internal/ops/secret_plugin.go`.
- **Fix:** run a real plugin (such as a chat notification after `deploy`, or
  a Vault store) in a project, and add the fixture plugin to
  `make test-integration` with a Helm or Terraform step to anchor to.

#### A plugin executable named like a tool runs in the tools container (polish)

- **Symptom:** the docs say that steps, commands and hooks run on the host,
  also in container mode. That holds for executables of the plugin
  (`./bin/notify`, which are absolute paths by then) and for programs that
  the tools image lacks, but in container mode a `run` whose program is a
  tool of the image, such as `[kubectl, apply, -f, x.yaml]`, goes into the
  tools container, which does not get `TAITO_CONTEXT`, `TAITO_OUTPUT` or the
  plugin directory mounted.
- **Where:** `process.ContainerTool` in `internal/process/container.go`;
  `Session` in `internal/plugins/session.go`.
- **Fix:** mark the commands of plugins to run on the host, or document that
  such a step should call the tool from a script of the plugin.

#### The secret commands run no plugin hooks (polish)

- **Symptom:** `taito-go secret read`, `write`, `generate` and `remove` run no
  hooks, unlike the other Go commands of a project, so a hook cannot, for
  example, log in to a vault first. Their reference pages say so.
- **Where:** the `secret` commands in `internal/cli/commands_data.go` use
  `run`, not `runConfig`, which `withPlugins` wraps.
- **Fix:** move them to `runConfig` and pin that the secret value never
  reaches a hook (hooks get only the command arguments).

### Secrets

#### `secret generate --all --replace` leaves out shared secrets (decision to confirm)

- **Symptom:** `secret generate --all --replace` leaves out the secrets that
  another environment or pattern shares, also for `dev`, whose secrets a
  `pr-*` that extends it shares: rotating them from `dev` takes their
  names. `environment apply` never replaces a value, so it is not affected.
- **Where:** `internal/cli/secret_generate.go`.
- **Fix:** confirm or change the rule.

#### The Bash secret methods `template` and `copy/` have no `generate` type (decided against, owner may change)

- **Decision:** `config migrate` lists them for review. A `template-NAME`
  secret was a file rendered from other secrets: a task renders it and
  stores it with `secret write`, or the deployment renders it. A
  `copy/NAMESPACE` secret is the same store entry in two places: name the
  entry in both environments, or let the environment `extends` the other.
- **Where:** `legacyGenerate` in `internal/project/legacy_secrets.go`.

#### The secret files of a task stay if Taito is killed (known limit)

- **Symptom:** `secretFiles` writes the secrets to a `taito-secrets-*`
  directory (0700, files 0600) in the temporary directory of the user and
  removes it when the task ends, also after an interrupt. A `kill -9` or a
  crash leaves it, like the Docker configuration of `compose.registry`.
  `secret export --dir` leaves its files on purpose; the command prints the
  `rm -rf` line, and a CI job should run it in an `always` step.
- **Where:** `prepareTask` in `internal/cli/task.go`; `secret_export.go`.
- **Fix:** remove stale `taito-secrets-*` directories at start.

#### Secret stores beyond Google, AWS, Kubernetes and files (gap)

- **Symptom:** `secrets.NAME` supports `kubernetes`, `google`, `aws` and
  `file`. The AWS store (Secrets Manager and the SSM Parameter Store) is
  tested with the recording runner only. Azure Key Vault and HashiCorp
  Vault have no store: the Bash version had none either (`azure-secrets`
  serves only a database token, `vault-secrets` is empty). `aws.profile` is
  left out when `AWS_ACCESS_KEY_ID` is set, as the Bash version did;
  untried against a real account.
- **Where:** `Secret` in `internal/project/connection.go`;
  `internal/secret/aws.go`.
- **Fix:** verify the AWS store against a real account and remove its
  Experimental note; add Key Vault (`az keyvault secret`, value on stdin with
  `--file /dev/stdin`) and Vault (`vault kv`, value with `-` on stdin) when a
  project needs them.

### Databases

#### Managed database users on managed servers, and what `config migrate` writes (gap)

- **Symptom:** `environment apply` creates the databases with `create`
  and their users, and `environment destroy --databases
  [--database-users]` and `database users --drop` drop them. No command
  finds a user that a role no longer names. The collation of the Bash
  version is not applied (`initFile` covers `db.sql`). `config migrate`
  writes `passwordSecret` of the database for the role that the commands
  connect as, and `connectPasswordSecret` for the other roles with a
  mapped secret; it gives no role a `passwordSecret`, as the users of a
  Bash project exist, but it writes `create: true` where the Bash
  configuration had it. So in a migrated project apply checks for the
  database as the manager, creates it as the manager when it is missing,
  and creates no users: in a new environment, where the manager does not
  exist yet, the check fails and apply stops with a message that names
  `--skip-databases` (seen in the plan of the fluxio-itp copy; Phase D
  decides whether migrate writes `masterUser` and managed roles for the
  environments that apply creates, such as `pr-*`). `environment apply` of
  a migrated project also asks for, or in CI/CD fails on, each `manual` or
  `file` secret that has no value yet; `--skip-secrets` leaves them out. Tried against local PostgreSQL and MySQL only: on
  managed servers (Cloud SQL, RDS, Azure) the administrator may lack what
  the statements need, such as granting `pg_signal_backend` or dropping a
  role that owns objects elsewhere. MySQL passwords are sent as clear SQL
  (no client-side hash that works with `caching_sha2_password`).
- **Where:** `Roles` in `internal/database/roles.go`; `DatabaseLifecycle`
  in `internal/ops/providers.go`; `internal/cli/environment_prepare.go`;
  `internal/project/legacy_migrate.go`.
- **Fix:** verify on each managed service; Phase D for the migration.

#### A task in a container cannot reach the proxy of a remote database (known limit)

- **Symptom:** `database migrate` starts the `cloudSQL`, `kubernetes` or
  `ssh` proxy on this computer and gives the task `TAITO_DATABASE_HOST`
  127.0.0.1 with the port of the proxy. A task with `image` or `compose`
  runs in a container, where that address is the container itself, so it
  migrates a remote database only when the container shares the network of
  the host (Linux `network_mode: host`) or the task is a host command. A
  database with a `local` proxy is given as its `host` and `port`, which
  the Compose network resolves.
- **Where:** `databaseVariables` in `internal/cli/commands_data.go`.
- **Fix:** bind the proxy to an address that containers reach
  (`host.docker.internal`) when the task runs in a container, or run the
  proxy as a sidecar; decide when a project needs it.

#### Tasks with `compose` run on the Docker engine of this computer only (known limit)

- **Symptom:** a `compose` task runs `docker compose run` or `exec` on the
  local Docker engine also with `--env` of an environment with
  `compose.host`; it does not run in a service on the server. With `files`
  it uses its own Compose files and project name, as a test suite does.
  `taito-go compose run --env ENV` and `compose exec --env ENV` reach the
  server.
- **Where:** `composeInvocation` in `internal/cli/task_container.go`.
- **Fix:** a `compose.remote` setting of the task if a project needs it.

#### No Systems Manager or Azure Bastion proxy (gap)

- **Symptom:** the database commands start the `cloudSQL`, `kubernetes` or
  `ssh` proxy of a database themselves. A private RDS or Azure database is
  reached through an `ssh` proxy to a bastion, which the docs describe;
  AWS Systems Manager port forwarding, Azure Bastion and IAM-based tunnels
  need the user to open them and mark the database `proxy.local`. `--plan`
  of a database command names the proxy it would start in a `# Proxy` line
  (`proxy` in the JSON plan), but not as a step with its command;
  `taito-go database proxy --plan` shows that command.
- **Where:** `internal/project/connection.go` (proxy kinds); `throughProxy`
  in `internal/cli/commands_data.go`.
- **Fix:** add an `ssm` proxy (`aws ssm start-session --document-name
  AWS-StartPortForwardingSessionToRemoteHost`) when a project needs it;
  show the proxy command as a step of the plan.

### Build and deploy

#### Module-relative Terraform paths and `-state` without a backend block (polish)

- **Symptom:** `state` and `backendConfigs` are relative to the project
  root. A path that exists only relative to the module directory is still
  used, with a deprecation note; a module without `backend "local"` still
  gets the deprecated `-state` (Terraform prints
  `Warning: Deprecated flag: -state`). Taito detects the block by reading the
  `.tf` files as text.
- **Where:** `TerraformModule.Files` in `internal/project/deployment.go`;
  `DeclaresLocalBackend` in `internal/terraform/deployment.go`.
- **Fix:** drop the module-relative fallback after a release or two; when
  Terraform removes `-state`, require `backend "local" {}` for `state`, or
  reject `state` without it in `config validate`.

### Infrastructure zones

#### Zone commands without lifecycle workflows (gap, Phase H)

- **Symptom:** `taito-go zone apply`, `destroy`, `init` and `status` run the
  workflows of `deployments.lifecycle` in a zone directory, without `--env`,
  and `zone doctor` runs the doctor checks for the zone. A zone created from
  a Bash infrastructure template has no such workflows: its Terraform module
  reads the `*.yaml` files of the zone rendered into `*.json.tmp`
  variables, and its `zone apply` is an interactive sequence of plugin steps
  (secrets, certificates, the registry secret, DNS guidance, placeholders,
  the remote state switch, bastion keys). Today such a zone, which lists its
  plugins in `legacy.plugins`, runs the Bash commands through the runtime
  (`legacyZone` in `internal/cli/zone.go`), as do `zone create`,
  `zone maintenance` and `pool drain`. After Phase F it stays with the Bash
  version (decision 7). `config migrate` writes no `deployments` for a zone.
- **Where:** `internal/cli/zone.go`; the Bash steps in `internal/bridge`
  `native_*_zone.go` and `workflow_environments.go`, as the reference for
  the new templates.
- **Fix:** Phase H: infrastructure templates whose `taito.yaml` has the
  workflows (Terraform variables in `.tfvars` files or `variables`), with
  tasks for the interactive steps they keep. Decide also whether
  `zone apply` should confirm the zone as the Bash version did; today only
  `zone destroy` always asks.

### Release

#### The command is `taito-go` until the owner asks for the rename (decision 4)

- **Today:** the Go version is installed and run as `taito-go`. The release
  bundle, the checkout, the GitHub Action and the completion files put
  nothing named `taito` on `PATH`; the docs and every message say
  `taito-go`. `cliname.Command` is the one source of the name; the
  compatibility runtime uses `taito_go_command`, which goes in Phase F.
  Only the `taito-tools` image also has `taito`, as a second name (decision
  9 removes it in Phase F). See "Use both versions side by side" in
  `legacy/migrate.mdx`, which Phase G replaces: with the new direction both
  commands live side by side per project, not per command.
- **Open:** sign the bundles in `release.yaml`.
- **To rename `taito-go` to `taito`:** set `cliname.Command`, the default of
  `commandName()` already being `taito`; rename the binary in `make build`,
  `release/package-preview`, `release/activate-preview`, `action/install`,
  `action/run` and the tests (`bin/taito-go`, the `taito-go_VERSION_*`
  archive and checksum names, which `action/install` downloads, in the same
  commit); the completion files (`_taito-go`, `complete -F _taito_go
  taito-go`); the `taito` name in the `taito-tools` image; the check of
  `preferOwnLauncher` (a binary named `rootName`), if it survives Phase F;
  and the docs (`make docs`, the samples, and the hand-written pages, which
  say `taito-go` about 1,700 times). Migrated projects then change
  `taito-go` to `taito` in their scripts, tasks, plugin steps and CI, or
  keep a link; `config migrate` should write whichever name is current.
- **With the rename:** `taito` in a directory with only `taito-config.sh`
  says that the project uses the Bash version and names `config migrate`
  (decision 3).

## 7. Final review and polish

Do this after the phases above.

### Code review and cleanup

- **Review:** one round is done: the Go code, the scripts and the workflows were read and about 70 findings fixed. Repeat it after Phase F, before the release. Left open from that round:
  - **Workflow lint:** actionlint (with shellcheck) finds nothing; zizmor `--offline` leaves only `self-repository` (help level: `uses: ./` could use the self-repository syntax) and informational `anonymous-definition` findings.
- **Independent review of `ecf7ec9` (Codex, 2026-12-14):** 32 findings, 28 fixed, nearly all with a test (a destroy dry run that deleted databases and secrets, a second `--env` that replaced the first, shared secrets and databases under other aliases, a credential in a diagnostic or the migration checklist, a rendered file that replaced an existing one, and others). Left open from it:
  - **Proxy port in use (finding 8):** a database command uses whatever listens on the port of its proxy, and now says so. It cannot tell where the port leads. Decide: start the proxies that Taito opens on a free port of their own, and take an open port only with an option. `database proxy` in one terminal and a command in another is documented and would need the option.
  - **Plugin `plan` programs run under `--plan` (finding 18):** by design and documented in `extend/plugins.mdx`: a plugin of the project is trusted like its tasks. Decide whether a plan should take descriptions from the manifest only, and run the program with an option.
  - **Downloads of the tools image (finding 29):** `docker/tools/install` checks kubectl, Helm, Terraform and kubelogin against a checksum from the same server, takes APT repository keys without a fingerprint, and installs the packages of those repositories at whatever version is current. Fix: commit the SHA-256 of each archive per architecture beside its version in `docker/tools/Dockerfile`, check the fingerprint of each repository key as for the AWS CLI key, and pin the package versions.
  - **Helm dry run builds chart dependencies (finding 32):** `helm dependency build` runs before `helm upgrade --dry-run=client` and writes `charts/` of the chart. Without it the dry run of a chart with dependencies fails. Fix: build them in a temporary copy of the chart for a dry run.
  - **Docker context:** a local compose command asks before it removes containers on the engine of another computer that `DOCKER_HOST` selects (finding 7). An engine that a Docker context selects (`docker context use`, `DOCKER_CONTEXT`) is not detected: it takes `docker context inspect`.
  - **Streamed diagnostics:** the secret inputs of a command are removed from its captured diagnostics and from its streamed stderr chunk by chunk (finding 9), so a value that a tool prints across two writes can pass.
  - **A pattern without a sample:** `File.Samples` tries the suffixes 1 to 1000 for a pattern (finding 5). A project that names all of them has no sample, and the shared-resource check does not see the pattern.
- **Second independent review, of `381fcf3` (Codex, 2026-12-14):** 22 findings, all valid; 17 fixed with tests and 5 fixed in part (an address that names `local` beside a later `--env`, the identity of a database host, a file secret and a plugin secret, an export that removed a file that it did not write, a checklist written over notes and after the project files were edited, a failed `taito-config.sh` that passed the check, and others). Left open from it:
  - **MySQL passwords in SQL (finding 8):** PostgreSQL gets a verifier, and a password that has none (not ASCII) is refused. MySQL still gets the password in `CREATE USER … IDENTIFIED BY`, on stdin. MySQL replaces it in its own logs unless it runs with `--log-raw`; a proxy or another server may log it. Fix: send `IDENTIFIED WITH caching_sha2_password AS` with a hash that Taito computes, verified against MySQL 8 and 9 in the integration suite, and decide what MariaDB gets.
  - **Rendered files (finding 7):** a chosen `render.output` is created with `O_EXCL`, and cleanup removes only the file that was written. Two things stay. The check that the path stays inside the project is a check before the write: a directory replaced by a symbolic link in between passes. Fix: write through `os.Root`. And two runs at once for one module and environment share `.taito/rendered/KIND-ALIAS-ENV`, so one can read the file of the other, which differs when their image tags do; a name of its own for each run would make a plan name another file than the run writes. Decide whether that matters: Terraform locks the state for such runs, Helm does not.
  - **Secret diagnostics (finding 9):** every command that carries a secret, in its input or its environment, has the values removed from its diagnostics. Standard output is not filtered, since it is the result of the command, and a value shorter than four characters, or one that the tool prints in another encoding, passes.
  - **Source lines in the migration report (finding 10):** the report and the checklist show the lines that they are about, with credentials masked by pattern (`internal/project/mask.go`). A credential in a shape that no pattern knows is shown. Decide: keep the lines, which is what makes the report usable, or show file and line only unless `--verbose` is given.
  - **Plan of `secret write --create` (finding 16):** the plan shows the read and names the conditional creation for Kubernetes; for the other stores it says in a note that a missing secret is created first. Fix: have each store return its conditional commands for a plan.
- **Second review round** of the code of 6e3a0e6..5f66876 (remote Compose, the SSH tunnel, SCRAM, secret generate and remove, the AWS store, container mode, patterns, the migration readers, the GitHub Action). Fixed: a tools image from `TAITO_TOOLS_IMAGE` or the user settings that `docker` would read as an option, workflow commands in the error messages of `action/install` and `action/run`, and the tag behind `/releases/latest`. Left open (all low):
  - **Shell quoting on Compose servers:** `Host.SSH` in `internal/compose/host.go` quotes for POSIX sh, bash and zsh. A fish login shell reads `\'` inside single quotes as an escape, and `compose.secrets.directory` allows backslashes. Fix: refuse `\` in the directory (`hostPathPattern` in `internal/project/compose.go`), or document that the SSH user's login shell must be POSIX-like.
  - **Container mounts:** `Container.Wrap` in `internal/process/container.go` mounts with `--volume PATH:PATH`, which breaks on a path that contains `:`. `files` mounts every existing path that an argument names, read-write, including paths in credential directories that the tool does not get. Fix: `--mount type=bind,...` with CSV quoting; apply the withheld directories to arguments too, and mount read-only where the tool only reads.
  - **Tools image check:** `chooseToolsImage` in `internal/cli/tools.go` checks only `tools.image` of `taito.yaml` as an image reference. `TAITO_TOOLS_IMAGE` and the user settings reach `docker pull` and `docker image inspect` unchecked (`process.Container` now refuses an image that starts with `-` or holds whitespace). Fix: validate every source with `validImageReference`.
  - **Negated checks in test scripts:** `! grep …` lines in `test/go-preview` never fail under `set -e`. Rewrite them as `grep … && exit 1`.
- **Obsolete with the runtime (Phase F):** the test-variable file of a root runtime (`.taito-test-*.env` of the Bash test step) and the DigitalOcean token through `doctl auth init` of the runtime. Nothing to fix; they go with `internal/bridge`.
- **Clean up:** remove dead code, leftovers of the Bash migration that nothing uses, stale comments and unused test fixtures. Keep `make verify` and the docs checks passing.
