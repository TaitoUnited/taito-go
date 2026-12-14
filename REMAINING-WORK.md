# Remaining work

What is left before the Go version of Taito CLI replaces 1.x. The Go version now lives in this repository, `TaitoUnited/taito-go`; the Bash version stays in `TaitoUnited/taito-cli`.

## 1. Verify in real projects

Most commands were verified with Go tests, Bats sandboxes and mocked tools only. `make test-integration` also runs the `database` commands against real PostgreSQL, MySQL and Sqitch, the Terraform steps of the `environment` workflows and the `terraform module` commands against real Terraform with local state and the `http` backend against a local state server, the `kubernetes`, `helm` and Kubernetes `secret` commands and the Helm steps of the workflows against a k3s cluster, the `compose` and `task` commands against real Docker Compose, the `compose` steps of `deploy`, the `compose` commands with `--env` (also `copy-to`, `copy-from`, `run` and `recreate`), `compose copy-secrets` with `compose.secrets.group` and a private registry with `compose.registry` against a Docker engine in a local container reached over SSH, and the `database` commands through an SSH tunnel to OpenSSH in a container and to that Docker server.

- **Local commands first:** `doctor`, `config validate/explain/migrate`, `compose`, `task`, `links`, `database` against a local proxy. Follow the [development setup](docs/src/content/docs/contributing/development-setup.mdx) page to run a build against a project.
- **Remote environments:** `environment apply/destroy`, `deploy`, `image`, `helm`, `terraform`, `kubernetes`, `cloud-run`, `secret`, on one non-production environment per provider that projects actually use.
- **A real Linux server over SSH** (both marked Experimental in the docs):
  - Compose: `deploy` with a `compose: up` step, `compose copy-secrets` and the `compose` commands with `--env`, with secrets from Google Secret Manager, a private registry (`compose.registry`, and a short-lived token such as Artifact Registry or ECR) and a non-root container user (`compose.secrets.group`). Only a local `docker:dind` container with sshd and a `registry:2` with basic auth inside it have run them (`test/integration/compose_ssh_test.go`).
  - The database tunnel (`databases.NAME.proxy.ssh`): only OpenSSH in an `alpine` container (`test/integration/ssh_test.go`, in host mode and in container mode on the host and bridge networks, OrbStack on macOS) and the PostgreSQL of a Compose deployment on the `docker:dind` server (`compose_ssh_test.go`) have run it. MySQL through the tunnel, Docker Desktop and Linux are untried. On Linux with a forced `bridge` network the tool containers cannot reach the tunnel, which listens on `127.0.0.1`, as with other local ports (see "Tools in a container or on the host").
  - For both: a real `~/.ssh/config` with keys in `ssh-agent` or the macOS keychain, a jump host (`ProxyJump`), and the failure on the unknown host key of a first connection (Taito's own ssh calls run with `BatchMode=yes`, and a check with `BatchMode=yes` runs before the first Docker call; the ssh that `docker --host ssh://` runs has no `BatchMode` itself).
  - Then remove the Experimental badges: the provider page `providers/linux-ssh.mdx` and its row in "Provider status", the SSH tab of `guides/databases/tls-and-proxies.mdx` and the recipe `remote-database-proxy.mdx`.
- **Zones:** `taito-go zone apply`, `status` and `destroy` of a real zone, with Terraform and Helm against a real cloud account (only a Terraform module without providers on local state has run them, in `test/integration/zone_test.go`), and the 1.x zone commands of a zone from a 1.x template through the compatibility runtime.
- **Secret handling:** compare against commit `53c1e752`, the last commit before the secret steps moved to Go.
- **One project with only `taito.yaml`:** convert it with `taito-go config migrate --write` and remove `taito-config.sh`.
- **Checks that need real systems:**
  - the GitHub Action (`action.yml`) on real GitHub and Blacksmith runners, after the first release: the download from the releases page, `github.action_ref` in a composite action (the version rule depends on it), the `/releases/latest` redirect, that `GITHUB_ENV` and `GITHUB_PATH` reach the later steps, and `taito-go doctor --strict --env` against the tools of the runner image. The `action` job of `ci.yaml` runs the action of the checkout against locally built archives, but has not run on GitHub yet;
  - the tools-image contract check for `--plan` against the published images.

### Docs ahead of the code

The docs describe the Go version as it will be released, so that they need no rewrite then. Each item below is something the docs already say that is not true yet. Open the docs site to search engines (`DOCS_INDEXING`) and announce it only when this list is empty, and remove an item when the code catches up.

- **Container mode by default:** installation, "Containers and tools", the quick start, the tutorial and the guide prerequisites say that the tools run in the `taito-tools` image of the release (`ghcr.io/taitounited/taito-tools`) without any setting, and that only Docker and `taito-go` are needed. `defaultToolsRepository` is set, so a release build uses `ghcr.io/taitounited/taito-tools:VARIANT-VERSION`, but no image is published until the first tag with `PUBLISH_TOOLS_IMAGE` set, and while the repository is private the image needs `docker login ghcr.io`; see "Tools in a container or on the host" and "Private preview".
- **Release archives:** the installation page sends readers to the GitHub releases page, which has no release yet.
- **The GitHub Action and CI:** the CI/CD guides say that `uses: TaitoUnited/taito-go@v1.0.0` installs that release and that other CI services run the job in `ghcr.io/taitounited/taito-tools:VARIANT-VERSION`. No release and no tools image exist yet, and the version `1.0.0` in the examples is a placeholder for the first release that is not a preview. The Blacksmith section repeats what Blacksmith's documentation says (same runner image, Docker image cache per organization, evicted after 8 days); it is not verified by us. The guides also rely on the `taito-tools` image having no entry point of its own (Cloud Build steps set `entrypoint: taito-go`, GitLab and Azure set none).
- **Verified providers:** the "Provider status" table in `concepts/providers-and-plugins.mdx` lists Docker Compose, Kubernetes, Google Cloud and Google Cloud Run as verified. Verify each in a real project first (Docker Compose and Kubernetes also run in the integration suite).

Not written ahead, because the design is open: everything under "Product gaps", which the docs describe as it works today.

### Experimental providers

AWS, Azure, DigitalOcean, OpenShift and Linux hosts over SSH carry an **Experimental** badge: `sidebar.badge` in the front matter of the provider page (shown in the sidebar and under the page title), a note at the top of the page, and a row in the "Provider status" table. When a provider has been verified against the real service, remove all three.

### Extend the integration suite

`test/integration` runs the built binary against real tools in pinned container images and backends in local Docker containers. Mocks prove that Taito calls a tool as intended; only this suite proves that the tool accepts the call. Next, in order:

- **More Kubernetes:** `kubernetes status --all` without `kubernetes.selector` (node details and usage) and `--all-namespaces`, `logs` of a failing pod and of another container, and the commands with a terminal (`shell`, `exec` and `database connect` with `--tty`), which need a pseudo-terminal in the harness.
- **More Terraform:** workspaces, if Taito gets a workspace setting (it has none; `TF_WORKSPACE` from the environment reaches Terraform untested), and a backend with real cloud credentials only in the cloud sandbox.
- **More Compose:** `compose shell`, which needs a terminal, and orphan containers with `start --clean`. On the SSH server: `start --clean` and `restart`, `--prod`, and the ssh check failing on an unknown host key and on a server without `docker`. `./test/compose-preview` still covers the 1.x launcher against Compose; drop it with the 1.x runtime.
- **More tasks:** plugin tasks.
- **Recorded fixtures:** capture real tool output (`helm status --output json`, `terraform output -json`, `kubectl get pods -o json`) from the suite into `testdata/` and feed it to the unit-test mocks in place of hand-written JSON.
- **Golden files** for plans and JSON output, with an update flag, where tests now match substrings.
- **Tool versions:** the suite runs its tools from their own images by default, and from a `taito-tools` image with `TAITO_TOOLS_IMAGE`. Make the `taito-tools` image the default when CI can build or pull it, and keep the separate images only for what it lacks (Helm 3).
- **CI:** `ci.yaml` runs `make test-integration` on GitHub's Linux runners. The suite was written on macOS with OrbStack, so check its first runs there, and add a run with the `taito-tools` image.
- **Cloud sandbox, last:** only what local backends cannot fake (Cloud SQL proxy, Secret Manager, Cloud Run), in a dedicated project with teardown.

## 2. Remove the 1.x runtime

- **Extension adapter (A6):** find out whether teams use extensions written outside this repository (`taito-go doctor` lists enabled extensions; search the organisation's repositories for `taito_extensions`, `taito_global_extensions` and the `taito-extension` topic). After one release with deprecation notices, decide when the adapter and the frozen Bash library go.
- **Delete the legacy code:** `legacy/bin`, `legacy/src`, `legacy/plugins`, the Bats suites (after porting their remaining cases to Go tests), `internal/bridge` and the depguard rule that allows importing it. Keep only what the extension adapter still needs, if A6 keeps it.
- **Port what still needs the 1.x runtime first:** the zone plugins of zones from 1.x templates and `zone create`, `zone maintenance` and `pool drain` (see "Zones from 1.x templates need the runtime"), the 1.x secret methods that `generate` lacks, the Bash library of `legacyEnvironment` executables, the reader of `taito-user-config.sh`, and the 1.x commands of projects that still have `taito-config.sh` or a `legacy` section, including the "None" rows of the command tables in `legacy/migrate.mdx`. See the product gaps below.
- **Drop the migration tooling** that the legacy tree feeds: `./test/catalogue` and `test/migration-status.md`, `legacy_readers.txt` in `internal/project` (keep `config migrate` working from the committed list).

## 3. Packaging and release

- Make `release/package-preview` the normal release. The command stays `taito-go` until Taito CLI 1.x is retired; see "The command is `taito-go` during the parallel period" below.
- **Private preview:** while the repository is private, release downloads need a GitHub session (`gh release download`), the action needs Settings, Actions, General, Access set to the organization and a `token` (a fine-grained PAT or a GitHub App token with contents read; the `github.token` of another repository cannot read this one), and the ghcr package inherits the repository's access, so pulls need `docker login ghcr.io` with `read:packages`, or the package made internal or public, or other repositories added under its Manage Actions access. The docs say so on the installation page, in the GitHub Actions guide and in `release-process.mdx`; remove those parts when the repository becomes public. The release title is "Taito CLI VERSION", which reads like the Bash "Taito CLI 1.x" for a 1.x Go version: part of the naming decision.
- **First preview, `v1.0.0-preview.1`:** the tree is ready (CHANGELOG section, release notes from it, the default image, the action's `token` input) and the steps are under "Publish a release" in `contributing/release-process.mdx`: set `PUBLISH_TOOLS_IMAGE=true`, push the tag, check and publish the draft. Proven locally: the archives and their contents, installing one, `./test/package-preview`, `./test/github-action` with the preview version, the build job for amd64 and arm64 with `check-layers` and `taito-tools-versions`, and the publish step itself (both platforms, zstd, index annotations, no moving tags) into a local `registry:2`, from which both architectures pulled and ran in container mode. Not proven until the tag: the workflows on GitHub (the reusable `ci.yaml` from a tag, `gh release create --verify-tag` and its notes, the ghcr login and the first push that creates the package, the gha cache), how long QEMU takes for the arm64 variants on GitHub's amd64 runners (the job allows 3 hours), and that GitHub links the package to the repository from the index annotations.
- Retire the old image variants (`docker/Dockerfile-*`) and the Linux companion binary if the container launcher no longer needs it. The `taito-tools` image is already trimmed to the provider tools; see "Tools in a container or on the host".
- Rebuild and publish the 1.x `taito-cli` images so they carry the current runtime (contract 24). Only rebuilt images have the `taito-go` link (`docker/install-runtime`) that a script in the container of the compatibility runtime reaches when it calls `taito-go`; in older images that call fails. The workflow that published them from this repository is removed, so that publishing from here does not change the images 1.x projects pull; decide where they are built. Once rebuilt, the runtime in them reads `taito.yaml` when a project has one, and refuses environments that it neither defines nor matches with a pattern, so the PR and feature environments of a migrated project work in CI only if the migration converted them to patterns (or they were added by hand); see "Environment patterns are not verified in a real project". Today the migration guide says that CI pipelines in these images keep reading `taito-config.sh`.
- Releases: sign the archives (and the image: provenance attestations are BuildKit's default `mode=min` only; no signatures or SBOMs). `CHANGELOG.md` holds the Go release notes; each release renames `## Unreleased` to its version before the tag, and `release.yaml` fails when the section is missing. The 1.x notes are in `legacy/CHANGELOG.md`, which the compatibility runtime reads for its version; drop it with the 1.x runtime.

## 4. New repository

The code was imported from the `taito-go` branch of taito-cli (commit `190047b4`), the module path is `github.com/TaitoUnited/taito-go`, and the docs and the GitHub Action point to this repository. Still open:

- **CI:** the taito-cli workflows are replaced by `ci.yaml` (Go checks, Bats, the integration suite and the docs build), `tools-image.yaml`, `release.yaml` and `deploy-docs.yml`. The first run of `ci.yaml` passed the integration and docs jobs; the Go and Bats jobs failed and were fixed, so check the next run. `tools-image.yaml` now runs the CI checks before it publishes, and `release.yaml` has not run yet. On a tag both workflows call `ci.yaml`, so its jobs run twice, the integration suite and the macOS action job included, which costs Actions minutes in a private repository.
- **Container images:** the Dockerfiles and the workflows still use `ghcr.io/taitounited/taito-cli` and `taito-cli-deps`, the images the Bash version uses. Decided: the Go version publishes its tools image as `taito-tools` (see "Tools in a container or on the host"), so that publishing from here does not change the images 1.x projects pull; move the references over when that image exists. Inside the images the code is still at `/taito-cli`.
- **Docs deployment:** `deploy-docs.yml` deploys the site from `main` on every push that changes `docs/` or the workflow. The site is hidden from search engines (a noindex robots meta tag on every page, no sitemap) until the repository variable `DOCS_INDEXING` is `on`. The steps are under "Documentation site" in `contributing/release-process.mdx`. GitHub Pages is set up and the workflow deploys: the site is live at `https://taitounited.github.io/taito-go/` with the noindex tag, and it is public although the repository is private (Pages of a private repository are public without GitHub Enterprise Cloud). Decide whether it stays up during the private preview; to take it down, see "Publish the site".
- **"Last updated" dates of the docs:** `astro.config.mjs` sets `lastUpdated: true`, which reads each page's date from Git, but `deploy-docs.yml` checks out only the last commit, so every published page would show the date of that commit. Set `fetch-depth: 0` on its checkout step, or turn `lastUpdated` off.
- **Docs hosting:** the site now defaults to `https://taitounited.github.io/taito-go/`, and the `# yaml-language-server` headers and JSON Schema IDs use that address. Enable GitHub Pages there, or set `DOCS_SITE` and `DOCS_BASE` and run `make docs` if the docs go elsewhere. On a host of its own the site's `robots.txt` takes effect too; see "Hidden or open to search engines" in `release-process.mdx`.
- **Contributor pages:** if the docs move from `/taito-go`, update the base path in `writing-documentation.mdx` and `docs/README.md`.
- **First release tag**, so users can pin the action to a tag instead of a commit SHA. The action installs the release of its tag, so the tag must have a published (not draft) release; optionally move a major tag such as `v1` after each release (see `contributing/release-process.mdx`).
- **The GitHub Action on Windows:** there are no Windows archives, so `action/install` fails on Windows runners with a message. Decide whether to support them.

### Tools in a container or on the host

Decided: Taito offers both, as a setting of each developer, and **container mode is the default** wherever a tools image is set, so that 1.x users need to install only Docker and `taito-go`. The image is named `taito-tools`.

- **`host` mode** is what the Go commands do today: tools run from `PATH`. `tools.versions` in `taito.yaml` and `taito-go doctor --strict` keep the versions in line, and doctor tells how to install a missing tool.
- **`container` mode:** `taito-go` itself still runs on the host and wraps each tool call in `docker run --pull never` of the tools image, with the project mounted at its own path and only the credential directories that the tool needs (`toolCredentials` in `internal/process/container.go`: none for the database clients, `~/.config/gcloud` read-only for the Cloud SQL proxy, the cloud directories and `~/.kube` for `kubectl` and `helm`, all of them for `terraform` with `~/.ssh` read-only). Before the first tool of a command, Taito checks that Docker has the image and pulls it, visibly, when it does not; `doctor` checks the image and the tools in it without pulling. Docker and Compose, browsers, editors and tasks without an `image` stay on the host. `test/integration` already runs tools this way.

Still to build, in order:

1. **Publish the `taito-tools` image.** `docker/tools` builds it in the variants `base`, `gcp`, `aws`, `azure` and `all`, and the integration suite passes with its tools. Each provider's tools are one `COPY --link` layer, so `gcp`, `aws` and `azure` share their provider layer with `all`, and every variant shares the layers of `base`, when they come from one build (`docker/tools/docker-bake.hcl`; `docker/tools/check-layers` checks it). `gsutil`, `bq`, the AWS CLI examples and completer, and pip, setuptools and the build files of the bundled Pythons are left out. `tools-image.yaml` builds them on pull requests, and on a `v*` tag publishes both architectures to `ghcr.io/taitounited/taito-tools` as `VARIANT-VERSION`, with zstd layers, but only when the repository variable `PUBLISH_TOOLS_IMAGE` is `true`: set it to publish. Still open:
   - **Unverified:** the workflow itself with `docker/bake-action` (its first run is the next pull request that changes `docker/tools`, or the first tag), the arm64 build under QEMU on GitHub's runners (locally the amd64 build ran under Rosetta in OrbStack in 3 minutes, and both platforms of all five variants in 4 minutes), zstd in a real registry (only a local `registry:2` was tried), and how an engine older than Docker 23.0 or containerd 1.5 fails on the zstd layers. `gcloud storage cp`, which replaced `gsutil cp` for Google Cloud assets, has not run against real Cloud Storage.
   - **Gone from the image:** `aws help` (no examples, no groff) and `az extension add` (no pip). Add them back if a command or a user needs them.
   - **Smaller still:** the Google Cloud CLI keeps its bundled Python (109 MB after the trims). Debian's Python 3.13 would add 24 MB to base instead, but loses the bundled cryptography and gRPC and is untested with `gcloud`. The Azure CLI's SDKs (484 MB) carry many API versions each.
   - **Pinned downloads:** the AWS CLI installer is checked against the key of the AWS CLI Team in `docker/tools/aws-cli.asc`, which expires on 2027-07-01: replace it and `aws_cli_fingerprint` in `docker/tools/install` when AWS publishes the new one, or the build fails. `CLOUD_SQL_PROXY_SHA256_*` in the Dockerfile change with `CLOUD_SQL_PROXY_VERSION` (Google publishes them only in the release notes). The actions of the workflows are pinned to commit SHAs: update the SHA and its version comment together (Dependabot could).
   - Rebuilds between releases for tool updates (dated tags), a check that reports newer tool versions, and the tools that the 1.x image had and this one leaves out because no Go command runs them (`doctl`, `oc`, `ansible`, `k9s`, Node.js). CI uses the same image, with `taito-go` in it running in host mode.
2. **Finish container mode.** `TAITO_TOOLS=container` runs the tools in `tools.image` or `TAITO_TOOLS_IMAGE` (`process.Container`), and `test/integration` covers the database commands, Sqitch and Terraform that way. Still open:
   - **Without the host network** (Docker Desktop by default, Colima), Taito rewrites loopback hosts in arguments and settings to `host.docker.internal` and publishes the ports of proxies and port-forwards. Not covered: hosts inside files, such as a kubeconfig of a local cluster at `127.0.0.1`, and Linux with a bridge network, where `host.docker.internal` does not reach ports published at `127.0.0.1`. Not tried with Docker Desktop or Colima themselves, only with OrbStack and `TAITO_TOOLS_NETWORK`.
   - **Sign-in:** `gcloud auth login` and `aws sso login` in a container cannot open a browser.
   - **Piped input in workflows:** only the last command of one `RunAll` sequence gets input that is not a terminal; `environment` workflows run their steps one by one, so the first tool step takes it.
   - **Start-up cost:** one container for each tool call; a session container with `docker exec` avoids it.
   - **A proxy container** is removed when Taito has to kill its `docker` client, but not when Taito itself is killed. Proxies are named `taito-cloud-sql-proxy-PID-SUFFIX` (or `taito-kubectl-…`) in the foreground and in the background.
   - **Credential mounts:** when the project or the working directory is the home directory itself, the whole home directory is mounted and the per-tool narrowing does not apply. The read-only choices (`~/.ssh` for Terraform, `~/.config/gcloud` for the Cloud SQL proxy) are not yet tried against real Git modules over SSH or a real Cloud SQL proxy (one with `--gcloud-auth` gets the directory writable).
   - **`--plan`** does not say whether Docker has the tools image; `doctor` does.
   - **Tests:** Helm, the Cloud SQL proxy and a terminal in container mode, and Docker Desktop.
3. **The default image.** The mode is settled: `TAITO_TOOLS`, then `tools.mode` of `~/.taito/settings.yaml`, and otherwise the tools image when one is set (`TAITO_TOOLS_IMAGE`, `tools.image` of the project or of the settings file) and `PATH` when none is or Docker is missing. The variant is settled too: `{variant}` in an image becomes `tools.variant`, or the variant of the clouds that any environment of the project uses (`project.File.Clouds`). `defaultToolsRepository` in `internal/cli/tools.go` is `ghcr.io/taitounited/taito-tools`, so the default of a release build (a version such as `1.0.0` or `1.0.0-preview.1`) is `REPOSITORY:{variant}-VERSION`; a development build and the `0.0.0-…` packaging tests have no default and run the tools from `PATH`. Still open: the variant detection does not see the providers of Terraform modules or an AKS context (Azure shows only in `zone` and 1.x settings), for which `tools.variant` is the answer; and a command that writes the settings file (`taito-go config tools`).
4. **Docs:** installation and "Containers and tools" already describe container mode as the default (see "Docs ahead of the code"). The CI/CD guides use the binary and the tools of the runner on GitHub Actions and Blacksmith, and the `taito-tools` image elsewhere. "The tools image of Taito CLI 1.x commands" in `concepts/containers-and-tools.mdx` still sends CI users to the `ci` images.

## 5. Open questions

- **Usage:** which providers do current Taito projects use? That decides what to test first and what to deprecate.
- **Old projects:** must `taito-config.sh` projects keep working after the 1.x runtime is removed, or is converting to `taito.yaml` required?
- **Step protocol variables:** should version 2 steps receive only the JSON context, or also the `taito_*` variables by default? Today they get them only with `legacyEnvironment: true`.

## 6. Product gaps

Gaps and bugs of the Go version that the docs work around or explain. Each was checked against the code. When one is fixed, update the docs pages that mention it (search `docs/src/content/docs` for the symptom) and remove it here.

Severity: **bug** (wrong or misleading behaviour), **gap** (a missing feature that 1.x users or the docs expect), **polish** (wording, naming, convenience).

### Command line

#### User and organization defaults are not verified in a real project (gap)

- **Symptom:** `~/.taito/defaults.yaml`, the organization defaults of
  `defaults.organization` and `taito.user.yaml` are merged with `taito.yaml`
  by the Go commands (unit tests and a manual run only). Still open: the
  compatibility runtime (`loadProject` in
  `internal/bridge/project_environment.go`) reads the organization defaults
  but not the user defaults or `taito.user.yaml`; `taito-go extension fetch` and
  `--update` do not fetch remote organization defaults (the first command that
  loads `taito.yaml` fetches them, also with `config validate` without
  `--fetch`); a remote source must name a `.yaml` file after its colon; 1.x
  `taito-config-ORG.sh` files have no Go counterpart (the organization
  defaults come from the project); `config migrate --user-defaults` maps no
  setting, as none of the 1.x user settings has a place in the user defaults,
  and only lists them. Decided: the user defaults cannot list `plugins`, as
  CI/CD does not read them and their hooks and steps would make a deployment
  from one computer differ; the organization defaults can, and plans name the
  file in a `# Plugins from` line. Defaults also merge into a zone, which
  needs `name` to use `${project.name}` (`zone.name` is not the project name).
- **Where:** `internal/project/defaults.go`, `developerFiles` in
  `internal/cli/settings.go`.
- **Fix:** try an organization defaults repository with two real projects,
  in CI too; decide whether the runtime should read the developer's files
  and whether `extension fetch` should fetch the organization defaults (that
  code belongs to `internal/extension` and the extension commands).

#### Environment patterns are not verified in a real project (gap)

- **Symptom:** `environments` accepts patterns such as `pr-*`, with
  `extends`, `${env.name}` and `${env.suffix}`, and `config migrate` writes
  them for the PR and feature environments of 1.x projects when it can check
  the result. Unit tests, the preview and a migrated copy of one real project
  cover them; no real PR environment has been created or destroyed with
  them, and the `pr-*` workflow of the CI guide has not run on GitHub. What
  enumerates the environments of a project (`MarkShared`, `File.Clouds`,
  `ComposeWarnings`, the secret-file check of `config validate`, `doctor`)
  counts a pattern by one sample name, `pr-1` or `pr-2` (`File.Samples`), so
  a pattern whose settings differ between its names in other ways than the
  name itself is judged by that sample. `environment destroy --secrets` and
  `secret remove/generate --all` keep the secrets that a pattern shares, but
  only the recording runner has checked it.
- **Where:** `internal/project/environment_pattern.go`,
  `internal/project/legacy_patterns.go`,
  `internal/bridge/project_environment.go`.
- **Fix:** create and destroy one PR environment of a migrated project with
  the Go version, through the compatibility runtime and through
  `taito-go deploy`.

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
  `--accept-lost-environments`. It leaves out, with a review note, the
  patterns that only the generic files of the 1.x project template set up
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
  settings that differ from the base environment.

#### config migrate maps the secrets of some stores only (gap)

- **Symptom:** `config migrate` maps `taito_secrets` to `secrets` entries
  only where the store of 1.x is unambiguous: the files of the
  docker-compose plugin in `local`, Google Secret Manager with the
  gcp-secrets plugin, and AWS Secrets Manager or the SSM Parameter Store
  with the aws-secrets or aws-secrets-ssm plugin
  (`/LOCATION/NAMESPACE/NAME.PROPERTY`, as `internal/secret/aws.go` names
  them), when it is not a backup and no kubectl plugin is enabled. An AWS
  secret whose method the plugins store in base64 (`file`, `htpasswd`, …) is
  left out with a note, as the `aws` store reads values as they are; the
  AWS mapping was checked against the plugin code and unit tests only, not a
  real account. Kubernetes secrets (the 1.x name maps to a secret and key, but
  a `/NAMESPACE` suffix and the context do not fit the `kubernetes`
  section, which the migration does not write), Azure and the files
  of remote docker-compose hosts get a review note. The methods become
  `generate` settings (`random` a string of 48, `random-N`,
  `random-words[-N]`, `random-uuid`, `manual[-N]`); in `local` that makes
  `secret generate` store a random value where 1.x used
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
  (`taito_namespace` and the kube context of 1.x are created by the
  runtime, not configured).
- **Where:** `secrets` in `internal/project/legacy_secrets.go`.
- **Fix:** map Kubernetes secrets once the migration writes the
  `kubernetes` section, with `secretDefaults.kubernetes` set to
  `name: ${project.name}-${env.name}-${secret.group}` and
  `key: ${secret.property}`, the layout of 1.x.

#### Secret names keep the `.PROPERTY` suffix of 1.x (decision to confirm)

- **Symptom:** migrated secrets keep their 1.x names, such as
  `api-key.secret` and `db-app.password`. The suffix is the property of 1.x:
  its runtime (`internal/secret.SplitName`, the 1.x stores and plugins)
  keeps every property of one `NAME` together, such as the keys of one
  Kubernetes secret. The Go commands treat a name as a whole, and names
  without a dot work in every store; the docs show suffix-less names for new
  projects.
- **Decision:** names are not renamed: the 1.x commands that still run
  through the runtime, `legacy.variables` (`taito_secrets`), the file names
  that `compose copy-secrets` writes on servers and `passwordSecret` and
  `secretRefs` use them. A rename, such as `api-key.secret` to `api-key`,
  could come with a `config migrate --rename-secrets` option once the 1.x
  runtime is gone; each renamed secret would then name its store
  explicitly, because a template cannot make `api-key_secret` from
  `api-key`.
- **Where:** `legacySecret` in `internal/project/legacy_secrets.go`.

#### config migrate drafts images and deployments only as comments (gap)

- **Symptom:** `config migrate` writes drafts of `images` (a Bake target per
  container of `taito_containers` with a Dockerfile), `deployments.helm`
  (`scripts/helm` as `PROJECT-${env.name}` with `scripts/helm.yaml` and
  `scripts/helm-${env.name}.yaml`) and `deployments.terraform` (each
  directory of `scripts/terraform` with `.tf` files) as comments at the end
  of `taito.yaml`, because as active settings they would not do what 1.x
  did: 1.x built without a Bake file, substituted the `${taito_...}`
  settings in Helm values, and gave Terraform `TF_VAR_` variables and a
  backend from `taito_state_bucket`. The user writes the Bake file, renders
  the values and adds backendConfigs before uncommenting them.
- **Where:** `sectionScaffold` in `internal/project/legacy_scaffold.go`.
- **Fix:** add value rendering to `deployments.helm`, or a Bake file
  generator, if projects need the conversion.

#### Styled output does not cover every command (polish)

- **Symptom:** in a terminal, `internal/ui` styles doctor, plans (with
  `# removes data` after destructive steps, from `process.Destructive`),
  `config validate`, `links`, `task list`, the secret plans, questions,
  `--verbose` traces, the `taito-go:` notes, and the `ERROR:`, `WARNING:` and
  `taito:` or `taito-go:` lines of the compatibility runtime. Symbols, tables and trees fall
  back to ASCII outside UTF-8. Still plain: the help of the 1.x commands
  (`--legacy-help`), the confirmations of 1.x Bash steps (`taito::confirm`),
  the 1.x note styles (H1s, NOTEs), `config explain` and `config migrate`
  reports (aligned text of their own), and the steps of a 1.x workflow, which
  get no `✓` when they finish because the chain nests them.
  `process.Destructive` reads only the arguments, so a `DROP` read from stdin
  or a file is not marked, and the 1.x workflow plan (`workflow.WritePlan`)
  marks nothing. Checked by unit tests only, not by eye in a real terminal.
- **Fix:** low priority. A per-step mark for 1.x workflows needs the chain
  runner in `internal/workflow` to report the end of each step.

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
  string in a YAML value or a block comment (`/* */`), still keeps it in
  `legacy.variables`.
- **Where:** `readerName`, `readerContent` and `withoutComments` in
  `internal/project/legacy_readers.go`.
- **Fix:** low priority; the cost is a kept setting, not a lost one.

### Local development

#### `taito-user-config.sh` still reaches only the Compose commands (polish)

- **Symptom:** the Go form of a developer's own settings is
  `taito.user.yaml` (typed settings and `legacy.variables`, for `local`, read
  by every Go command). For 1.x projects, the `compose` commands in `local`
  still apply the literal assignments of `taito-user-config.sh` after it, the
  other Go commands ignore that file, and the compatibility runtime applies
  it in every environment; `config validate` warns while the file exists.
  Nothing converts it to `taito.user.yaml`.
- **Where:** `ops.LegacyComposeVariables` in `internal/ops/compose.go`,
  `project.ReadLegacyUserConfig` in `internal/project/user_config.go`.
- **Fix:** drop the reader with the 1.x runtime, or convert the literal
  assignments to `legacy.variables` of `taito.user.yaml` if projects ask.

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
  credentials through a credential helper of Taito instead.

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

### Plugins and extensions

#### Plugins in the Go commands are verified with fixtures only (gap)

- **Symptom:** version 2 plugin `commands`, `hooks`, `steps` and
  `providers.secretStore` now work in the Go commands (`deploy`, the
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

#### Plugin executables in Go commands get no Bash library (gap)

- **Symptom:** `legacyEnvironment: true` gives an executable in a Go command
  only the `taito_*` variables that `taito.yaml` gives (`legacy.variables`,
  `taito_project`, `taito_env`, …), not the Bash library or the variables
  that 1.x plugins computed. Scripts migrated from handler files that call
  `taito::…` functions fail there and work only in 1.x commands.
- **Where:** `legacyVariables` in `internal/plugins/session.go`.
- **Fix:** decide with A6 (section 2) whether the Go commands load the
  frozen library, or whether such scripts must be rewritten with
  `taito-go ext` helpers.

#### The secret commands run no plugin hooks (polish)

- **Symptom:** `taito-go secret read`, `write`, `generate` and `remove` run no
  hooks, unlike the other Go commands of a project, so a hook cannot, for
  example, log in to a vault first. Their reference pages say so.
- **Where:** the `secret` commands in `internal/cli/commands_data.go` use
  `run`, not `runConfig`, which `withPlugins` wraps.
- **Fix:** move them to `runConfig` and pin that the secret value never
  reaches a hook (hooks get only the command arguments).

#### Extensions of 1.x specs are fetched without a pin (known limit)

- **Symptom:** `taito-go extension fetch` downloads the git and archive
  extensions of `taito_extensions` and `taito_global_extensions`, but their
  specs (`git@HOST:ORG/REPO.git[/FOLDER]`, `NAME=https://…tar.gz`) carry no
  commit or checksum, so nothing beyond TLS and the host's credentials
  vouches for them. Fetch prints the commit or sha256 it got. A git
  extension is fetched without its `.git` directory, so the `git pull` of
  the 1.x `taito upgrade` cannot update it; `extension fetch --update` does.
  Fetching a git spec was tested only through its parts (the hardened git
  fetch of remote plugins, the spec checks); no ssh repository was cloned.
- **Where:** `FetchLegacyExtension` in `internal/extension/remote/legacy.go`.
- **Fix:** none planned: convert such extensions to pinned remote plugins
  (`config migrate` notes them).

### Secrets

#### `environment apply` generates no secrets (gap)

- **Symptom:** `taito-go secret generate --all` stores the missing secrets of
  an environment by their `generate` settings, but `environment apply` does
  not run it, as the 1.x `env apply` did. The 1.x methods `file`, `csrkey`,
  `htpasswd`, `template`, `copy/` and `read/` have no `generate` type, and
  there is no command to export secrets. `secret generate --all --replace`
  leaves out the secrets that another environment or pattern shares, also
  for `dev`, whose secrets a `pr-*` that extends it shares (decision to
  confirm: rotating them from `dev` takes their names).
- **Where:** `internal/cli/secret_generate.go`;
  `internal/project/legacy_secrets.go`.
- **Fix:** decide whether `environment apply` runs `secret generate --all`
  first.

#### Secret stores beyond Google, AWS, Kubernetes and files (gap)

- **Symptom:** `secrets.NAME` supports `kubernetes`, `google`, `aws` and
  `file`. The AWS store (Secrets Manager and the SSM Parameter Store) is
  tested with the recording runner only. Azure Key Vault and HashiCorp
  Vault have no store: 1.x had none either (`azure-secrets` serves only a
  database token, `vault-secrets` is empty). `aws.profile` is left out when
  `AWS_ACCESS_KEY_ID` is set, as 1.x did; untried against a real account.
- **Where:** `Secret` in `internal/project/connection.go`;
  `internal/secret/aws.go`.
- **Fix:** verify the AWS store against a real account and remove its
  Experimental note; add Key Vault (`az keyvault secret`, value on stdin with
  `--file /dev/stdin`) and Vault (`vault kv`, value with `-` on stdin) when a
  project needs them.

### Databases

#### Managed database users are not dropped, nor created by `environment apply` (gap)

- **Symptom:** `taito-go database create` and `taito-go database users` create or
  update the manager, app and viewer of `roles` and grant their privileges.
  No command drops a user that a role no longer names, `environment apply`
  creates no databases or users, and the collation and `db.sql` of 1.x are
  not applied. `config migrate` writes `passwordSecret` of the database for
  the role that the commands connect as, and `connectPasswordSecret` for the
  other roles with a mapped secret; it gives no role a `passwordSecret`, as
  the users of a 1.x project exist, so `database users` creates nothing in a
  migrated project until one is added. Tried against local PostgreSQL and
  MySQL only: on managed servers (Cloud SQL, RDS, Azure) the administrator
  may lack what the statements need, such as granting `pg_signal_backend`.
  MySQL passwords are sent as clear SQL (no client-side hash that works
  with `caching_sha2_password`).
- **Where:** `Roles` in `internal/database/roles.go`; `DatabaseLifecycle`
  in `internal/ops/providers.go`; `internal/project/legacy_migrate.go`.
- **Fix:** add `database users --drop` if needed, decide whether
  `environment apply` runs `create` and `users`, and verify on each managed
  service.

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

#### Zones from 1.x templates need the runtime (gap)

- **Symptom:** `taito-go zone apply`, `destroy`, `init` and `status` run the
  workflows of `deployments.lifecycle` in a zone directory, without `--env`,
  and `zone doctor` runs the doctor checks for the zone. A zone created from
  a 1.x infrastructure template has no such workflows: its Terraform module
  reads the `*.yaml` files of the zone rendered into `*.json.tmp` variables,
  and its `zone apply` is an interactive sequence of plugin steps (secrets,
  certificates, the registry secret, DNS guidance, placeholders, the remote
  state switch, bastion keys). So such a zone, which lists its plugins in
  `legacy.plugins`, keeps running the 1.x commands through the compatibility
  runtime (`legacyZone` in `internal/cli/zone.go`), as do `zone create`,
  `zone maintenance` and `pool drain` in every zone. `config migrate` writes
  no `deployments` for a zone.
- **Where:** `internal/cli/zone.go`; the 1.x steps in `internal/bridge`
  `native_*_zone.go` and `workflow_environments.go`.
- **Fix:** publish infrastructure templates whose `taito.yaml` has the
  workflows (Terraform variables in `.tfvars` files instead of rendered
  YAML), and decide what of the interactive steps becomes tasks of the
  template, before the 1.x runtime goes. Decide also whether `zone apply`
  should confirm the zone as 1.x did; today only `zone destroy` always asks.

### Release

#### The command is `taito-go` during the parallel period (decision)

- **Decision:** the Go version is installed and run as `taito-go`, so that it
  and Taito CLI 1.x (`taito`) can be used side by side on one machine, each
  project with one of them. The release bundle, the checkout, the GitHub
  Action and the completion files put nothing named `taito` on `PATH`; the
  docs and every message say `taito-go`. `cliname.Command` is the one source
  of the name; the compatibility runtime uses `taito_go_command`, which the
  Go launcher sets, so that it still says `taito` under a 1.x launcher. Only
  the `taito-tools` image also has `taito`, as a second name, because it has
  no 1.x. See "Use both versions side by side" in `legacy/migrate.mdx`.
- **Open:** sign the bundles in `release.yaml`; the 1.x images with a
  matching runtime are not published from here.
- **When 1.x is retired, rename `taito-go` to `taito`:** set
  `cliname.Command`, the default of `commandName()` already being `taito`;
  rename the binary in `make build`, `release/package-preview`,
  `release/activate-preview`, `action/install`, `action/run` and the tests
  (`bin/taito-go`, the `taito-go_VERSION_*` archive and checksum names, which
  `action/install` downloads, in the same commit); the completion files
  (`_taito-go`, `complete -F _taito_go taito-go`) and `legacy/src/taito-go`;
  the `taito-go` link and its `taito` second name in the `taito-tools` image;
  the check of `preferOwnLauncher` (a binary named `rootName`); and the docs
  (`make docs`, the samples, and the hand-written pages, which say
  `taito-go` about 1,700 times). Projects then change `taito-go` back to
  `taito` in their scripts, tasks, plugin steps and CI, or keep a link.
- **Maybe:** `taito-go doctor` could note the `package.json` scripts that
  run on the host (`taito-host-*`) and call `taito`, which reaches Taito CLI
  1.x there. Not done: a project that both versions still run keeps `taito`
  on purpose.

## 7. Final review and polish

Do this after the fixes above.

### Code review and cleanup

- **Review:** one round is done: the Go code, the scripts and the workflows were read and about 70 findings fixed. Repeat it before the release. Left open from that round:
  - **Workflow lint:** actionlint (with shellcheck) finds nothing; zizmor `--offline` leaves only `self-repository` (help level: `uses: ./` could use the self-repository syntax) and informational `anonymous-definition` findings.
  - **Test variables of a root runtime:** the 1.x test step writes the `test_all_*` and `test_TARGET_*` values to a 0600 `.taito-test-*.env` file in the project, which the host script removes with a trap. With `--root` the tools container creates it as root, so the host's `docker` cannot read it. A value with a line break (or for `docker compose run`, a single quote) still goes in the arguments, and older Compose v2 releases have no `docker compose run --env-from-file` (the release that added it is not checked; Compose 5.5 has it).
  - **DigitalOcean token:** `doctl auth init` now reads `DIGITALOCEAN_ACCESS_TOKEN`, as doctl's own help says; not tried with the doctl of the 1.x image or a real account.
- **Second review round** of the code of 6e3a0e6..5f66876 (remote Compose, the SSH tunnel, SCRAM, secret generate and remove, the AWS store, container mode, patterns, the migration readers, the GitHub Action). Fixed: a tools image from `TAITO_TOOLS_IMAGE` or the user settings that `docker` would read as an option, workflow commands in the error messages of `action/install` and `action/run`, and the tag behind `/releases/latest`. Left open (all low):
  - **Shell quoting on Compose servers:** `Host.SSH` in `internal/compose/host.go` quotes for POSIX sh, bash and zsh. A fish login shell reads `\'` inside single quotes as an escape, and `compose.secrets.directory` allows backslashes. Fix: refuse `\` in the directory (`hostPathPattern` in `internal/project/compose.go`), or document that the SSH user's login shell must be POSIX-like.
  - **Container mounts:** `Container.Wrap` in `internal/process/container.go` mounts with `--volume PATH:PATH`, which breaks on a path that contains `:`. `files` mounts every existing path that an argument names, read-write, including paths in credential directories that the tool does not get. Fix: `--mount type=bind,...` with CSV quoting; apply the withheld directories to arguments too, and mount read-only where the tool only reads.
  - **Tools image check:** `chooseToolsImage` in `internal/cli/tools.go` checks only `tools.image` of `taito.yaml` as an image reference. `TAITO_TOOLS_IMAGE` and the user settings reach `docker pull` and `docker image inspect` unchecked (`process.Container` now refuses an image that starts with `-` or holds whitespace). Fix: validate every source with `validImageReference`.
  - **Negated checks in test scripts:** `! grep …` lines in `test/go-preview` never fail under `set -e`. Rewrite them as `grep … && exit 1`.
- **Clean up:** remove dead code, leftovers of the Bash migration that nothing uses, stale comments and unused test fixtures. Keep `make verify` and the docs checks passing.
