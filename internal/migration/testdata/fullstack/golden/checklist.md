<!-- taito-go config migrate: generated checklist, replaced by the next run -->
# Migration checklist

What is left of the migration to Taito Go: 28 of 28 items are open.
`taito-go config migrate --check` writes this file again. An item about a file leaves the list when the
file is fixed. An item under "Decide" leaves it when you mark it as done here: replace `[ ]` with `[x]`.
Refer to an item by its ID, in backticks after the box, which stays the same between runs.
Guide: https://taitounited.github.io/taito-go/legacy/migrate/

## Edit

- [ ] `ci-docker-steps:.github/workflows/pipeline.yaml` Convert the steps of .github/workflows/pipeline.yaml that run the image of the Bash version <!-- ci-docker-steps:.github/workflows/pipeline.yaml -->
  - `.github/workflows/pipeline.yaml:14` `args: artifact prepare:storybook:${{ env.ENV }} ${{ github.sha }} "" false ./client ./client Dockerfile.storybook`
  - `.github/workflows/pipeline.yaml:34` `args: deployment wait:${{ env.ENV }}`
  - `.github/workflows/pipeline.yaml:44` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - Why: these steps run the image of the Bash version with the command as their arguments (uses: docker://…, with: args:), and the migration cannot convert them. The tools image of the Go version has no entry point, so the migration leaves the image of the Bash version in them
  - Do: Replace each step with a run step after the setup step of the GitHub Action (uses: TaitoUnited/taito-go@v1.0.0), and check the command with --plan. By the command of the step: artifact-prepare: build the image with 'run: taito-go image bake --env ENV --image-tag TAG --push TARGET', with images.TARGET in taito.yaml and its Bake target (see the images item), as https://taitounited.github.io/taito-go/guides/ci-cd/github-actions/#deploy-with-the-action shows; a context or Dockerfile other than TARGET/Dockerfile.build goes to the Bake target; deployment-wait: set wait: true on the Helm release in deployments.helm, so that the deployment waits, and remove the step, or run 'taito-go kubernetes wait --env ENV TARGET' for each target once kubernetes.targets has its selectors; 'taito-go wait --env ENV LINK' waits until a link of the project answers; other inputs: the step sets with.entrypoint, which the image of the Bash version read, so the migration cannot convert it; run the command of the step in a run step. The item goes when no step of the file runs the image.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `ci-file:cloudbuild.yaml` Update cloudbuild.yaml for the Go version <!-- ci-file:cloudbuild.yaml -->
  - `cloudbuild.yaml:3` `name: taitounited/taito-cli:ci-gcp`
  - `cloudbuild.yaml:4` `args: ["taito", "ci-run:$BRANCH_NAME", "$COMMIT_SHA"]`
  - Why: the migration edits the workflows of GitHub Actions only
  - Do: Replace the image with ghcr.io/taitounited/taito-tools:VARIANT-1.0.0 and the command taito with taito-go, and check each command against the mapping table of the guide. The item goes when no line names the taito command or an image of the Bash version.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `state:taito_host_user_uid` Replace taito_host_user_uid, which the Go version does not set <!-- state:taito_host_user_uid -->
  - `docker-compose.yaml:7` `USER_UID: ${taito_host_user_uid}`
  - Why: it was the user id of the developer, which the launcher of the Bash version exported; read a variable of your own with a default, such as ${HOST_UID:-1000}, and export HOST_UID in the shell where the id matters (Linux)
  - Do: Change each line so that it does not read taito_host_user_uid. The item goes when no file reads it, or when a file of the project sets it itself, as in taito_host_user_uid=VALUE.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] `call:package.json:init` Replace the command 'taito init' of the Bash version <!-- call:package.json:init -->
  - `package.json:6` `"taito-host-init": "taito -z ${taito_options} init:${taito_env} && npm run import-db-data",`
  - Why: the init of the Bash version prepared the databases of the environment: with the docker-compose plugin it created them, with the sqitch-db plugin it deployed the migrations, and --clean recreated them first. Run those commands instead, such as 'taito-go db recreate' and 'taito-go db deploy'
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] `state:taito_options` Replace taito_options, which the Go version does not set <!-- state:taito_options -->
  - `package.json:6` `"taito-host-init": "taito -z ${taito_options} init:${taito_env} && npm run import-db-data",`
  - Why: it was the options of the running command; leave it out, as a command that a task runs does not repeat the options of its caller
  - Do: Change each line so that it does not read taito_options. The item goes when no file reads it, or when a file of the project sets it itself, as in taito_options=VALUE.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] `task-scripts-rewrite` Move the package.json scripts of the Bash version into tasks <!-- task-scripts-rewrite -->
  - `package.json:6` `"taito-host-init": taito -z ${taito_options} init:${taito_env} && npm run import-db-data`
  - Why: their tasks still run them with npm run: each has a condition, a pipe, a setting, a command of the Bash version or scripts run in parallel, which the migration does not turn into the command of a task
  - Do: For each script, write what it runs under its task in taito.yaml, with command and workingDirectory, or as commands with task and parallel steps, and "$@" where the arguments of the task belong; check it with 'taito-go NAME --plan'; then delete the script. A script that the project keeps for itself is renamed without the taito- prefix, and the task runs it under the new name.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#tasks-from-packagejson
