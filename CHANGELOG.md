# Release notes

The notable changes of each release of Taito Go. `taito-go version --notes` prints this file. The release notes of Taito CLI (Bash) are in the [taito-cli repository](https://github.com/TaitoUnited/taito-cli).

This project adheres to [Semantic Versioning](https://semver.org/). The Go version has version numbers of its own, starting from 1.0.0; they do not continue the 0.x version numbers of the Bash version.

## 1.0.0-preview.16

### Pulumi (experimental)

Tested with the real Pulumi CLI, a local backend and a passphrase; not verified against a real cloud project.

- **New: Pulumi programs as deployments.** `deployments.pulumi` names the Pulumi programs of a project, and a `pulumi` step of a workflow runs `pulumi up` for the stack of the environment: `taito-go deploy --env dev --image-tag "$GITHUB_SHA" --yes app`. `--dry-run` runs `pulumi preview --diff`. A step takes the actions `up`, `preview`, `destroy` and `output`.
- **New: `taito-go pulumi stack preview`, `up`, `output` and `destroy`** run one program on its own, such as one that no pipeline deploys. Options after `--` go to Pulumi for that run, such as `--exclude`; a word that is neither an option nor the value of the option before it is refused, as `pulumi up` would take it for a template.
- **Every preview and update checks the policy packs** of the program with `--policy-pack`, by default `@taito/infra-policies`, found as Node.js finds a package. A pack that is not installed stops the command, also with `--plan`. `policyPacks` cannot be empty and replaces the default; `config validate` warns about a list without `@taito/infra-policies`.
- **Every command names its stack and its backend.** The backend of the environment is passed as `PULUMI_BACKEND_URL`, and a command fails for an environment without one. Pulumi does not get the `PULUMI_OPTION_` variables of the shell, nor `PULUMI_SKIP_CONFIRMATIONS`, `PULUMI_RUN_PROGRAM` and `PULUMI_CONTINUE_ON_ERROR`, and a program gets an image tag only from `--image-tag`, as `TAITO_IMAGE_TAG`.
- **Without a terminal, and for an AI agent, `pulumi up` and `destroy` need `--yes`**, and the command fails before any step runs.
- **Pull request environments:** with `createStack`, the stack is created before an update or a destroy and removed after a destroy, and `configFile` makes it read the settings file of another stack, such as `Pulumi.dev.yaml`. The stack needs a settings file that has an encryption key, and no settings file is written. A destroy of a part of the stack, such as one with `--target`, keeps the stack. `environment list` finds the environments by the stacks of such a program, and `environment destroy --state` removes the empty stack of a program that the workflow destroys.
- **`doctor` and `tools.versions` know `pulumi` and `node`**, which run from the computer also in container mode. `environment output --output json` takes Pulumi output steps, and leaves out the outputs that are secret as a whole.

## 1.0.0-preview.15

### Commands

- **`cloud-run execute` returns sooner.** It asks for the state of the execution every two seconds, apart from reading the log. After a success it reads the log twice more, two seconds apart, and a third time only when the second read brought new lines or nothing was printed; lines that reach Cloud Logging later are missing from the output. It returned 15 to 20 seconds after the execution ended, as it read the log three times five seconds apart; it still does after a failure. Requests for the state that fail for less than 20 seconds do not fail the command, and the last reads of the log end within 30 seconds.
- **New: `--timings`, and `TAITO_TIMINGS` for every command of a job**, print how long each external program of a command took, on stderr, as one line of JSON where errors are JSON. A program is named by the command words of a tool that Taito runs itself, and otherwise by its program alone, never by an argument.

## 1.0.0-preview.14

### AI agents

From the ranking that the agent of a migrated project made of its 107 sessions.

- **An agent gets the result of a command in one line.** When an AI agent runs a command that changes an environment (`deploy`, `environment apply`, `database migrate deploy`, `terraform module apply` and the like) without a terminal, the output of its tools goes to a file under `.taito/tmp/logs/`, which Git ignores. Success prints one line and the outputs of Terraform; a failure prints the lines that report an error, the last 20 lines and the path. `--verbose` prints the output as it comes; a person, a plan and a dry run get it as before.
- **`logs` ends for an agent.** `compose logs`, `kubernetes logs` and `cloud-run logs` print the past lines and exit when an AI agent runs them. New: `--follow` and, for the first two, `--no-follow`. The plan of `kubernetes logs` tells whether it follows.
- **No question that an agent cannot answer.** A workflow or `terraform module apply` whose Terraform would ask for a confirmation stops before anything runs, and before a person is asked to approve its plan, and names `--yes`. `secret write`, `secret add` and `secret generate --from-file -` give up after a minute when the stdin of an agent stays empty.
- **`agent check` decides a command line without its arguments** by its command and environment: `taito-go deploy --env prod` is `deny` or `ask`, where it was `none`. The complete command can get a stricter decision.

### Commands

- **New value: `TAITO_LINK_<LINK>`**, the URL of each link of the environment, with the port of the git worktree in a linked one. Tasks, Compose files and plugins get it like the other `TAITO_*` values. Links whose names give the same value, such as `web-app` and `web_app`, get none, and `config validate` warns about them. A link with `envSuffix: required` has none in `local`.
- **`compose list` and `compose prune` work in a worktree whose Compose files cannot run**, such as one that sets `container_name`, so its stack can always be removed. They run no plugin hooks there.

## 1.0.0-preview.13

### Commands

- **`image promote` keeps the digest of an image of one platform.** It passes `--prefer-index=false` to `docker buildx imagetools create`, which otherwise wraps a single manifest in a new image index, so the tested and the released image have the same digest. It needs a Buildx that has the option.
- **New: `environment destroy --state` deletes the Terraform states that the destroy left without resources**, for modules with a `gcs` backend. An environment of a pattern, such as `pr-12`, then leaves `environment list`. A state with resources stays, with a note, and a bucket with versioning keeps the earlier versions.
- **`environment list` fails when a place could not be read**, after it has printed the list, and names the place on stderr with `--output json` too. A script no longer takes a list that lacks environments for a complete one.
- **`environment list` marks an environment as empty when its modules share a folder.** A module that has no state for the environment no longer counts as one with resources.
- **`environment list` is faster with many environments.** It reads the states of 40 environments with one `gcloud` command, four at a time, and tells on stderr that it reads them. New: `--names-only` reads no state and marks none.
- **`config migrate` adds the item "Remove what only the Bash version needed"** to its checklist, with a section of the guide that lists what the migration carries over: `test-suites` files, `sleep` in test tasks, unused `secretFiles`, duplicate tasks, template files, and resources that the old pipeline created outside Terraform.

## 1.0.0-preview.12

### GitHub Action

- **`tools-image` with `tools: host` no longer fails the step.** The action leaves the image out and prints a notice, so an action that wraps it can pass both inputs.

### Commands

- **`terraform module plan` and `apply` take `--image-tag`, and `apply` takes `--yes`.** The module gets the tag as a deployment gives it, and `--yes` applies without the confirmation of Terraform, so a pipeline can apply one module, such as the Cloud Run job of the migrations, before the deployment.
- **`environment list` marks an environment that was destroyed.** An environment that is found only as a Terraform state, and whose states hold no resources, is shown with `(no resources)` and has `"empty": true` in the JSON output.
- **`config migrate` names the new commands in its checklist:** `image bake --push`, `image promote --image-tag` and `wait` in place of the steps of the Bash version.
- **`wait` takes a path per link**, as in `wait client:/uptimez client:/api/uptimez`. The addresses of one command share its timeout.

## 1.0.0-preview.11

### GitHub Action

- **New: `require-head: true` stops a stale run.** The action fails unless the commit of the run is still the head of its pull request, which must be open, or of its branch; a first run that a newer push overtook fails too. A run that is started again keeps the commit of its first run, so without the check an old run deploys older code over a newer release, and the run of a closed pull request creates its environment again.

### Configuration

- **Breaking: a secret has no `generate` any more.** `type`, `length`, `domain` and `subject` are settings of the secret itself, and a secret that sets only its type is written as the type alone: `api-key: manual` instead of `api-key: { generate: { type: manual } }`. A `generate` key fails `config validate` with a message that says so; move its settings one level up. `config migrate` and `secret add` write the new form. In an environment, the type alone replaces the type, length, domain and subject of the base entry and keeps its store.

### Commands

- **New: `images.NAME.repository` tells Taito where an image is.** With the repository of an image and `--image-tag`, Taito knows the reference of the image. Tasks, Compose files, rendered files, Terraform (as `taito_image_<name>`) and the Bake file get it as `TAITO_IMAGE_<NAME>`, such as `TAITO_IMAGE_SERVER`, so a Compose file with `image: ${TAITO_IMAGE_SERVER}` pulls the image of the pipeline run by itself.
- **New: `image exists TARGET --image-tag TAG`** tells whether the registry has an image, with the exit status 0 or 1, so that a pipeline can require a released image before it deploys it. A registry that refuses or does not answer is asked three times, and then the status is 3, as it is for an image without a repository or a tag: an error is never taken as a missing image.
- **`image bake` takes `--push` and `--unless-exists`, and gives the Bake file the project variables.** `--push` pushes what the build produced, so one Bake file serves a local build and the pipeline. `--unless-exists` builds nothing when the registry has the image with the tag, so a repeated run does not replace an image that was tested. The Bake file now gets the `variables` section and the `TAITO_*` values in its environment; before, only the tag variable. A variable of the project wins over one of the same name in the shell. For the policy for agents, `image bake --push` changes the environment. `bakeTarget` may name a group of the Bake file.
- **`image promote` can promote the image of a commit.** `promote.from` and `promote.to` may use `${image.repository}` and `${image.tag}`, the tag of the new `--image-tag`, as in `${image.repository}:${image.tag}-untested`. `--all` promotes every image that has a `promote` section (with `--image-tag`, those that use `${image.tag}`), and `--unless-exists` leaves a destination that exists as it is.
- **New: `wait LINK [LINK ...]` waits until links of the project answer.** It asks the URL of each link until it answers with a status from 200 to 299, without following redirects, and fails after `--timeout`. `--path` asks a path under the URL, and `--contains` needs a text in the answer, such as the commit that a version endpoint reports.
- **New: `cloud-run execute JOB` runs a Cloud Run job and waits for it.** It starts an execution of a job of the new `cloudRun.jobs`, prints the log of that execution as it runs, and fails when the execution fails. With `--image-tag` it first sets the image of the job to the image of its `image` setting with that tag, so that migrations run in the image that is deployed next. Taito does not create the job: define it with Terraform. `config validate` checks that the `image` of a job is an image with a `repository`.
- **New: `environment list` lists the environments, with those that exist of each pattern.** It finds the instances of a pattern such as `pr-*` in the Terraform state in Google Cloud Storage, among the Kubernetes namespaces and among the Helm releases of a shared namespace, to show the pull request environments that were never removed.
- **New: `secret add [NAME]` declares a secret and sets its value.** Adding a secret took an edit of `taito.yaml` and then `secret generate` or `secret write`. `secret add` writes the entry after the last secret of the `secrets` section, in `.taito/secrets.yaml` when the project has that part, without changing another line, and sets the value. In a terminal it asks for the name, the suffix of the name where the stores use it, and how the value is made, shows the declaration before it writes it, and then offers the other environments one by one. `--type`, `--length`, `--from-file`, `--from-env` and `--declare-only` answer the questions without a terminal. It ends with a summary of the environments and with what is left: the settings that give the secret to what reads it, and the command for each environment without a value. When the value cannot be set, the declaration stays and the command says so.
- **`--from-env ENV` copies secret values between environments.** `secret write --from-env dev NAME`, `secret generate --from-env dev NAME` and `secret rotate NAME --from-env dev` store the value that the secret has in another environment, such as that of `dev` for local development. `secret generate --all --from-env dev` copies every secret that `dev` has and the environment lacks. The value is not printed.
- **`environment apply` no longer pauses silently while it checks the secrets.** It looked up each secret in its store one after another and printed nothing, which took a long time in a project with many secrets in Google Secret Manager. It now prints `Checking the values of 21 secrets of dev (leave out with --skip-secrets)...` first, looks up eight secrets at a time, and ends with `All 21 secrets have a value.` `secret generate` checks its secrets the same way. With `--verbose` the lookups run one by one, so that their commands are printed in order.
- **A secret that is not declared.** The error of a name that is not under `secrets` now ends with the command that adds it, `taito-go secret add NAME`.

### Migration

- **`config migrate` leaves out an environment that `taito_environments` does not list.** The configuration of full-stack-template tests `canary` by name and runs it with the settings of `prod`, so every project of that template got a `canary` environment, also when it never deployed one. Such an environment is now left out, with a review note and an item under "Decide" in the checklist. Name it with `--env`, as in `--env dev,prod,canary`, or add `--include-template-patterns`, to write it as before.

## 1.0.0-preview.10

### Commands

- **`cloud-run logs` shows structured logs.** A service that logs JSON gave empty lines, as `gcloud run services logs` prints only text. The command now reads Cloud Logging with `gcloud logging read` and prints the time, the severity and the message of each entry: its text, the `message` or `msg` of its JSON, or the whole JSON. It starts with the last 400 entries of the last 24 hours, or of `--since`, and follows new ones with a delay of a few seconds; `--no-follow` stops after the past entries. It no longer needs the `beta` and `log-streaming` components of `gcloud`, and the tools images no longer have `log-streaming`.
- **Homebrew tools that are not on `PATH`.** Homebrew does not link `psql`, `pg_dump` and `pg_restore` of `libpq` and `mysql` and `mysqldump` of `mysql-client`. When one of them is installed but not on `PATH`, `doctor` and a command that needs it name its directory and print the line that adds it to `PATH`, instead of the hint to install it.
- **`environment down` and `environment destroy` without `--image-tag`.** A Terraform destroy whose rendered files read `TAITO_IMAGE_TAG` failed without a tag. It now gets the placeholder `none`, which `--plan` prints. Steps that plan or apply still fail, and the message says which option to pass.
- **Breaking: arguments of a task that have no safe place are refused.** Taito adds the arguments of a task to the end of its command. After a command of several lines or one that ends in `;`, an argument ran as a command of its own; after `fi` it was a syntax error, and after a comment it was lost. Such a task now fails before anything runs, also with `--plan`, when it is given arguments, and the message says why. Write `"$@"` in the command where the arguments belong. Without arguments every task runs as before.
- **Breaking: a task of several steps no longer passes its arguments to its last step.** They go to each step that references them, with `"$@"` or `$1` in a string, also in `parallel`, `if` and `finally`. A task whose steps have no such reference refuses arguments. A task that has only `deps` refuses them too.
- **`$1` in single quotes is no reference to the arguments**, as in `awk '{print $1}'`: such a command gets the arguments at its end, where they were lost before. The same goes for `\$1`, comments and the body of a shell function.
- **Help of a task.** `-h` or `--help` alone after a task, as in `taito-go NAME -h`, `taito-go NAME:TARGET:ENV -h` and `taito-go task run NAME -h`, prints what the task runs, whether it takes arguments and the ways to run it, instead of running the task. `taito-go task run -- NAME -h` gives `-h` to the task. The same goes for `taito-go database migrate deploy TARGET -h`, its alias `db deploy -h` and the other `migrate` commands, which ran the migration task with `-h`: they print the help of the command.

### GitHub Action

- **The version inside a composite action.** The action reads the release tag that it is used at from the path of its checkout, as `github.action_ref` can be empty, or the ref of the outer action, inside a composite action. Set the `version` input there: it does not depend on either.
- Fixed: when there was no release to install, the action printed the error and went on with an empty version, which ended in a 404. It now stops at the error.

### Databases and secrets

- **Privileges for users that Taito does not create.** `database create`, `recreate` and `users` now grant the manager, `app` and `viewer` of `roles` the privileges of their role whenever the role names a `user`, also with only a `connectPassword` setting or none. Before, they granted nothing unless Taito managed the manager, and the application got "permission denied" on every table after a `recreate`. `database users` repairs such a database: it grants on the tables that exist too. A user that is not on the server is skipped with a note, and `--plan` shows the SQL.
- Fixed: with a password setting on the manager only, the users of the other roles lost the right to connect to the database.
- **`database drop`, `recreate` and `kill` read only the password that they use**: that of the manager for PostgreSQL, and that of the master user for MySQL. Before, they read those of all managed users, so an account that may read only one of the secrets could not drop a database.
- **`locale` of a PostgreSQL database**, such as `fi_FI.UTF-8`, sets the collation and character classes of a database that `create` and `recreate` create. Both first check that the server has the locale, so that `recreate` does not drop a database that it cannot create again. Without `locale` nothing changes.

### Migration from Taito CLI (Bash)

- **Privileges of the database users.** The roles that `config migrate` writes now get their privileges, as with the Bash version, without a change in `taito.yaml`.
- **The locale of the databases.** `config migrate` writes `locale` for the PostgreSQL databases of remote environments: `db_NAME_collate`, or `fi_FI.UTF-8`, the default of the Bash version. `local` gets none, as the `postgres` image does not have it.
- **Arguments of migrated tasks.** The migration writes tasks that take the arguments that the Bash version gave to their scripts. The task `install` of a project with an `install-ci` script takes none and refuses them; before, they were a syntax error. The checklist item about scripts to move by hand says where `"$@"` goes.
- **Tasks that share an address.** The review notes name each pair such as `release` and `release-prod`, for which `release:prod` is refused, with the commands that run them.

## 1.0.0-preview.9

### Commands

- **`secret update[:ENV] SECRET` is an alias of `secret generate --replace`**, like `secret rotate` and as in Taito CLI (Bash). It was an alias of `secret write`, which reads the value from stdin and looked like a hang in a terminal. A script that pipes a value into `secret update` must use `secret write`.
- **`secret generate --replace` of a secret without a `generate` setting**, also as `secret rotate` and `secret update`, asks for the new value in a terminal, and fails without one. Before, it replaced the value, which may be a token that a person stored, with a random string. Pass `--type string` for a random one, or give the secret a `generate` setting. Without `--replace`, such a secret still gets a random string when it has no value.
- **Secret names without the suffix.** `secret read`, `write`, `generate`, `remove` and `export` and their aliases take `api-key` for `api-key.secret` when one secret matches. When several match, the command fails and lists them, and for an unknown name it lists the secrets that have the text in their names.
- **`secret write` in a terminal** asks for the value, twice and without echo, instead of waiting for stdin without a word. A value from a pipe or `--file` is stored as before. The name, the environment and the store settings are checked before the value is read.
- Fixed: `secret show`, `secret update` and `secret rotate` without an environment, such as `secret show api-key`, failed with "unknown secret action".

### Migration from Taito CLI (Bash)

- **`secret update:ENV`** in a CI/CD workflow gets `--yes`, like `secret rotate:ENV`, and is on the checklist elsewhere, because it asks before it replaces a value.

## 1.0.0-preview.8

### Commands

- **Chart dependencies of an `apiVersion: v1` chart.** `helm upgrade`, a Helm step of a workflow and their `--plan` and `--dry-run` fetch the dependencies of `requirements.yaml` with `helm dependency build` when there is a `requirements.lock`, and with `helm dependency update` when there is not, as they do for the dependencies of `Chart.yaml` and `Chart.lock`. Before, such a chart without a committed `charts/` directory failed to upgrade.
- **Skipped values files.** A file of `render.files` that does not exist is still skipped, and `--plan` now names it on a `# Skipped` line, `--output json` in `skipped` of the rendered file, and `--verbose` in a comment after the command.
- **An alias with an undefined environment.** `deploy:canary` in a project without the environment and the workflow `canary` says that `canary` is neither, and lists the environments and the workflows, instead of "deploy needs an environment". The aliases of databases and links do the same, and an alias without a target, such as `env apply:canary`, says that `canary` is not an environment.
- **The hint for a label after the tag** of `deploy:ENV TAG LABEL` names the file as the Bash version found it, with the label in lower case and its spaces as hyphens, quoted for the shell, says that the Bash version skipped a label without a file, and names the labels whose file does not exist.

### Configuration

- **`imageTagValue` takes a list** of chart values, such as `[build.imageTag, global.build.imageTag]`, for a chart whose dependencies read the tag from `global`. Each gets the `--image-tag` with `--set-string`; without a tag none is set.

### Migration from Taito CLI (Bash)

- **Pull request environments with Kubernetes secrets.** `config migrate` converted no `pr-*` pattern of a project whose database certificates were Kubernetes secrets, and a second run asked for `--accept-lost-environments` although `taito.yaml` had the pattern. It now converts the pattern, and a pattern that `taito.yaml` defines already is not lost.
- **The secrets of the `kubectl` plugin** are written in the `kubernetes` store, with `secretDefaults` for the layout of each environment and the namespace of a `copy/` or `read/` secret, and the databases get their password settings in each environment. Before, only the database certificates were written, and the checklist asked for the rest.
- **`taito_env` of an environment that runs as another**, such as `pr-123` as `dev`, becomes the variable `env` of the pattern, and the Helm release renders `scripts/helm-${var.env}.yaml`, as the `helm` plugin did.
- **The `--set` values of the `helm` plugin** that the chart reads, such as `global.env` and `global.zone.name`, go to `scripts/helm-set.yaml`, which the release renders last, and the image tag goes to `imageTagValue`, as `build.imageTag`, `global.build.imageTag` or both, by what the chart reads. The migration no longer edits the files of a chart.
- **`canary`** and other environments that the configuration sets up by name, with the settings of a listed one, become environments that extend it.
- **Workflow steps that ran the image** (`uses: docker://…taito-cli…` with `args`) become `run` steps that call `taito-go`, after the setup step of the action; a step that cannot be converted goes on the checklist.
- **`ci_exec_*` settings** that turned CI/CD steps off in some environments go on the checklist with the environments that ran the steps and the workflow lines.
- **The checklist names more:** the `gcloud` command for the cluster of each environment, the Bake target of an image that the Bash version built from another directory or with another Dockerfile, a remote database whose user has no password secret, and for each CI step that still runs the image, what to write instead.
- `config validate` no longer warns about a variable such as `db_database_ssl_ca_secret` that names a secret of the Bash version, and the `unset-settings` item says how to define a setting named `taito_*`.

## 1.0.0-preview.7

### Commands

- **`deploy --values FILE` and `deploy --render FILE`**, both repeatable, add values files to every Helm upgrade step of a deployment for one run, for example a file for each label of a pull request. `--values` passes a file to Helm as it is; `--render` replaces the variables in it and adds it to the rendered file of the release. Helm reads the `values` of the release, the rendered file and then the `--values` files.
- **`stop:ENV` of a remote environment** runs `environment down`, as `stop:ENV` did in Taito CLI (Bash): it removes the release and asks first. Locally and on a Compose server it is still `compose stop`.
- **The alias `clean:TARGET`** runs `compose recreate TARGET`. A bare `clean` runs a task of the project with that name.
- Fixed: an alias that takes a tag, such as `deploy:ENV TAG`, took the value of an option before the tag as the tag.
- Fixed: the reference listed `[:TARGET]` for the aliases of commands that take no target, such as `status[:ENV]`.
- Fixed: with the tools in a container, `auth` could not add the context of a GKE, EKS or AKS cluster when `KUBECONFIG` named a file that did not exist yet: the tool now gets the directory of the file and creates it.
- Fixed: `environment destroy` failed after `environment down` (`stop:ENV`) with "release: not found", as Helm refused to uninstall the release a second time. A workflow step that uninstalls a release now succeeds when the release is gone.
- Fixed: `deploy:ENV TAG LABEL`, a deployment with a label of the Bash version, failed with "expected deploy WORKFLOW"; it now says to pass `--render scripts/helm-LABEL.yaml`.

### Databases and secrets

- **TLS certificates from secrets.** `postgresTLS` and `mysqlTLS` take the CA, the client certificate and the key from secrets with `caSecret`, `certificateSecret` and `keySecret`. The database commands write them to files that only you can read, in a temporary directory, and remove it when they end. `--plan` reads no secret.
- **A Kubernetes secret in another namespace.** `namespace` of a `kubernetes` secret, or of `secretDefaults.kubernetes`, reads the secret from another namespace than that of the environment. Taito only reads such a secret: `secret write`, `generate` and `remove` refuse it.
- **A database proxy in another namespace.** `proxy.kubernetes.namespace` forwards the port to a proxy pod in another namespace, found by the selector of the target alone.
- Fixed: `environment destroy --secrets` and `secret remove --all` failed on a Kubernetes secret of another namespace; they now leave it out and say so.

### Migration from Taito CLI (Bash)

- **Confirmations.** `config migrate` adds `--yes` to the rewritten commands that ask for confirmation in CI/CD: GitHub workflows, and lines or scripts that set `taito_mode=ci`, which answered the questions in the Bash version. Elsewhere such a command goes on the checklist.
- **`taito down` becomes `taito-go down --volumes`**, as the Bash version removed the volumes.
- **The checklist lists more:** source files that run `taito`, which the migration does not edit; the readers of `taito_mode`, also when the project sets it; the lines that name `taito-config.sh` or `scripts/taito/`, which the last step deletes; and `taito build release:ENV`, which has no command in the Go version.
- **`taito_branch`** is written for each environment as the Bash version worked it out, when a project file reads it.
- **Database TLS and the Kubernetes proxy.** Outside `local`, a database gets `postgresTLS` with `mode: require`, as the Bash version used, and `caSecret`, `certificateSecret` and `keySecret` for the secrets `INSTANCE-db-ssl.ca`, `.cert` and `.key` of `taito_secrets`; MySQL gets `mysqlTLS` when the CA is among them. With the `kubectl` plugin, those secrets go to the `kubernetes` store, in the namespace of a `copy/NAMESPACE` or `read/NAMESPACE` method. `kubernetes_db_proxy_enabled=true` becomes `proxy.kubernetes` in the namespace `db-proxy`, with a target whose selector the checklist asks you to check, and the checklist lists the lines that name a certificate that the Bash version copied into the namespace of the environment.
- **Deployment labels.** `taito deployment deploy:ENV TAG LABEL` in a script becomes `taito-go deploy:ENV TAG --render scripts/helm-LABEL.yaml`, the values file that the label added in the Bash version.
- **Sqitch.** With the `sqitch-db` plugin, a database whose directory has `sqitch.conf` gets `migrationsDirectory`, which the database commands of the Go version need.
- Fixed: the Kubernetes context of a cluster whose `kubernetes_cluster_prefix` ends in `_`, as with GKE, named the cluster twice.
- Fixed: `secretDefaults` was not written for a project with a Helm release named after the environment, and it dropped the `namespace` of Kubernetes secrets.
- Fixed: `config validate` warned that a variable such as `db_database_app_secret` looked like a credential when it held the name of a secret with the prefix `PROJECT-ENV-` of the Bash version.
- Fixed: the checklist item for the secrets of an environment with the `kubectl` plugin did not say how the plugin named its secrets or that they belong under the environment.
- **A setting that only some environments set** and that a project file reads, such as `db_database_ssl_ca_secret` in `scripts/helm.yaml`, becomes an empty variable that those environments override, so the file renders everywhere as it did in the Bash version. A file that reads it as `${NAME-default}` keeps it unset.
- **A setting that a rendered values file reads and that no environment sets** goes on the checklist (`unset-settings`) with the lines that read it, as it is usually a leftover or a typo: the Bash version rendered it empty, and Taito stops with an error. The item goes when the lines are gone or the names are under `variables`.
- **Bare references in rendered files.** A Helm or Terraform values file that reads `$NAME` gets `${NAME}` for the names that the project sets or Taito provides, and the `$$` of a Helm values file becomes `$`, as `envsubst` read them in the Bash version; the other bare references go on the checklist (`bare-references`), as Taito passes them on as text.
- **Checklist items show their ID**, which stays the same from run to run, in place of a number. `--check` drops the item about the containers of remote environments once each of them has a `kubernetes`, `cloudRun` or `compose.host` setting.

## 1.0.0-preview.6

### AI agents and automation

- **`taito-go commands`** lists every command with its effect, which tells what the command changes without `--plan`: `read`, `local`, `change`, `destructive` or `secrets`. `--effect` lists the commands of one effect, and `--output json` prints the whole command tree for scripts and AI agents: usage, options, examples, aliases, and whether a command takes `--plan`, needs `--env` or passes its arguments on. The reference shows the effect of each command.
- **Tasks declare their effect.** `effect` of a task in `taito.yaml` is `read`, `local`, `change` or `destructive`; a task without it counts as `change`. `taito-go task list --output json` has the `effect` of each task.
- **A policy for AI agents.** Taito detects an AI agent from its environment (`CLAUDECODE`, `CODEX_*`, `CURSOR_AGENT`, `GEMINI_CLI`, `AI_AGENT`, or `TAITO_AGENT=1`) and refuses the commands that the new `agents` section of `taito.yaml` does not let it run, with exit status 77. `allow`, `approve` and `deny` list environments by name or pattern. Without the section an agent may change `local`, and a person approves every change of another environment; a command that removes data or resources needs approval also in an allowed environment. An agent may not print secret values with `secret read` unless `agents.secrets` is `allow`. Reading and `--plan` are always free. `TAITO_AGENT=0` tells Taito that a person runs the command. `config explain` shows what the policy says of the environment.
- **Approval in Claude Code.** `taito-go agent init` adds a PreToolUse hook to `.claude/settings.json` and writes a section on Taito to `AGENTS.md` (or `CLAUDE.md`). With the hook, Claude Code runs Taito commands that only read or plan without a permission prompt, shows its permission prompt with the reason for a command that needs approval, and blocks what the policy refuses. Allowing the command in the prompt is the approval: it passes the policy once, within ten minutes. `taito-go agent check COMMAND LINE` tells what the policy says of a shell command line, aliases included.
- **Approval of a plan.** In other agent programs, and without the hook, a command that needs approval is refused with the name of its plan, such as `a41f9c2e`, which `--plan` prints too. `taito-go approve PLAN` shows the project, the command and what it would run, and asks; it needs a terminal, and an agent cannot run it. After a yes the agent runs the command once, within 15 minutes, while its plan is the same.
- **Errors as JSON.** With `--output json`, or with `TAITO_ERRORS=json` for the commands that do not take it, a failed command prints its error on stderr as one line of JSON with its `kind` (`usage`, `configuration`, `tool`, `cancelled`, `interrupted`, `denied`, `approval` or `error`), `message`, `hint` and `exitStatus`. Before, `--output json` printed the error as text. Exit statuses are unchanged.

### Configuration

- **`config validate` warns less about variables.** A variable whose name looks like a credential is not reported when its value is the name of a secret of `secrets`, as `db_database_app_secret` of a migrated project is, or when only `environments.local` sets it.

### Local development

- **A local stack for each git worktree.** In a linked git worktree the `compose` and `database` commands of `local` use a Compose project name, published ports, local database ports and local links of the worktree, so the stacks of several worktrees run at the same time and each has its own database and migrations. The main checkout is not changed. `--worktree NAME` (`-w`) and `TAITO_WORKTREE` run a command in another worktree, `taito-go compose list` shows the stacks, and `taito-go compose prune` removes those of worktrees that are gone. `compose.worktrees` sets the distance between the ports or turns it off, and `compose.worktrees.shared` runs one PostgreSQL server for all worktrees, with a database for each on it. It needs Docker Compose 2.24. See [Work in several git worktrees](https://taitounited.github.io/taito-go/guides/local-development/worktrees/).

## 1.0.0-preview.5

### Installation

- **An install script.** `curl -fsSL https://taitounited.github.io/taito-go/install.sh | bash` downloads the release of your computer, checks it against the checksum file of the release, extracts it into `~/.local/share/taito` and links `taito-go` into `~/.local/bin`. `TAITO_VERSION` selects a version. See [Installation](https://taitounited.github.io/taito-go/start/installation/).
- **`taito-go upgrade` installs the latest release**, with the same checksum check, and moves the `taito-go` link to it. `taito-go upgrade VERSION` installs one version, or goes back to it when it is installed; `--check` tells whether another release is available. It works for a `taito-go` that was installed from a release.
- **`~/.local/share/taito/current` is a link to the active release**, which `activate` keeps current, so that the shell completion needs no change after an upgrade.

## 1.0.0-preview.4

### Configuration

- **`taito.yaml` can be split into parts.** A file of the `.taito` directory next to `taito.yaml` holds one section, named after it: `.taito/databases.yaml` holds `databases`, and `.taito/secrets.yaml` may hold `secretDefaults` too. Each environment can have a file of its own, `.taito/environments/NAME.yaml`, with what is under `environments.NAME`. Taito joins the parts with `taito.yaml` and checks the result as one configuration; a section, and an environment, is set in one file, and a problem names the part and its line. `version`, `name` and `defaults` stay in `taito.yaml`. `taito-go config validate` and `config explain` list the parts, and the new `taito-go config print` writes the configuration as one file. The parts have JSON Schemas of their own for editors. See [Split taito.yaml into parts](https://taitounited.github.io/taito-go/guides/configure/split-taito-yaml/).
- **`compose.services` gives Compose services their secrets and database port from `taito.yaml`**, so that the Compose files do not repeat them. It is optional, and a project moves one service at a time. Under a service name, `secretFiles` gives the container secrets as files of `/run/secrets`, `secretRefs` as environment variables, and `database` names the database that the service runs: Taito publishes its port on `127.0.0.1`, the one that the database commands connect to, and sets the variables of the official `postgres`, `mysql` and `mariadb` images unless `databaseVariables` is `false`. Taito writes them to a Compose file of its own for the time of each command; the file holds no secret value. A secret that is not in a file store is read from its store when a command creates containers. Setting the same port, variable or secret in `taito.yaml` and in a Compose file is an error. It applies in `local`; a Compose server does not use it. The new `taito-go compose suggest` prints the `compose.services` section that the Compose files of a project could use and the lines that it replaces, and makes the changes with `--write`: it adds the services to the `compose` section of `local`, in `taito.yaml` or a part, removes the lines from the Compose files, keeps the comments and the layout, and puts the files back when the result is not valid. The new `taito-go compose config` prints the merged configuration. `config migrate` leaves the Compose file as it is and adds an optional checklist item for the change. See [Configure Compose services from taito.yaml](https://taitounited.github.io/taito-go/guides/local-development/compose-services/).
- **The docs site has an image for link previews**, so that a link to it shows a picture in Slack and on social sites.
- **Tasks: commands as strings, steps, parallel runs and dependencies.** Ideas from [Taskfile](https://taskfile.dev), in the terms of `taito.yaml`. See [Project tasks](https://taitounited.github.io/taito-go/extend/tasks/).
  - `command` is a string, which runs in a shell with `sh -c`, or a list as before, which runs without one. Arguments of `task run` go to the end of a string, or where the string has `"$@"` or `$1`.
  - `commands` holds several steps that run in order: commands, `task: NAME` to run another task, and `parallel` to run entries at the same time, with the name of each before its output. `for` runs a step once for each item of a list, as `${ITEM}`.
  - `deps` names tasks that run first, in order, each once in a run.
  - `env` sets environment variables for a task and for a step.
  - `requires` lists the values that a task needs, with their allowed values, given as `NAME=value` before the other arguments or in the environment; `preconditions` are checks with a message.
  - `confirm` asks a question before the task runs (`--yes` answers it), `finally` holds steps that run also after a failure, `aliases` gives a task other names, and `internal` hides a task that other tasks run.
  - A `database migrate` command that runs a task asks the `confirm` question of the task too, and takes `--yes`.
  - A step takes `workingDirectory`, `if`, `platforms`, `ignoreError` and `timeout`.
  - `task run --plan` prints every step of such a task, and `task list` shows the required values and the aliases.
  - In a terminal a task with several steps says which step starts, each entry of a `parallel` step has a colour of its own before its lines, and a list tells how each entry ended and how long it took. A pipe gets the plain output.
  - A workflow step still runs a task of one command.
- **`config migrate` turns `taito-host-NAME` and `taito-NAME` scripts into tasks of their own.** A script that is a command without shell syntax, also after `cd DIRECTORY`, with `npm run`, `npm-run-all` or a chain of `&&`, becomes the command of its task as a string, such as `command: npm run uikit:preview --` with `workingDirectory: client`, where the task used to run the script with `npm run taito-host-uikit`. Scripts that `npm-run-all -p` ran at the same time become a `parallel` step. The checklist lists those scripts for deletion with the `npm pkg delete` command, and lists the scripts that still need a person, with what to do. A script of the project's own, such as `lint`, stays as it was. The tasks that the migration writes have their commands as strings.
- **`config migrate` asks whether to split a large `taito.yaml`.** A `taito.yaml` of 150 lines or more adds the item "Decide whether to keep taito.yaml as one file or split it into parts" to the checklist, and the migration guide and its prompt tell an AI agent to ask the person.
- **Breaking: Taito keeps its own files in `.taito/tmp/`**, not in `.taito/`, which now holds the parts of the configuration. Rendered values files are written to `.taito/tmp/rendered/`, and `config migrate` writes the checklist to `.taito/tmp/migration-checklist.md` and adds `/.taito/tmp/` to `.gitignore`. In a project that ignores all of `.taito`, as the earlier previews set it up, change the line `/.taito/` of `.gitignore` to `/.taito/tmp/`: `taito-go config validate` and `taito-go doctor` warn about the old line, and `config validate` fails when Git ignores a part. A `deployments` setting that names a file under `.taito/rendered` must name the new directory.

### Fixed

- **A task of one command runs the hooks of plugins.** Taito used to replace itself with the task before the hooks ran.
- **Database confirmations name the environment**, as in `drop database "shop" at 127.0.0.1:6432 (prod)?`. Through a proxy the address is the same for every environment.
- **`database import` and `database restore` do not use a port that is open already**, as the commands that drop a database do not: what listens there may be the proxy of another environment.
- **YAML merge keys work in `taito.yaml`.** An environment written as `<<: *dev` gets the settings of `dev`; it used to get the base settings without an error.
- **`kubernetes copy-to` and `copy-from` in container mode reach a file outside the project directory.** The directory was not mounted, so a copy to a pod failed and a copy from a pod was lost.
- **The MySQL client connects over TCP** in `database connect`, `status`, `dump` and `import`, also when `host` is `localhost`, which the client took as its Unix socket.
- **Three messages name the command `taito-go`**, among them `--plan is passed on to the command, not used by taito-go`.

## 1.0.0-preview.3

The third preview. It adds two commands, `promote` and `auth`, and renames short forms to command aliases.

### Commands

- **`taito-go promote --env ENV`**, with the alias `taito-go promote:ENV`, is for projects whose CI/CD deploys an environment when its Git branch gets commits. It moves the branch of the environment (`environments.NAME.branch`) to the commit of the branch of `promote.from`, such as `dev` to `main`: it fetches both branches, requires a fast-forward, shows the newest commits, the number of changed files and a link that compares the two commits on GitHub, GitLab or Bitbucket, asks the questions of `promote.checks` for the paths that changed and for a final confirmation, and pushes exactly the reviewed commit. `--check` stops after the summary and `--plan` prints the commands. A check can carry `instructions`, which are shown when its question is declined, and `promote.link` names a link whose address the summary shows. After the push it links to the pipeline runs of the branch. With `promote.requires.githubActions` it first requires that the workflow, and optionally a job, succeeded for the commit, and `--watch` follows the pipeline after the push; both read GitHub Actions with `gh` and are experimental. It replaces `taito env merge` of the Bash version. See [Promote a branch to the next environment](https://taitounited.github.io/taito-go/guides/build-and-release/promote-branches/).
- **`taito-go auth --env ENV`**, with the alias `taito-go auth:ENV`, signs you in to what the environment uses, with the provider's own commands: `gcloud auth login` and `gcloud auth application-default login`, `aws sso login` or `az login`, the command that adds a GKE or EKS context to the kubeconfig, and the sign-in of Docker to Artifact Registry, ECR and Azure Container Registry. It skips what is in order (`--reset` runs it all), prints the commands with `--plan`, and uses the sign-in without a browser when the tools run in a container. Taito stores no credentials. The steps for AWS and Azure are experimental. See [Sign in to an environment](https://taitounited.github.io/taito-go/guides/environments/sign-in/).
- **Plans read better in a terminal.** `--plan` shows the settings under a heading, the directory once, and the steps numbered, with the program in bold and its options coloured. In a pipe or a file the plan is unchanged: command lines, with the rest in comments.
- `taito-go doctor --strict --env ENV` shows whether you are signed in to what the environment uses (`Sign-in`). One that is not in order is a warning and does not fail `--strict`, and CI/CD skips the check.
- **`taito-go readme` is removed.** Open the `README.md` of the project instead. The command fails with that advice, unless the project has a task named `readme`.

### Help and documentation

- **Short forms are now called command aliases.** `taito-go restart:server:dev` is an alias of `taito-go kubernetes restart --env dev server`. Help, messages and the docs use the new name, the reference page is [Command aliases](https://taitounited.github.io/taito-go/reference/cli/command-aliases/), and each command of the CLI reference shows its aliases in a box under its heading. The aliases themselves are unchanged.
- The CLI reference has a page of its own for `taito-go terraform`, `taito-go helm`, `taito-go random` and `taito-go version`.

## 1.0.0-preview.2

The second preview. It fixes the defects that a review of the first preview found, and what two migrations of real projects showed. The product is now called Taito Go; the command stays `taito-go`.

### Safety fixes

These fix defects of `1.0.0-preview.1` that an independent review found.

- **Terraform state of another environment.** Environments that share a module directory shared `.terraform`, so a run of one could change the backend of another between its `init` and its `apply` or `destroy`, and `environment output` of an environment without backend settings read the state that the last `init` selected. Each environment now has its own data directory, `.terraform/taito-go/ENV`, as `TF_DATA_DIR`, and `output` selects the backend first. The first command of an environment downloads the providers again.
- **`TF_CLI_ARGS`.** Terraform no longer sees `TF_CLI_ARGS` and `TF_CLI_ARGS_NAME` of the caller: an exported `TF_CLI_ARGS_apply=-destroy` turned an apply into a destroy. Put options in `initOptions`, `planOptions`, `applyOptions` and `destroyOptions`.
- **Shared databases and secrets on destroy.** `environment destroy --databases` and `--secrets` keep what another environment reaches in these cases too: one Cloud SQL instance or pod that two environments forward to different local ports, a resource whose name makes it that of an environment of a pattern (`shop_42` and `pr-42`), and a secret file that two paths reach through a linked directory. `--database-users` keeps the users that another environment names on the same server.
- **Database drop through a foreign proxy.** `database drop`, `recreate` and `users --drop`, and `environment destroy --databases`, fail when the port of the proxy is open already, instead of using what listens there, which may be the proxy of another environment.
- **Remote Docker context.** A compose command that stops or removes containers asks first when the Docker context is the engine of another computer, as it did with `DOCKER_HOST`.
- **Secrets in diagnostics.** A secret that a tool writes to stderr in two pieces is removed. A task with `secretEnv` or `secretRefs` runs under Taito, which removes their values from what the task writes to stderr.
- **Container mode.** A tool in a container gets its own variables of your shell, not the credentials of another tool: `psql` no longer gets `AWS_SECRET_ACCESS_KEY` or `TF_VAR_*`. On a bridge network a password that reads `localhost` is no longer rewritten.
- **`secret export --all`** removes the files of an earlier export that the environment does not have, such as those of `prod` before an export of `dev` to the same directory.
- **`config migrate`** masks a password with a dollar sign in an error, removes its temporary variable file also when `taito-config.sh` sets an `EXIT` trap, and finds pattern environments that a regular expression tests, such as `[[ $taito_target_env =~ ^pr-[0-9]+$ ]]`.
- A task that a signal ended exits with 128 and the signal, such as 143, not 255.

### Other changes

- **The name is Taito Go.** The docs, the help, the release and the GitHub Action say Taito Go; Taito CLI is the Bash version, which stays in use.
- **Migration: tools in CI.** The migration guide and the checklist name the action with `tools: container` as the way to run `taito-go` on the runner and its tools in the `taito-tools` image. The docs no longer say that GitHub's runners have Terraform: the Ubuntu 24.04 image and later have none, and no image has the Cloud SQL proxy.
- **Migration: the `-untested` image tag.** The Terraform and Helm plugins of the Bash version added `-untested` to the image tag of a deployment in CI when `ci_exec_build` was `true`. `config migrate` now puts the deployments of the CI files on the checklist for such a project, because the Go version deploys the tag it is given.
- **Migration: the CI item stays.** "Run the CI/CD workflow once and check it" no longer leaves the checklist when the workflow moves from the image to the action; it leaves when it is marked as done.
- **Migration: additions.** `config migrate --check` counts a setting that a section of `taito.yaml` has and `taito-config.sh` never had as an addition, not as a difference to accept, and it prints the `--accept` arguments for the differences that are left.
- `taito-go open LINK:ENV --plan` works: options may follow the address of `open`.
- **UpCloud** is a provider, experimental: a [provider page](https://taitounited.github.io/taito-go/providers/upcloud/) for Managed Kubernetes, Managed Databases and Terraform. In container mode Terraform gets the `UPCLOUD_*` variables, and a plan marks `upctl ... delete` as destructive. No tools image has `upctl`, because no Taito command runs it.
- **Removed: DigitalOcean and OpenShift.** `zone.provider` no longer accepts `do` and `openshift`, and their provider pages are gone. Neither had commands of its own: a cluster of either still works through `kubernetes`, as any cluster that kubectl reaches. A plan no longer marks `doctl ... delete` and `oc ... delete` as destructive.
- `taito-go database dump TARGET FILE -- OPTION ...` passes the options after `--` to `pg_dump` or `mysqldump`.
- `taito-go db` and `taito-go env`, alone or with `--help`, show the actions of `database` and `environment`.
- `taito-go start -b` runs in the background, as in the Bash version; `--detach` is the option of the Go version.
- `taito-go config migrate --force` without `--write` prints the `taito.yaml` that it would write over the one that exists.
- `config migrate` puts the CI/CD commands that take their environment from a variable on the checklist: the Bash version read the branches `master` and `main` as `prod`, and the Go version does not.
- `config migrate` from a build that is no release writes the version of the newest release to CI workflows, and the `install` task that it writes reads `CI` only, not `taito_mode`.
- `config validate` no longer warns about a task that `databases.NAME.migrate` names, such as `db-deploy`: the short form runs it.

## 1.0.0-preview.1

The first preview release of the Go version, a rewrite of Taito CLI (Bash). It does not run the commands, plugins or `taito-config.sh` of the Bash version: `taito-go config migrate` converts a project once, and the project then runs on the Go version only; see [Migrate from the Bash version](https://taitounited.github.io/taito-go/legacy/migrate/).

The command is `taito-go`, so that it can be installed next to Taito CLI (Bash), which stays `taito`: a project that has not migrated keeps using `taito`.

### Configuration

- Projects are configured in `taito.yaml`, which is validated with line and column errors, instead of `taito-config.sh`, a shell script. `taito-go config validate` checks every environment, and `taito-go config explain` shows what an environment resolves to.
- Environments are `environments` entries merged onto the base settings, instead of `case $taito_env` blocks. Patterns such as `pr-*` cover the environments that CI creates by name, with `extends` and the `${env.name}` and `${env.suffix}` variables.
- Typed sections configure databases, secrets, images, deployments (Terraform modules, Helm releases and workflows), Kubernetes, Cloud Run, Docker Compose, links, tools and tasks.
- `taito-go config migrate` moves a project of Taito CLI (Bash) to the Go version. It runs `taito-config.sh` for each environment and writes a `taito.yaml` that needs nothing of the Bash version: sections for databases, secrets, links, Docker Compose, Kubernetes, images and deployments, `variables` for the settings that project files read, and tasks for the `package.json` scripts and test suites that the Bash version ran as commands. With `--write`, in a clean Git work tree, it also edits the Compose files, values files, shell scripts, `package.json` and GitHub workflows that read settings or run `taito`, and writes a checklist of what is left for a person to `.taito/migration-checklist.md`. `--check` compares what the migrated project gives its Compose files, Terraform modules, Helm values, secrets, databases and links with what `taito-config.sh` gave them, and exits with 1 on a difference that `--accept` does not name. Environments that the Bash version sets up by name become patterns such as `pr-*`; the `f-*` and `h-*` branch environments that only the generic files of the project template set up are left out unless `--include-template-patterns` is given. `taito-go config validate` warns while a `taito-config.sh` remains. See [Migrate from the Bash version](https://taitounited.github.io/taito-go/legacy/migrate/).
- `secretDefaults` names the store of the secrets, and the settings that they share, once for the project and per environment, with `${secret.name}`, `${secret.group}` and `${secret.property}` in templates, so that a secret needs only its name. `taito-go config migrate` writes it when the secrets of an environment follow one pattern and resolve to the same stores, and `config explain` shows each secret resolved. Secret names need no `.PROPERTY` suffix; migrated projects keep the names of the Bash version.
- `variables` holds the values that the files of a project read and `taito.yaml` has no setting for, such as a domain name, per environment. Settings read one as `${var.NAME}`, and Docker Compose, tasks and plugins get them as environment variables, with a fixed set of `TAITO_*` values (`TAITO_PROJECT`, `TAITO_ENV`, `TAITO_IMAGE_TAG`, `TAITO_COMPOSE_PROJECT`, `TAITO_NAMESPACE` and `TAITO_DATABASE_<DATABASE>_HOST`, `_PORT`, `_NAME` and `_USER`). `taito-go config explain` prints each with where its value comes from, and `taito-go config validate` warns about a variable that looks like a credential and about a Compose file that reads a variable that nothing sets.
- Terraform modules get input variables from `taito.yaml`: `variables` (lists and mappings as JSON), `projectVariables`, `secretVariables`, which plans never print, and the `TAITO_*` values as `var.taito_*`. `backend` gives the backend settings, so a project needs no backend file per environment.
- `render` under a Terraform module or a Helm release merges YAML values files, replaces `${NAME}` with variables and `TAITO_*` values, and passes the result to the tool as a temporary file, which `--plan` names.
- `name` names the project, and settings use it as `${project.name}`. Organization defaults (`defaults.organization`), `~/.taito/defaults.yaml` and `taito.user.yaml` add settings under and over `taito.yaml`; CI/CD reads only `taito.yaml` and the organization defaults.

### Commands

- Commands are grouped by tool and take the environment as `--env`, such as `taito-go database connect --env dev app` for `taito db connect:app:dev`. A command without `--env` runs in `local`, where the built-in providers never reach a remote service; a task, a plugin, an image build and a zone workflow run what they are configured to run.
- `--plan` prints the commands that a command would run, and `--output json` gives machine-readable output, on the commands that support them.
- `taito-go doctor` checks the tools that the project needs, and `--strict` compares their versions with `tools.versions`.
- Project tasks in `taito.yaml` replace `package.json` and `Makefile` scripts as custom commands. Tasks get the variables of `taito.yaml` and the `TAITO_*` values. A task with `compose` runs in a service of a Compose file, with `docker compose run` or `exec`, and `secretFiles` gives a task secrets as files in a private temporary directory, `TAITO_SECRET_FILES`, that is removed when the task ends.
- `taito-go compose` runs local development, and deploys to a server over SSH with `compose.host`, with the secrets copied to the server.
- `taito-go secret generate` and `taito-go secret remove` manage the secrets of an environment in their stores, including AWS and plugin stores; `taito-go environment destroy --secrets` removes them with the environment. The `generate` types `file`, `htpasswd`, `htpasswd-plain` and `csrkey` store a file, an htpasswd file and the private key of a certificate request. The Bash methods `template` and `copy/` have no type.
- `taito-go secret export --env ENV --dir DIR` writes secrets to files with mode 0600 for a CI/CD job. It refuses a directory that others can read, and one in a Git working tree that Git does not ignore.
- `taito-go environment apply` first generates the secrets that have a `generate` setting and no value, then creates the databases with `create: true`, with their users and the SQL file of `initFile`, and then runs its workflow, when `deployments.lifecycle.apply` sets one. It keeps the secret values and the databases that exist, creates or updates the users of a managed database, shows each step in `--plan`, and skips them with `--skip-secrets` and `--skip-databases`. `taito-go environment destroy --databases` drops those databases, and `--database-users` their users.
- `taito-go environment down` runs the workflow of `deployments.lifecycle.down`, which removes what is deployed and keeps the environment, its secrets and its databases.
- `taito-go database` creates database users, and connects through a Cloud SQL proxy, a bastion tunnel or SSH. `database users --drop` drops the users of a dropped database. The statements that create users carry a verifier or a hash of each password, never the password.
- `databases.NAME.migrate` names a task for each `taito-go database migrate` command, for projects that migrate with a tool other than Sqitch. The task gets the connection as `TAITO_DATABASE_*` variables, with the proxy of a remote database running. `database migrate status` and `verify` are new. Migrations connect as the manager of the database when `roles.manager` has a password setting.
- `taito-go zone apply`, `destroy`, `init` and `status` run the workflows of an infrastructure zone, and `zone doctor` checks its configuration and tools.
- Terraform state and `backendConfigs` paths are relative to the project root, and `--image-tag` reaches Terraform modules and Docker Bake through `imageTagVariable`.
- The short forms of Taito CLI (Bash), such as `taito-go start`, `taito-go restart:server:dev` and `taito-go db connect:dev`, run their Go commands; `taito-go --help` lists them. A command that is neither a Go command nor a short form is an unknown command, and a directory with only a `taito-config.sh` stops with the command that migrates it. In the Go commands `-o` is `--output`, not the organization option of the Bash version.

### Tools

- `taito-go` runs on the host and runs each tool either from the `PATH` or in the `taito-tools` image (container mode), as each developer chooses in `~/.taito/settings.yaml`. The image comes in variants per cloud, chosen from the clouds that the project uses.
- Output is styled in a terminal, with plain ASCII outside UTF-8 locales and no colours with `NO_COLOR`.

### Plugins and extensions

- Version 2 plugins are manifests (`taito-plugin.yaml`) with steps, hooks, tasks and typed settings, written in any language, instead of Bash handler files and `taito::call_next`. Remote plugins are pinned to a tag, commit or checksum. `taito-go extension migrate` drafts a version 2 plugin from a Bash extension.
- Plugins add commands, hooks around the Go commands, steps in the `deploy`, `environment` and `zone` workflows, and secret stores. `taito-go extension fetch` downloads remote plugins.
- The Go module path of the extension SDK is `github.com/TaitoUnited/taito-go`: extensions that import `pkg/ext` change their imports from `github.com/TaitoUnited/taito-cli/pkg/ext` to `github.com/TaitoUnited/taito-go/pkg/ext`.
