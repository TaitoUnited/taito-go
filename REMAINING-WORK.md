# Remaining work

What is left before the Go version of Taito CLI replaces 1.x. The Go version now lives in this repository, `TaitoUnited/taito-go`; the Bash version stays in `TaitoUnited/taito-cli`.

## 1. Verify in real projects

Most commands were verified with Go tests, Bats sandboxes and mocked tools only. `make test-integration` also runs the `database` commands against real PostgreSQL, MySQL and Sqitch, the Terraform steps of the `environment` workflows and the `terraform module` commands against real Terraform with local state, the `kubernetes`, `helm` and Kubernetes `secret` commands and the Helm steps of the workflows against a k3s cluster, the `compose` and `task` commands against real Docker Compose, the `compose` steps of `deploy`, the `compose` commands with `--env` and `compose copy-secrets` against a Docker engine in a local container reached over SSH, and the `database` commands through an SSH tunnel to OpenSSH in a container and to that Docker server.

- **Local commands first:** `doctor`, `config validate/explain/migrate`, `compose`, `task`, `links`, `database` against a local proxy. Follow the [development setup](docs/src/content/docs/contributing/development-setup.mdx) page to run a build against a project.
- **Remote environments:** `environment apply/destroy`, `deploy`, `image`, `helm`, `terraform`, `kubernetes`, `cloud-run`, `secret`, on one non-production environment per provider that projects actually use.
- **A real Linux server over SSH** (both marked Experimental in the docs):
  - Compose: `deploy` with a `compose: up` step, `compose copy-secrets` and the `compose` commands with `--env`, with secrets from Google Secret Manager, a private registry and a non-root container user. Only a local `docker:dind` container with sshd has run them (`test/integration/compose_ssh_test.go`).
  - The database tunnel (`databases.NAME.proxy.ssh`): only OpenSSH in an `alpine` container (`test/integration/ssh_test.go`, in host mode and in container mode on the host and bridge networks, OrbStack on macOS) and the PostgreSQL of a Compose deployment on the `docker:dind` server (`compose_ssh_test.go`) have run it. MySQL through the tunnel, Docker Desktop and Linux are untried. On Linux with a forced `bridge` network the tool containers cannot reach the tunnel, which listens on `127.0.0.1`, as with other local ports (see "Tools in a container or on the host").
  - For both: a real `~/.ssh/config` with keys in `ssh-agent` or the macOS keychain, a jump host (`ProxyJump`), and the failure on the unknown host key of a first connection (Taito's own ssh calls run with `BatchMode=yes`; the ssh that `docker --host ssh://` runs does not, and may ask).
  - Then remove the Experimental badges: the provider page `providers/linux-ssh.mdx` and its row in "Provider status", the SSH tab of `guides/databases/tls-and-proxies.mdx` and the recipe `remote-database-proxy.mdx`.
- **Zones:** the 1.x `zone` commands through the compatibility runtime.
- **Secret handling:** compare against commit `53c1e752`, the last commit before the secret steps moved to Go.
- **One project with only `taito.yaml`:** convert it with `taito config migrate --write` and remove `taito-config.sh`.
- **Checks that need real systems:**
  - the GitHub Action (`action.yml`) on real GitHub and Blacksmith runners, after the first release: the download from the releases page, `github.action_ref` in a composite action (the version rule depends on it), the `/releases/latest` redirect, that `GITHUB_ENV` and `GITHUB_PATH` reach the later steps, and `taito doctor --strict --env` against the tools of the runner image. The `action` job of `ci.yaml` runs the action of the checkout against locally built archives, but has not run on GitHub yet;
  - the tools-image contract check for `--plan` against the published images.

### Docs ahead of the code

The docs describe the Go version as it will be released, so that they need no rewrite then. Each item below is something the docs already say that is not true yet. Publish the docs only when this list is empty, and remove an item when the code catches up.

- **Container mode by default:** installation, "Containers and tools", the quick start, the tutorial and the guide prerequisites say that the tools run in the `taito-tools` image of the release (`ghcr.io/taitounited/taito-tools`) without any setting, and that only Docker and `taito` are needed. Today `defaultToolsImage` is empty and the image is not published; see "Tools in a container or on the host".
- **Release archives:** the installation page sends readers to the GitHub releases page, which has no release yet.
- **The GitHub Action and CI:** the CI/CD guides say that `uses: TaitoUnited/taito-go@v2.0.0` installs that release and that other CI services run the job in `ghcr.io/taitounited/taito-tools:VARIANT-VERSION`. No release and no tools image exist yet, and the version `2.0.0` in the examples is a placeholder for the first release. The Blacksmith section repeats what Blacksmith's documentation says (same runner image, Docker image cache per organization, evicted after 8 days); it is not verified by us. The guides also rely on the `taito-tools` image having no entry point of its own (Cloud Build steps set `entrypoint: taito`, GitLab and Azure set none).
- **Verified providers:** the "Provider status" table in `concepts/providers-and-plugins.mdx` lists Docker Compose, Kubernetes, Google Cloud and Google Cloud Run as verified. Verify each in a real project first (Docker Compose and Kubernetes also run in the integration suite).

Not written ahead, because the design is open: the released command name (the installation page still explains `taito-go`), and everything under "Product gaps", which the docs describe as it works today.

### Experimental providers

AWS, Azure, DigitalOcean, OpenShift and Linux hosts over SSH carry an **Experimental** badge: `sidebar.badge` in the front matter of the provider page (shown in the sidebar and under the page title), a note at the top of the page, and a row in the "Provider status" table. When a provider has been verified against the real service, remove all three.

### Extend the integration suite

`test/integration` runs the built binary against real tools in pinned container images and backends in local Docker containers. Mocks prove that Taito calls a tool as intended; only this suite proves that the tool accepts the call. Next, in order:

- **More Kubernetes:** `kubernetes status --all` without `kubernetes.selector` (node details and usage) and `--all-namespaces`, `logs` of a failing pod and of another container, and the commands with a terminal (`shell`, `exec` and `database connect` with `--tty`), which need a pseudo-terminal in the harness.
- **More Terraform:** a remote backend, such as the `http` backend against a local server, and `workspace`.
- **More Compose:** `compose shell`, which needs a terminal, and orphan containers with `start --clean`. On the SSH server: `copy-to`/`copy-from`, `recreate` (which builds on the server) and `run`. `./test/compose-preview` still covers the 1.x launcher against Compose; drop it with the 1.x runtime.
- **More tasks:** plugin tasks.
- **Recorded fixtures:** capture real tool output (`helm status --output json`, `terraform output -json`, `kubectl get pods -o json`) from the suite into `testdata/` and feed it to the unit-test mocks in place of hand-written JSON.
- **Golden files** for plans and JSON output, with an update flag, where tests now match substrings.
- **Tool versions:** the suite runs its tools from their own images by default, and from a `taito-tools` image with `TAITO_TOOLS_IMAGE`. Make the `taito-tools` image the default when CI can build or pull it, and keep the separate images only for what it lacks (Helm 3).
- **CI:** `ci.yaml` runs `make test-integration` on GitHub's Linux runners. The suite was written on macOS with OrbStack, so check its first runs there, and add a run with the `taito-tools` image.
- **Cloud sandbox, last:** only what local backends cannot fake (Cloud SQL proxy, Secret Manager, Cloud Run), in a dedicated project with teardown.

## 2. Remove the 1.x runtime

- **Extension adapter (A6):** find out whether teams use extensions written outside this repository (`taito doctor` lists enabled extensions; search the organisation's repositories for `taito_extensions`, `taito_global_extensions` and the `taito-extension` topic). After one release with deprecation notices, decide when the adapter and the frozen Bash library go.
- **Delete the legacy code:** `legacy/bin`, `legacy/src`, `legacy/plugins`, the Bats suites (after porting their remaining cases to Go tests), `internal/bridge` and the depguard rule that allows importing it. Keep only what the extension adapter still needs, if A6 keeps it.
- **Port what still needs the 1.x runtime first:** zone commands, secret generation and rotation, user and organization defaults, plugin steps and hooks in the Go commands. See the product gaps below.
- **Drop the migration tooling** that the legacy tree feeds: `./test/catalogue` and `test/migration-status.md`, `legacy_readers.txt` in `internal/project` (keep `config migrate` working from the committed list).

## 3. Packaging and release

- Rename the binary from `taito-go` to `taito`, and make `release/package-preview` the normal release.
- Publish preview builds: `release.yaml` packages the archives on a `v*` tag and attaches them to a draft GitHub release, but no tag has been pushed and the workflow has not run yet. Until a release is published, the installation page tells people to get an archive from the maintainers or build from source; update it then.
- Retire the old image variants (`docker/Dockerfile-*`) and the Linux companion binary if the container launcher no longer needs it. The `taito-tools` image is already trimmed to the provider tools; see "Tools in a container or on the host".
- Rebuild and publish the 1.x `taito-cli` images so they carry the current runtime (contract 23). The workflow that published them from this repository is removed, so that publishing from here does not change the images 1.x projects pull; decide where they are built. Once rebuilt, the runtime in them reads `taito.yaml` when a project has one, and refuses environments that it neither defines nor matches with a pattern, so the PR and feature environments of a migrated project work in CI only if the migration converted them to patterns (or they were added by hand); see "Environment patterns are not verified in a real project". Today the migration guide says that CI pipelines in these images keep reading `taito-config.sh`.
- Releases: sign the archives, and create the tag from the changelog.

## 4. New repository

The code was imported from the `taito-go` branch of taito-cli (commit `190047b4`), the module path is `github.com/TaitoUnited/taito-go`, and the docs and the GitHub Action point to this repository. Still open:

- **CI:** the taito-cli workflows are replaced by `ci.yaml` (Go checks, Bats, the integration suite and the docs build), `tools-image.yaml`, `release.yaml` and `deploy-docs.yml`. The first run of `ci.yaml` passed the integration and docs jobs; the Go and Bats jobs failed and were fixed, so check the next run. `tools-image.yaml` now runs the CI checks before it publishes, and `release.yaml` has not run yet.
- **Container images:** the Dockerfiles and the workflows still use `ghcr.io/taitounited/taito-cli` and `taito-cli-deps`, the images the Bash version uses. Decided: the Go version publishes its tools image as `taito-tools` (see "Tools in a container or on the host"), so that publishing from here does not change the images 1.x projects pull; move the references over when that image exists. Inside the images the code is still at `/taito-cli`.
- **Docs deployment is off**, until the Go version has been tried in a real project: the deploy job and the artifact upload of `deploy-docs.yml` are disabled with `false &&`. Remove both to publish; the workflow then deploys only when run by hand from `main`.
- **Docs hosting:** the site now defaults to `https://taitounited.github.io/taito-go/`, and the `# yaml-language-server` headers and JSON Schema IDs use that address. Enable GitHub Pages there, or set `DOCS_SITE` and `DOCS_BASE` and run `make docs` if the docs go elsewhere.
- **Contributor pages:** if the docs move from `/taito-go`, update the base path in `writing-documentation.mdx` and `docs/README.md`.
- **First release tag**, so users can pin the action to a tag instead of a commit SHA. The action installs the release of its tag, so the tag must have a published (not draft) release; optionally move a major tag such as `v2` after each release (see `contributing/release-process.mdx`).
- **The GitHub Action on Windows:** there are no Windows archives, so `action/install` fails on Windows runners with a message. Decide whether to support them.

### Tools in a container or on the host

Decided: Taito offers both, as a setting of each developer, and **container mode is the default** wherever a tools image is set, so that 1.x users need to install only Docker and `taito`. The image is named `taito-tools`.

- **`host` mode** is what the Go commands do today: tools run from `PATH`. `tools.versions` in `taito.yaml` and `taito doctor --strict` keep the versions in line, and doctor tells how to install a missing tool.
- **`container` mode:** `taito` itself still runs on the host and wraps each tool call in `docker run --pull never` of the tools image, with the project mounted at its own path and only the credential directories that the tool needs (`toolCredentials` in `internal/process/container.go`: none for the database clients, `~/.config/gcloud` read-only for the Cloud SQL proxy, the cloud directories and `~/.kube` for `kubectl` and `helm`, all of them for `terraform` with `~/.ssh` read-only). Before the first tool of a command, Taito checks that Docker has the image and pulls it, visibly, when it does not; `doctor` checks the image and the tools in it without pulling. Docker and Compose, browsers, editors and tasks without an `image` stay on the host. `test/integration` already runs tools this way.

Still to build, in order:

1. **Publish the `taito-tools` image.** `docker/tools` builds it in the variants `base`, `gcp`, `aws`, `azure` and `all`, and the integration suite passes with its tools. Each provider's tools are one `COPY --link` layer, so `gcp`, `aws` and `azure` share their provider layer with `all`, and every variant shares the layers of `base`, when they come from one build (`docker/tools/docker-bake.hcl`; `docker/tools/check-layers` checks it). `gsutil`, `bq`, the AWS CLI examples and completer, and pip, setuptools and the build files of the bundled Pythons are left out. `tools-image.yaml` builds them on pull requests, and on a `v*` tag publishes both architectures to `ghcr.io/taitounited/taito-tools` as `VARIANT-VERSION`, with zstd layers, but only when the repository variable `PUBLISH_TOOLS_IMAGE` is `true`: set it to publish. Still open:
   - **Unverified:** the amd64 build of the new layout (only arm64 was built and measured), the workflow itself with `docker/bake-action` (its first run is the next pull request that changes `docker/tools`), zstd in a real registry (only a local `registry:2` was tried), and how an engine older than Docker 23.0 or containerd 1.5 fails on the zstd layers. `gcloud storage cp`, which replaced `gsutil cp` for Google Cloud assets, has not run against real Cloud Storage.
   - **Gone from the image:** `aws help` (no examples, no groff) and `az extension add` (no pip). Add them back if a command or a user needs them.
   - **Smaller still:** the Google Cloud CLI keeps its bundled Python (109 MB after the trims). Debian's Python 3.13 would add 24 MB to base instead, but loses the bundled cryptography and gRPC and is untested with `gcloud`. The Azure CLI's SDKs (484 MB) carry many API versions each.
   - Rebuilds between releases for tool updates (dated tags), a check that reports newer tool versions, and the tools that the 1.x image had and this one leaves out because no Go command runs them (`doctl`, `oc`, `ansible`, `k9s`, Node.js). CI uses the same image, with `taito` in it running in host mode.
2. **Finish container mode.** `TAITO_TOOLS=container` runs the tools in `tools.image` or `TAITO_TOOLS_IMAGE` (`process.Container`), and `test/integration` covers the database commands, Sqitch and Terraform that way. Still open:
   - **Without the host network** (Docker Desktop by default, Colima), Taito rewrites loopback hosts in arguments and settings to `host.docker.internal` and publishes the ports of proxies and port-forwards. Not covered: hosts inside files, such as a kubeconfig of a local cluster at `127.0.0.1`, and Linux with a bridge network, where `host.docker.internal` does not reach ports published at `127.0.0.1`. Not tried with Docker Desktop or Colima themselves, only with OrbStack and `TAITO_TOOLS_NETWORK`.
   - **Sign-in:** `gcloud auth login` and `aws sso login` in a container cannot open a browser.
   - **Piped input in workflows:** only the last command of one `RunAll` sequence gets input that is not a terminal; `environment` workflows run their steps one by one, so the first tool step takes it.
   - **Start-up cost:** one container for each tool call; a session container with `docker exec` avoids it.
   - **A proxy container** is removed when Taito has to kill its `docker` client, but not when Taito itself is killed. Proxies are named `taito-cloud-sql-proxy-PID-SUFFIX` (or `taito-kubectl-…`) in the foreground and in the background.
   - **Credential mounts:** when the project or the working directory is the home directory itself, the whole home directory is mounted and the per-tool narrowing does not apply. The read-only choices (`~/.ssh` for Terraform, `~/.config/gcloud` for the Cloud SQL proxy) are not yet tried against real Git modules over SSH or a real Cloud SQL proxy (one with `--gcloud-auth` gets the directory writable).
   - **`--plan`** does not say whether Docker has the tools image; `doctor` does.
   - **Tests:** Helm, the Cloud SQL proxy and a terminal in container mode, and Docker Desktop.
3. **The default image.** The mode is settled: `TAITO_TOOLS`, then `tools.mode` of `~/.taito/settings.yaml`, and otherwise the tools image when one is set (`TAITO_TOOLS_IMAGE`, `tools.image` of the project or of the settings file) and `PATH` when none is or Docker is missing. The variant is settled too: `{variant}` in an image becomes `tools.variant`, or the variant of the clouds that any environment of the project uses (`project.File.Clouds`). `defaultToolsRepository` in `internal/cli/tools.go` is empty, so a project without an image still runs its tools from `PATH`: set it to `ghcr.io/taitounited/taito-tools` once the image is published, and the default becomes `REPOSITORY:{variant}-VERSION` of the release. Still open: which tag a development build (version `development`) uses then; the variant detection does not see the providers of Terraform modules or an AKS context (Azure shows only in `zone` and 1.x settings), for which `tools.variant` is the answer; and a command that writes the settings file (`taito config tools`).
4. **Docs:** installation and "Containers and tools" already describe container mode as the default (see "Docs ahead of the code"). The CI/CD guides use the binary and the tools of the runner on GitHub Actions and Blacksmith, and the `taito-tools` image elsewhere. "The tools image of Taito CLI 1.x commands" in `concepts/containers-and-tools.mdx` still sends CI users to the `ci` images.

## 5. Open questions

- **Usage:** which providers do current Taito projects use? That decides what to test first and what to deprecate.
- **Old projects:** must `taito-config.sh` projects keep working after the 1.x runtime is removed, or is converting to `taito.yaml` required?
- **Step protocol variables:** should version 2 steps receive only the JSON context, or also the `taito_*` variables by default? Today they get them only with `legacyEnvironment: true`.

## 6. Product gaps

Gaps and bugs of the Go version that the docs work around or explain. Each was checked against the code. When one is fixed, update the docs pages that mention it (search `docs/src/content/docs` for the symptom) and remove it here.

Severity: **bug** (wrong or misleading behaviour), **gap** (a missing feature that 1.x users or the docs expect), **polish** (wording, naming, convenience).

### Command line

#### No user or organization defaults for taito.yaml (gap)

- **Symptom:** there is no user-level or organization-level `taito.yaml`;
  only `~/.taito/taito-config.sh` exists, and only the compatibility runtime
  and `config migrate` read it.
- **Where:** `project.LoadFromWith` in `internal/project/config.go` reads
  only the project file.
- **Fix:** define a user defaults file (for example
  `~/.taito/taito.yaml`) merged under the project's base settings.

#### Environment patterns are not verified in a real project (gap)

- **Symptom:** `environments` accepts patterns such as `pr-*`, with
  `extends`, `${env.name}` and `${env.suffix}`, and `config migrate` writes
  them for the PR and feature environments of 1.x projects when it can check
  the result. Unit tests, the preview and a migrated copy of one real project
  cover them; no real PR environment has been created or destroyed with
  them, and the `pr-*` workflow of the CI guide has not run on GitHub.
- **Where:** `internal/project/environment_pattern.go`,
  `internal/project/legacy_patterns.go`,
  `internal/bridge/project_environment.go`.
- **Fix:** create and destroy one PR environment of a migrated project with
  the Go version, through the compatibility runtime and through
  `taito deploy`.

#### Variables in taito.yaml are limited to the environment name (polish)

- **Symptom:** `${env.name}` and `${env.suffix}` are the only variables.
  The JSON Schema accepts them in place of any string with a `pattern`, so
  an editor does not check a value that contains one; a `format: uri` value
  such as a link URL with `${env.name}` in it may still be flagged by
  editors that check formats. `taito config validate` checks the values
  after the substitution, with `pr-1` for `pr-*`; a longer real name can
  still exceed a limit such as the 53 characters of a Helm release name.
  Keys are never substituted.
- **Where:** `withVariables` in `internal/docgen/schema.go`;
  `environmentName.expand` in `internal/project/environment_pattern.go`.
- **Fix:** decide whether the schema should allow the variables in `uri`
  values too, and whether `validate` should also try a long sample name.

#### config migrate finds only common forms of environments set up by name (gap)

- **Symptom:** the migration finds `env-NAME.sh` files that no migrated
  environment sources, and tests of `taito_env` or `taito_target_env`
  against a glob with a literal prefix, including `case` labels, and
  converts them to patterns when two sample names (`PREFIX8642` and
  `PREFIX73`) give the same settings apart from the name and the exports
  match 1.x. It misses regular expression matches (`=~`), tests through
  other variables and other forms, and then writes `taito.yaml` without a
  warning, although those environments stop working. It does not convert a
  pattern whose prefix has no `-`, `.` or `_` at the end (such as `pr*`),
  values derived from the name in other ways than by including it (such as
  its length), more than five patterns, or patterns that make a zone or
  enable other version 2 plugins; those get a review note and need
  `--accept-lost-environments`.
- **Where:** `internal/project/legacy_environments.go`,
  `internal/project/legacy_patterns.go`.
- **Fix:** evaluate the configuration with a few sample names, such as
  `pr-1` and `f-x`, even without a detected pattern, and report the
  settings that differ from the base environment.

#### config migrate maps the secrets of some stores only (gap)

- **Symptom:** `config migrate` maps `taito_secrets` to `secrets` entries
  only where the store of 1.x is unambiguous: the files of the
  docker-compose plugin in `local`, and Google Secret Manager with the
  gcp-secrets plugin when it is not a backup and no kubectl plugin is
  enabled. Kubernetes secrets (the 1.x name maps to a secret and key, but
  a `/NAMESPACE` suffix and the context do not fit the `kubernetes`
  section, which the migration does not write), AWS, Azure and the files
  of remote docker-compose hosts get a review note. Names that differ only
  in `_` and `-`, or that differ between environments beyond the
  `PROJECT-ENV-` prefix, become separate entries. A sample of a converted
  pattern, such as `pr-*` with `taito_env=dev`, gets the entries of `dev`.
  Nothing more can be mapped without a new store or the `kubernetes`
  section: a Kubernetes entry names a secret of the namespace of
  `kubernetes`, and the migration cannot write that section reliably
  (`taito_namespace` and the kube context of 1.x are created by the
  runtime, not configured).
- **Where:** `secrets` in `internal/project/legacy_secrets.go`.
- **Fix:** map Kubernetes secrets once the migration writes the
  `kubernetes` section.

#### config migrate does not write images or deployments (gap)

- **Symptom:** the review note `sections` asks for `images` (docker plugin
  or `docker-bake.hcl`) and `deployments` (terraform or helm plugin) by
  hand. Neither can be derived so that the Go commands do what 1.x did:
  - `images`: the docker plugin of 1.x runs `docker build` with
    `CONTAINER/Dockerfile.build` for each container of `taito_containers`
    and pushes to `taito_container_registry`; the Go `images` section only
    builds a target of a Docker Bake file, which 1.x projects do not have,
    or copies an image. A `docker-bake.hcl` of the project would need an
    HCL reader, and its targets do not name the containers of 1.x.
  - `deployments.helm`: the helm plugin of 1.x renders `scripts/helm.yaml`
    and the `scripts/helm-NAME.yaml` files of the environment, of the PR
    prefix and of labels with every setting substituted (`${taito_...}`),
    and names the release `PROJECT-ENV`. Go passes values files to Helm
    unchanged, so the values would lose their substitutions.
  - `deployments.terraform`: the terraform plugin of 1.x exports the
    settings as `TF_VAR_` variables and picks the directory and backend
    from the provider and `taito_state_bucket`; the Go module passes none
    of that.
- **Where:** `sections` note in `internal/project/legacy_migrate.go`.
- **Fix:** add value rendering to `deployments.helm`, or a Bake file
  generator for images, if projects need the conversion; until then the
  note stays.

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

#### Short commands run no hooks, and cover some names in part (gap)

- **Symptom:** in a project without a `legacy` section and a
  `taito-config.sh`, the short commands of `internal/cli/short.go` run
  their Go commands: containers, `db …`, `env …`, `secret show`, `update`
  and `rotate`, `open LINK:ENV` and project tasks. The secret commands need
  the name of a secret, where 1.x went through all of them, and
  `taito auth` only tells how to sign in. Other 1.x names (`secret export`,
  `secret copy`, `env merge`, `trouble`) still go to the compatibility
  runtime, which does nothing in such a project.
- **Fix:** decide whether `taito start` runs a task or hook that the
  project names, such as fetching local secrets, and whether `secret show`
  without a name reads every secret.

#### Styled output does not cover every command (polish)

- **Symptom:** in a terminal, `internal/ui` styles `taito doctor` (a tree
  and a table), plans, `config validate`, `links`, `task list`, the
  `taito:` errors and notes, and names each step of a command that runs
  several. Still plain: the secret lists, the help of the 1.x commands
  (`--legacy-help`), confirmation
  prompts, `--verbose` traces, and the notes of the compatibility runtime
  (`internal/bridge`). Plans do not mark destructive steps, and the
  steps of a 1.x workflow get no `✓` when they finish. Symbols fall back
  to ASCII in a locale that is not UTF-8, but the lines of tables and
  trees do not.
- **Fix:** print them with the blocks of `internal/ui`.

#### A direct connection to a remote database looks local (gap)

- **Symptom:** a command without `--env` runs in `local` and never reaches
  a remote provider: the always-remote commands (`deploy`, `environment`,
  `terraform`, `helm`, `cloud-run`, `kubernetes`, `image promote`) refuse
  to start, and the secret, database and task commands refuse a secret in
  Google Secret Manager or Kubernetes and a database with a `cloudSQL`,
  `kubernetes` or `ssh` proxy. A database that the base reaches directly, at a
  remote `host` without a proxy, cannot be told from a local one, so
  `local` still inherits it from a migrated base, whose settings are those
  of `dev`, and connects to it. The rule also does not cover `extension
  run`, which runs any plugin step, nor `image bake`, whose Bake file may
  push.
- **Where:** `localDatabase` in `internal/ops/environment.go`.
- **Fix:** decide whether a database without a proxy needs a setting that
  marks it as local, or whether `local` warns when it inherits a database
  of the base that other environments share.

#### config migrate cannot tell prose with a code extension from a reader (polish)

- **Symptom:** the reader scan of `config migrate` ignores comments: `#`
  lines of shell, YAML, Python, Ruby, Terraform, Dockerfiles and similar
  files, and `//` lines of JavaScript, TypeScript, Go and HCL, so a
  commented `docs/example.sh` or a `# …` line of `notes.yaml` no longer
  keeps a setting. A setting named in plain text of a code file, such as a
  string in a YAML value or a block comment (`/* */`), still keeps it in
  `legacy.variables`.
- **Where:** `readerName`, `readerContent` and `withoutComments` in
  `internal/project/legacy_readers.go`.
- **Fix:** low priority; the cost is a kept setting, not a lost one.

### Local development

#### Compose commands do not read the user configuration of 1.x (gap)

- **Symptom:** before running Docker Compose, the 1.x runtime sourced
  `~/.taito/taito-config.sh` and the `taito-user-config.sh` of the project
  after the project settings, so a user could override a variable that the
  Compose file reads. The Go `compose` commands give Compose only the
  settings of `taito.yaml` (`ops.LegacyComposeVariables`).
- **Where:** `internal/ops/compose.go`; the 1.x behaviour is
  `taito::core::export_project_config` in `legacy/src/core.bash`.
- **Fix:** decide whether the user files still apply, and read their
  literal assignments if so.

#### No `--prod` for `compose start` (gap)

- **Symptom:** the docker-compose plugin of 1.x set `dockerfile` to
  `Dockerfile.build` with `start --prod`, to run the production images
  locally. The Go `compose start` always sets `dockerfile=Dockerfile`.
- **Where:** `ops.LegacyComposeVariables` in `internal/ops/compose.go`;
  the flags of `compose start` in `internal/cli/commands_workload.go`.
- **Fix:** add `--prod`, or a setting of the `compose` section, if projects
  still use it.

#### No pre-flight check for unset Compose variables (polish)

- **Symptom:** a Compose file that reads a variable that neither
  `taito.yaml` nor the shell sets gets a blank value, and Compose only
  warns `The "NAME" variable is not set`, also when it recreates
  containers with the blank value.
- **Where:** `internal/ops/compose.go`, `internal/compose`.
- **Fix:** run `docker compose config --variables` first, or parse the
  files, and refuse or warn before `up` when a variable without a default
  is unset.

#### A `compose` section under an environment without `compose.host` has no effect (polish)

- **Symptom:** the `compose` commands refuse `--env` of an environment
  without `compose.host`, so its `compose` overrides are never used.
  `config validate` accepts them silently; `config explain --env dev`
  says that Compose is not used in `dev`.
- **Where:** `composeEnvironment` in `internal/cli/commands_workload.go`;
  `Compose` in `internal/project/compose.go`.
- **Fix:** warn in `config validate` about `compose` overrides under an
  environment other than `local` without `host`.

#### No registry login on a Compose server (gap)

- **Symptom:** a `compose: up` step runs `docker compose pull` on the
  Docker engine of the server, which needs its own `docker login` for a
  private registry. Taito does not log it in, so the first deployment of a
  private image fails with `pull access denied` until someone logs in on
  the server, and a short-lived token (Artifact Registry, ECR) expires
  there.
- **Where:** `ops.ComposeStep` in `internal/ops/compose.go`.
- **Fix:** an optional registry login on the server before `pull`, such
  as a `compose.registry` setting that pipes a token from a secret to
  `docker login --password-stdin` over SSH.

#### The SSH tunnel of a database does not default to `compose.host` (polish)

- **Symptom:** for the database of an environment on a Compose server,
  `proxy.ssh.server` repeats the server of `compose.host`, without its port.
- **Where:** `SSHProxy` in `internal/project/connection.go`, `DatabaseProxy`
  in `internal/ops/providers.go`.
- **Fix:** considered and left out for now. A default would need
  `proxy.ssh.server` to become optional only where `compose.host` is set,
  the port of `compose.host` passed to the tunnel as `-p` (the tunnel takes
  no port today), and a rule for which wins in `config explain`. The
  explicit setting also keeps a database on another host, such as a managed
  database behind the same bastion, from silently going through the Compose
  server. Revisit when real projects repeat it; until then the docs use an
  SSH config `Host` in both settings.

#### Secrets on a Compose server are readable by the SSH user only (known limit)

- **Symptom:** `compose.secrets` writes files with mode 0600 owned by the
  SSH user. A container that runs as another non-root user cannot read
  them, and there is no setting for the owner, group or mode.
- **Where:** `compose.Host.WriteSecret` in `internal/compose/host.go`.
- **Fix:** if projects need it, add `compose.secrets.group` or a mode,
  applied with `chgrp`/`chmod` in the same script.

#### Completion does not offer the short commands of a Compose server (polish)

- **Symptom:** `taito start:prod`, `stop:prod`, `down:prod` and
  `logs:web:prod` run Compose on the server of an environment with
  `compose.host`, but shell completion offers only `status:prod`: the
  suggestions skip the local-only commands for environments and list the
  targets of Kubernetes and Cloud Run only.
- **Where:** `shortSuggestions` in `internal/cli/short.go`.
- **Fix:** for an environment with `compose.host`, offer every workload
  short command with `:ENV`, and the Compose targets with `:TARGET:ENV`.

#### The ssh of Docker may still ask (known limit)

- **Symptom:** Taito runs its own ssh calls (secret copy, database tunnel)
  with `BatchMode=yes` and `ConnectTimeout=15`, but `docker --host ssh://`
  starts ssh itself, with only `ConnectTimeout=30`. With a key that has a
  passphrase and no agent, the secret copy of a deployment fails, while
  the Docker calls of `taito compose` may prompt on a terminal.
  Without a terminal ssh fails rather than waits.
- **Where:** the Docker CLI connection helper; `compose.Request.Plan`.
- **Fix:** none in Taito short of a wrapper ssh; document `BatchMode yes`
  for the server in `~/.ssh/config` if it matters.

#### `compose.host` refuses SSH config aliases with an underscore (polish)

- **Symptom:** `ParseHost` accepts host names of letters, digits, dots and
  hyphens, so `ssh://deploy@my_server`, a valid `Host` alias of
  `~/.ssh/config`, is refused. `proxy.ssh.server` accepts it.
- **Where:** `sshHostname` in `internal/compose/host.go`.
- **Fix:** allow underscores (Docker passes the name to ssh unchanged)
  after checking that `docker --host` accepts them.

#### Each Docker call opens its own SSH connection (polish)

- **Symptom:** with `compose.host`, every `docker compose` call and every
  secret copy opens a new SSH connection, which is slow over a long
  distance. Users can turn on `ControlMaster` in `~/.ssh/config`.
- **Where:** `internal/compose/host.go`, `ops.ComposeSecrets`.
- **Fix:** copy all secrets over one connection, such as with a tar
  stream, and document or set up connection sharing.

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

#### Project extensions from git or archives are never downloaded (gap)

- **Symptom:** `taito upgrade` downloads the git and archive specs of
  `taito_global_extensions` into `~/.taito/extensions`, but nothing
  downloads those of a project's `taito_extensions`. The runtime adds their
  directory under `~/.taito/extensions` and finds no plugins there unless the
  user cloned or extracted them by hand; `taito doctor` tells how.
- **Where:** `readExtensions` in `internal/bridge/host.go`;
  `missingExtension` in `internal/cli/doctor_extensions.go`.
- **Fix:** download them in `taito upgrade` too, or on first use, or
  require local paths for project extensions.

#### Plans of 1.x commands assume that any legacy extension hook implements the command (polish)

- **Symptom:** `--plan` of a 1.x command that no plugin implements fails
  with `Unknown command`, as the run would, unless a legacy extension Bash
  handler is in the chain: the plan cannot tell whether the hook implements
  the command, so an unknown command with such a hook still prints a plan.
- **Where:** `writePlan` in `internal/bridge/runtime_chain.go`.
- **Fix:** tell the legacy handlers that implement a command from those
  that only run before or after it, and count only the first.

#### `ext database env` gives steps the address inside the Compose network (polish)

- **Symptom:** for a database with a `local` proxy, the Go database
  commands connect to `127.0.0.1` and the published port, but the step
  context and `taito ext database env` give `host` and `port`, the address
  inside the Compose network that the 1.x plugins use. That is right for
  steps in the runtime container of a local database command, which joins
  the Compose network, and wrong for a step that runs on the host.
- **Where:** `extensionContext` in `internal/bridge/extension_steps.go`.
- **Fix:** when plugin steps run around the Go commands on the host, give
  them `ClientEndpoint()` of `internal/project/connection.go`.

#### `extension migrate` needs the compatibility runtime (gap)

See "Some commands need `TAITO_LEGACY_ROOT`".

### Secrets

#### No generation or rotation of all the secrets of an environment (gap)

- **Symptom:** `taito secret generate TARGET` stores a random value for one
  secret, and `--replace` rotates it. Nothing generates the missing secrets
  of an environment in one go, as the 1.x `env apply` did, or rotates several
  (`secret rotate`), and `taito.yaml` cannot say how a secret is generated
  (its kind and length, or that it is entered by hand). There are no
  commands to export or delete secrets either.
- **Where:** `generateSecret` in `internal/cli/commands_data.go`; `Secret`
  in `internal/project/connection.go` has only the store.
- **Fix:** add a `generate` setting to `secrets.NAME`, and make
  `environment apply` (or `secret generate --all`) create what is missing.

#### `--env local` reads a remote secret that a migrated base adds later (known limit)

- **Symptom:** `config migrate` sets `kubernetes`, `cloudRun` and
  `deployments` to `null` under `environments.local`, so that what the user
  adds to the base, whose settings are those of `dev`, never reaches
  `local`. It does not null `secrets`, because `local` has its own `file`
  entries. A Google Secret Manager or Kubernetes secret added to the base
  later is inherited by `local`: without `--env` the command refuses it, but
  `secret read --env local NAME`, a `passwordSecret` or a task `secretRefs`
  entry reads the remote store. The `sections` review note and the
  migration guide tell the user to give such a secret a `file` entry under
  `environments.local`. The same holds for `kubernetes` when the `kubectl`
  or `helm` plugin of 1.x applies to `local`: the migration leaves it out,
  with a review note.
- **Where:** `offLocal` and `noteSections` in
  `internal/project/legacy_migrate.go`.
- **Fix:** decide whether `--env local` should refuse a remote secret store
  that `local` inherits from a base that another environment shares, or
  whether `config validate` should warn about it.

#### Secret stores in taito.yaml are only Google, Kubernetes and files (gap)

- **Symptom:** `secrets.NAME` supports `kubernetes`, `google` and `file`; AWS,
  Azure Key Vault and other stores are available only through 1.x plugins
  or a version 2 plugin's `providers.secretStore` (1.x commands only).
- **Where:** `Secret` in `internal/project/connection.go`.
- **Fix:** add AWS Secrets Manager and Azure Key Vault providers.

#### `environment destroy` leaves the secrets (gap)

- **Symptom:** `secret write --create` and `secret generate` create a
  secret, but no command deletes one, and `environment destroy` does not
  delete the secrets of the environment.
- **Where:** `internal/cli/commands_data.go`; `Delete` exists in
  `internal/secret` for both stores.
- **Fix:** add `secret delete`, and decide whether `environment destroy`
  deletes the declared secrets.

### Databases

#### Managed database users are created only with the database (gap)

- **Symptom:** `taito database create` creates the manager, app and viewer
  of `roles` and grants their privileges, by the 1.x conventions. There is
  no command that only creates or updates the users of an existing
  database (such as after rotating a password) or drops them,
  `environment apply` does not create databases, `config migrate` turns a
  1.x role secret into the `passwordSecret` of the database only for the
  role that the commands connect as, not into the `passwordSecret` of the
  roles (which would make Taito create the users), and the
  collation and `db.sql` of 1.x are not applied. Tried against local
  PostgreSQL and MySQL only: on managed servers (Cloud SQL, RDS, Azure)
  the administrator may lack what the statements need, such as granting
  `pg_signal_backend`.
- **Where:** `Roles` in `internal/database/roles.go`; `DatabaseLifecycle`
  in `internal/ops/providers.go`.
- **Fix:** add `taito database users TARGET`, call it and `create` from
  `environment apply` for databases with `create: true`, and verify on each
  managed service.

#### An unmanaged PostgreSQL manager needs its password typed outside local (gap)

- **Symptom:** outside `local`, `database create`, `drop`, `recreate` and
  `kill` connect to PostgreSQL as `roles.manager.user` when the database
  has no `user`, also when the manager has neither `passwordEnv` nor
  `passwordSecret`; psql then asks for the password. 1.x read it from the
  `db_ALIAS_mgr_secret` secret. In a migrated project whose default user is
  the app user, `passwordSecret` holds the password of the app, so nothing
  holds that of the manager. A password setting on `roles.manager` would
  also make `create` create the users. In `local` the commands connect as
  the user of the other commands instead (`LifecycleUser`), as the local
  container usually has no manager. The 1.x `db create` and `db drop` that
  the compatibility runtime runs still connect as the manager in `local`,
  with the empty password of the missing secret, as 1.x did.
- **Where:** `LifecycleUser` in `internal/project/connection.go`;
  `DatabaseLifecycle` in `internal/ops/providers.go`; the `passwordSecret`
  mapping in `internal/project/legacy_migrate.go`.
- **Fix:** a manager password setting that does not create users, such as
  `roles.manager.connectPasswordSecret`, written by `config migrate` from
  the mgr secret.

#### `database kill` and `status` are PostgreSQL only (gap)

- **Symptom:** MySQL has `create`, `drop` and `recreate`, but no `kill` or
  `status`.
- **Where:** `internal/database/lifecycle.go`; `Parse` in
  `internal/database/database.go`.
- **Fix:** list and kill the sessions from `information_schema.processlist`.

#### `database connect` takes no user or client options (gap)

- **Symptom:** `database connect` accepts exactly one argument, so the
  username and client options that `database.Parse` supports cannot be
  given.
- **Where:** `cobra.ExactArgs(1)` in `internal/cli/commands_data.go`.
- **Fix:** accept `--user` and passthrough client options.

#### No proxies for private RDS or private Azure databases (gap)

- **Symptom:** the database commands start the `cloudSQL`, `kubernetes` or
  `ssh` proxy of a database themselves, but there are no Go proxies for
  private RDS or private Azure databases; an `ssh` proxy through a bastion
  covers some of them. `--plan` of a database command names the proxy it
  would start in a `# Proxy` line (`proxy` in the JSON plan), but not as a
  step with its command; `taito database proxy --plan` shows that command.
- **Where:** `internal/project/connection.go` (proxy kinds); `throughProxy`
  in `internal/cli/commands_data.go`.
- **Fix:** add the proxies that projects need; show the proxy command as a
  step of the plan.

### Build and deploy

#### The `state` setting of a Terraform module uses a deprecated flag (polish)

- **Symptom:** with `state` set, every Terraform command prints
  `Warning: Deprecated flag: -state` (seen with Terraform 1.17.1 in the
  integration suite). The commands still work.
- **Where:** `Commands` in `internal/terraform/deployment.go` and
  `Terraform` in `internal/ops/deploy.go` add `-state=FILE`.
- **Fix:** decide what `state` should mean when Terraform removes the flag:
  drop the setting in favour of `path` of the `local` backend in the module
  (through `backendConfigs`), or pass `-backend-config=path=FILE` for it.

#### `image bake` has no tag option (gap)

- **Symptom:** `taito image bake TARGET` takes no tag; the docs set the tag
  with environment variables (`TAG`, `REGISTRY`) that the Bake file reads.
- **Where:** the `bake` command in `internal/cli/commands_deploy.go`.
- **Fix:** add `--image-tag`, passed as a Bake variable or `--set`.

#### Tasks do not get the project name (polish)

- **Symptom:** tasks get the selected environment in `TAITO_ENV`, but
  `taito.yaml` has no project name to export with it.
- **Where:** `taskPlan` in `internal/cli/task.go`; the model in
  `internal/project/config.go` has no name field.
- **Fix:** decide whether `taito.yaml` gets a project name; if so, export it
  as `TAITO_PROJECT`.

### Infrastructure zones

#### The 1.x commands accept zone in any project (polish)

- **Symptom:** the compatibility runtime accepts the environment `zone`
  without an entry under `environments` in every project, and runs the
  command with the base configuration. Only a zone project
  (`taito_type: zone`) uses it; the Go commands refuse it.
- **Where:** `undefinedEnvironments` in
  `internal/bridge/project_environment.go`.
- **Fix:** accept `zone` only when `taito.yaml` has a `zone` section.

#### Zone commands only through the 1.x runtime (gap)

- **Symptom:** `zone apply`, `zone destroy`, `zone status`, `pool drain` and
  the other zone commands are not Go commands; they run in the tools
  container through the compatibility runtime and cannot be previewed with
  the Go `--plan`. `zone doctor` is not implemented.
- **Where:** `internal/cli` has no zone commands; `internal/bridge`
  `native_*_zone.go` implement the 1.x steps.
- **Fix:** add `taito zone` commands on top of the `zone` section.

### Release

#### The binary is still named `taito-go` (gap)

- **Symptom:** the release workflow packages the preview bundles
  (`release/package-preview`) into a draft release, but the binary is still
  named `taito-go`, the bundles are not signed, and the 1.x images with a
  matching runtime are not published from here.
- **Where:** `release/`; `.github/workflows/release.yaml`.
- **Fix:** rename the binary to `taito`, and sign the bundles. The GitHub
  Action (`action/install`) downloads `taito-go_VERSION_OS_ARCH.tar.gz` and
  `taito-go_VERSION_SHA256SUMS`: rename them there in the same commit, and
  keep `bin/taito` in the bundle.

#### `version --notes` prints the 1.x changelog (gap)

- **Symptom:** `taito version --notes` prints the release notes of Taito
  CLI 1.x, which say nothing about the Go version.
- **Where:** `internal/cli/project_files.go`; the changelog that it embeds.
- **Fix:** start a "Go release notes" section, or a changelog of its own,
  and print that.

## 7. Final review and polish

Do this after the fixes above.

### Code review and cleanup

- **Review:** one round is done: the Go code, the scripts and the workflows were read and about 70 findings fixed. Repeat it before the release. Left open from that round:
  - **Test variables in docker arguments:** the 1.x test step (`internal/bridge/native_docker_suites.go`) passes `test_all_*` and `test_TARGET_*` values as `-e NAME=VALUE` words, so they show in the process list. Fix: a 0600 env file per run passed with `--env-file` (`docker compose run` needs `--env-from-file` or an override file), removed with a trap.
  - **DigitalOcean token:** `doctl -t TOKEN auth init` keeps the token in the arguments (masked in traces). Check whether `doctl auth init` reads `DIGITALOCEAN_ACCESS_TOKEN` without asking, and pass it by environment.
  - **Plugin task commands:** `internal/cli/task.go` resolves a plugin task `command` with a path separator against the plugin directory without rejecting `..`, unlike the manifest executables.
  - **`COMPOSE_HTTP_TIMEOUT`:** the bridge still sets it (`native_compose.go`, `native_docker_suites.go`), although Compose v2 ignores it.
  - **`secret generate --plan`** still generates a value in memory before it returns; `internal/secret/generate` needs an exported validator.
  - **Database passwords in SQL:** `database create` sends role passwords as plain SQL, which a server that logs statements may record. PostgreSQL could get a client-computed SCRAM-SHA-256 verifier.
  - **MySQL password policy:** the 1.x provisioning requires passwords of 20 characters and rejects duplicate users; the `roles` of `database create` accept any password. Decide on one policy.
  - **MySQL and `~/.my.cnf`:** without `passwordEnv` or `passwordSecret` the client gets `-p`, which overrides a password in `~/.my.cnf`.
  - **Downloads without checksums:** `docker/tools/Dockerfile` checks kubectl, helm, terraform and kubelogin, but not `cloud-sql-proxy` or the AWS CLI.
  - **`docker/Dockerfile-*`** still build on the taito-cli images; see "New repository".
  - **Flaky test:** `TestStopRemovesTheContainerOfAKilledCommand` in `internal/process` fails now and then under load.
  - **actionlint** has not been run on the workflows. zizmor (offline) found nothing in `action.yml`; in `ci.yaml` it reports unpinned action tags and `persist-credentials` in every job.
- **Clean up:** remove dead code, leftovers of the Bash migration that nothing uses, stale comments and unused test fixtures. Keep `make verify` and the docs checks passing.