- [ ] `task-scripts-delete` Delete the package.json scripts that tasks replaced <!-- task-scripts-delete -->
  - `package.json:13` `"taito-host-release": cd server && npm-run-all build publish`
  - `package.json:14` `"taito-host-release:prod": echo release`
  - Why: the tasks of taito.yaml run what these scripts ran, without the scripts, so nothing in the Go version reads them; the migration does not delete lines of package.json
  - Do: Delete the scripts from package.json: npm pkg delete "scripts.taito-host-release" "scripts.taito-host-release:prod".
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#tasks-from-packagejson
- [ ] `call:package.json:clean` Replace the command 'taito clean' of the Bash version <!-- call:package.json:clean -->
  - `package.json:15` `"clean:all": "taito clean && echo cleaned"`
  - Why: the clean of the Bash version removed the containers, the images and the node_modules directories; run 'taito-go down' and remove the rest in the script
  - Do: Rewrite the line with commands of the Go version (taito-go --help lists them), or remove the call.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-runs-a-command-of-the-bash-version
- [ ] `state:taito_mode` Replace taito_mode, which the Go version does not set <!-- state:taito_mode -->
  - `scripts/deploy-notify.sh:7` `if [ "${taito_mode}" = ci ]; then`
  - Why: it was ci in the CI/CD images of the Bash version; read CI, which CI systems set to true
  - Do: Change each line so that it does not read taito_mode. The item goes when no file reads it, or when a file of the project sets it itself, as in taito_mode=VALUE.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] `reads:server/config.js:taito_company` Read company instead of taito_company in server/config.js <!-- reads:server/config.js:taito_company -->
  - `server/config.js:2` `module.exports = { company: process.env.taito_company };`
  - Why: the migration renames references only in Compose files, values files, shell scripts and package.json, where ${taito_company} can mean nothing else
  - Do: Replace taito_company with company. Taito gives it to Compose files, tasks and the steps that they run as an environment variable; a file that runs outside Taito must get the value another way.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting

## Decide

- [ ] `cleanup` Remove what only the Bash version needed <!-- cleanup -->
  - Why: the migration converts the project as it is, so that every command keeps working, and so it keeps what existed only for the Bash version: files and scripts of the project template, tasks that an alias of the Bash version duplicated, and resources that the scripts of the old pipeline created outside Terraform. The tasks test-server list the suites themselves, so nothing reads the test-suites files, and a test.sh that only passes the suite on can go with them; the 'sleep 5' of the remote test tasks waited for the services, which health checks in the Compose file do better; and each got every secret file that the Compose file mounts, also those that its service does not read
  - Do: When the other items are done and the project works, go through the list of the guide and remove what the project does not use, a commit at a time. Check a task with 'taito-go NAME --plan' after changing it. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#remove-what-only-the-bash-version-needed
- [ ] `config-parts` Decide whether to keep taito.yaml as one file or split it into parts <!-- config-parts -->
  - Why: the migration writes one taito.yaml, which has 240 lines here; a section or an environment can also be in a file of its own in .taito, such as .taito/databases.yaml, and which way reads better is up to the people of the project
  - Do: Ask the owner of the project; do not choose for them. To split, wait until 'taito-go config migrate --check' passes, move each chosen section with its key to .taito/SECTION.yaml, and run 'taito-go config validate'. Mark this as done either way.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#one-file-or-parts
- [ ] `helm-values` Check the values of the Helm release with a plan <!-- helm-values -->
  - Why: the helm plugin of the Bash version also set build.version, build.commit and the values of its templates from the settings, which the migration cannot see in the chart
  - Do: Run 'taito-go deploy --env ENV --image-tag TAG --plan' and compare the values with a release of the Bash version ('helm get values RELEASE').
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#kubernetes-and-helm
- [ ] `kubernetes-credentials` Get the credentials of the clusters once on each computer <!-- kubernetes-credentials -->
  - Why: kubernetes.context is the context that gcloud names (gke_acme-prod_europe-west1_common-kube for prod; gke_acme-zone_europe-west1_common-kube for dev and pr-*); the Bash version fetched the credentials in its container on every run
  - Do: Run 'gcloud container clusters get-credentials common-kube --project acme-prod --region europe-west1' (prod) and 'gcloud container clusters get-credentials common-kube --project acme-zone --region europe-west1' (dev and pr-*) once on each computer, and in the CI workflow before the commands of the environment, such as with the get-gke-credentials action. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#kubernetes-and-helm
- [ ] `kubernetes-proxy-targets` Check the label selector of the database proxy targets <!-- kubernetes-proxy-targets -->
  - Why: the kubectl plugin of the Bash version forwarded the first pod of the namespace db-proxy whose name contained db_ALIAS_instance; the Go version selects the pod by labels, which taito-config.sh does not have, so the migration wrote kubernetes.targets.proxy-database with the guess app=INSTANCE
  - Do: Run 'kubectl get pods --show-labels -n db-proxy' and fix the selector of each target so that it selects the proxy pod of the database, then run 'taito-go database proxy --env ENV --plan'.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#databases
- [ ] `kubernetes-targets` Add kubernetes.targets with the label selector of each target <!-- kubernetes-targets -->
  - Why: the Bash version found the pods of a target by their names; the Go version selects them by labels, which taito-config.sh does not have
  - Do: Run 'kubectl get pods --show-labels -n orders-dev' and write, for each of client and server, kubernetes.targets.NAME.selector, such as app=orders-dev-server.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#kubernetes-and-helm
- [ ] `test-tasks` Run the test tasks once against a remote environment <!-- test-tasks -->
  - Why: the tasks test-server stand for 'util test' of the Bash version, which also tagged the image PROJECT-TARGET-tester:latest for the Compose service, passed the test_all_* and test_TARGET_* settings to the container, and exported the secrets of CI/CD to tmp/secrets/ENV. The tasks mount the secrets from ${TAITO_SECRET_FILES} instead, and leave the image and the settings to the Compose file
  - Do: Run 'taito-go test:TARGET:ENV --plan', then without --plan where the images exist. Docker must see the directory of TAITO_SECRET_FILES: run taito-go on the CI runner itself, not in a container that uses the Docker engine of the runner.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#test-suites
- [ ] `unlisted-environment:canary` Decide whether the project has the environment canary <!-- unlisted-environment:canary -->
  - Why: taito-config.sh runs canary with the settings of prod, and taito_environments does not list it; many projects never deploy it, so the migration left it out
  - Do: If the project deploys canary, migrate again with --env dev,prod,canary, which writes it as an environment that extends prod. Otherwise mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#environments-that-are-not-listed
- [ ] `ci-workflow` Run the CI/CD workflow once and check it <!-- ci-workflow -->
  - `.github/workflows/pipeline.yaml:14` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:22` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:27` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:34` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:39` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - `.github/workflows/pipeline.yaml:44` `uses: docker://ghcr.io/taitounited/taito-cli:ci-gcp`
  - Why: the migration replaces the image of the Bash version with the taito-tools image and renames the commands, but only a run shows that the workflow works. The taito-tools image has taito-go and the tools of its commands, and not Node.js, which the images of the Bash version had: a task that runs a package.json script needs npm where taito-go runs, and a task with secretFiles cannot mount them when taito-go runs in a container and uses the Docker engine of the runner. An action of the project that starts the image with docker run is not edited
  - Do: Run each command of the workflow with --plan on your computer, then push a branch and watch the run. If a step needs npm or mounts secret files, run taito-go on the runner with the GitHub Action (uses: TaitoUnited/taito-go@v1.0.0) instead of in the image, with 'tools: container' and the image as 'tools-image': the tools of the commands then still run in the image, so that you install no Terraform or Cloud SQL proxy on the runner yourself. Mark this as done when the run has passed.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `images` Write docker-bake.hcl and the images section for client, server and storybook <!-- images -->
  - `.github/workflows/pipeline.yaml:14` `args: artifact prepare:storybook:${{ env.ENV }} ${{ github.sha }} "" false ./client ./client Dockerfile.storybook`
  - Why: the Bash version built each directory with its Dockerfile.build and pushed the image to taito_container_registry itself; the Go version builds the targets of a Bake file, which the project does not have
  - Do: Copy the Bake file of the guide, with a target for each container, and add images.NAME with bakeFile, bakeTarget and imageTagVariable. The lines below built storybook from another directory or with another Dockerfile, as artifact prepare:TARGET:ENV TAG DOCKERTARGET SAVE CONTEXT SERVICE_DIR DOCKERFILE told the docker plugin; their Bake targets: target "storybook" { context = "client" dockerfile = "Dockerfile.storybook" }. Skip this if the CI workflow builds the images without Taito.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#images
- [ ] `ci-gate:ci_exec_test` Run the test suites and deployment verify in CI/CD only where ci_exec_test ran them <!-- ci-gate:ci_exec_test -->
  - `.github/workflows/pipeline.yaml:39` `args: test:server:${{ env.ENV }}`
  - Why: in CI/CD the Bash version read ci_exec_test for the test suites and deployment verify, which ran in dev and pr-* and not in prod. The Go version has no such setting and the migration drops it: a step of the workflow runs in every environment whose branch runs the workflow
  - Do: Give each step a condition that runs it only in those environments, such as 'if: env.ENV == 'dev' || startsWith(env.ENV, 'pr-')' with the variable that holds the environment. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `docs` Update the documentation that shows commands of the Bash version <!-- docs -->
  - `README.md:3` `Start the project with 'taito start' and open it with 'taito open app'. (2 lines)`
  - Why: documentation is prose, which the migration does not rewrite
  - Do: Replace taito with taito-go and check each command against the mapping table of the guide. Most aliases, such as start, logs:server:dev and db connect:dev, stay as they are.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#documentation
- [ ] `ci-branch-environment` Check the environment that CI/CD passes from a variable <!-- ci-branch-environment -->
  - `cloudbuild.yaml:4` `args: ["taito", "ci-run:$BRANCH_NAME", "$COMMIT_SHA"]`
  - `.github/workflows/pipeline.yaml:22` `taito-go db deploy:${{ env.ENV }}`
  - `.github/workflows/pipeline.yaml:27` `taito-go deployment deploy:${{ env.ENV }} --yes ${{ github.sha }}`
  - `.github/workflows/pipeline.yaml:39` `taito-go test:server:${{ env.ENV }}`
  - Why: the Bash version took the name of a Git branch for an environment, and read master and main as prod. The Go version takes only the environments of taito.yaml: with master it fails with 'environment master is not defined', so a production deployment from the master branch would stop
  - Do: Where the variable holds a branch name, map it to the environment before the command, such as with 'case "${BRANCH}" in master|main) DEPLOY_ENV=prod ;; *) DEPLOY_ENV=${BRANCH} ;; esac', and check the result with 'taito-go config explain --env "${DEPLOY_ENV}"'.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#switch-the-ci-workflow
- [ ] `confirm:package.json` Check the commands in package.json that ask for confirmation <!-- confirm:package.json -->
  - `package.json:7` `"import-db-data": "if [ -f ./database/data/${env}.sql ]; then taito-go db import:${env} ./database/data/${env}.sql; fi",`
  - Why: the Bash version answered its own questions in CI/CD, and the Go version asks before a command such as 'taito-go db import' changes something; without a terminal it fails unless the command has --yes. The migration adds --yes where the file is a CI/CD workflow or sets taito_mode=ci, and cannot tell whether these lines run without a terminal
  - Do: Run each command with --plan right after taito-go to see what it changes. Where it runs without a terminal, as in CI/CD or from another program, add --yes right after the command words, such as 'taito-go db drop:pr-1 --yes'. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#commands-that-ask-for-confirmation
- [ ] `unset-settings` Remove or define the settings that rendered files read and nothing sets <!-- unset-settings -->
  - `scripts/helm.yaml:12` `FEATURE_FLAGS: ${server_feature_flags}`
  - `scripts/helm.yaml:13` `BUILD_ID: ${BUILD_ID}`
  - Why: the Bash version rendered these files with envsubst, which gives a name that nothing sets an empty value; the Go version stops with the error that the file refers to a name that is neither under variables in taito.yaml nor a TAITO_* value. taito-config.sh sets server_feature_flags in no environment, so the lines are most likely leftovers or typos; BUILD_ID looks like a variable of the shell or the CI system, which envsubst read from its environment and Taito does not
  - Do: For each line, remove the reference if nothing needs it, or define the name under variables in taito.yaml, as NAME: "" where an empty value is what is meant. The item goes when every name is under variables.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] `bare-references` Check the $ references of rendered files that the Go version passes on as text <!-- bare-references -->
  - `scripts/helm.yaml:18` `ADMIN_HASH: $2y$10$abcdefgh`
  - Why: the Bash version ran these files through envsubst, which replaced every $NAME, with nothing when the name was not set or with the value of the shell or CI environment; the Go version replaces only ${NAME} and passes the rest on to Helm or Terraform as it is, without an error. The lines have $abcdefgh, which taito-config.sh does not set. A value such as a password hash ($2y$10$…) often only looks like a reference
  - Do: Where the line means a variable, write ${NAME} and define NAME under variables in taito.yaml. Where the text is meant as it is, leave it. Then mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#a-file-reads-a-setting
- [ ] `copied-secrets` Copy the database certificates into the namespace of each environment <!-- copied-secrets -->
  - `scripts/helm.yaml:21` `DATABASE_SSL_CA: ${db_database_ssl_ca_secret}`
  - `scripts/helm.yaml:22` `DATABASE_SSL_CERT: ${db_database_ssl_cert_secret}`
  - `scripts/helm.yaml:23` `DATABASE_SSL_KEY: ${db_database_ssl_key_secret}`
  - Why: the Bash version copied common-postgres-db-ssl.ca, common-postgres-db-ssl.cert and common-postgres-db-ssl.key from another namespace into the namespace of the environment (copy/NAMESPACE), and these lines name the copy. The Go version reads the certificates from the other namespace itself and copies nothing, so a pod that mounts the copy no longer gets a new one
  - Do: If the pods use the copy, keep it up to date in another way, such as with a Terraform module or a tool that syncs secrets between namespaces. If nothing uses it, mark this as done.
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#the-secrets-section

## Delete after verifying

- [ ] `delete:bash-configuration` Delete the configuration of the Bash version <!-- delete:bash-configuration -->
  - Why: nothing reads it after the migration, but 'taito-go config migrate --check' compares the project with it, so it stays until the check passes
  - Do: git rm -r scripts/taito taito-config.sh
  - Guide: https://taitounited.github.io/taito-go/legacy/migrate/#delete-the-configuration-of-the-bash-version
